// Package jsonstore keeps the model in JSON files under one directory.
//
// The layout of the directory:
//
//	tickets/<ticket-id>.json    a ticket and the sessions tied to it
//	sessions/<session-id>.json  one free session
//	lock                        the lock that covers all files
//
// A session that is in a ticket's file and has its own file too belongs
// to the ticket. A field that the store does not know is ignored. So a
// file with a field that an older version wrote still loads.
package jsonstore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/sekogan/minime/internal/model"
)

const (
	ticketsDirectory  = "tickets"
	sessionsDirectory = "sessions"
	lockFileName      = "lock"
	fileSuffix        = ".json"
	temporaryPrefix   = "."
	lockRetryInterval = 10 * time.Millisecond
)

var (
	errMissingRoot  = errors.New("missing directory of the store")
	errBadFileName  = errors.New("bad file name")
	errStrangeEntry = errors.New("unexpected entry in the store")
)

// Store keeps the model in JSON files under one directory. One lock
// covers all files. Several processes may use one directory at once.
type Store struct {
	root string
}

// New returns a store for the directory. The directory is created on
// first use.
func New(root string) (*Store, error) {
	if root == "" {
		return nil, errMissingRoot
	}
	return &Store{root: root}, nil
}

// Load returns the stored model. NewTranscriptTails of the model returns
// all stored transcript tails. Load waits for the lock until the context
// ends.
func (s *Store) Load(ctx context.Context) (*model.Model, error) {
	unlock, err := s.lock(ctx, lockShared)
	if err != nil {
		return nil, err
	}
	defer unlock()
	loaded, err := s.read()
	if err != nil {
		return nil, err
	}
	return loaded.model, nil
}

// Update loads the model like Load, calls change on it and writes the files that
// differ. It holds the lock until all files are written. It writes nothing
// if change returns an error. It waits for the lock until the context ends.
func (s *Store) Update(ctx context.Context, change func(*model.Model) error) error {
	unlock, err := s.lock(ctx, lockExclusive)
	if err != nil {
		return err
	}
	defer unlock()
	loaded, err := s.read()
	if err != nil {
		return err
	}
	err = change(loaded.model)
	if err != nil {
		return err
	}
	wanted, err := encodeModel(loaded.model)
	if err != nil {
		return err
	}
	return s.write(loaded.files, wanted)
}

type readResult struct {
	model *model.Model
	files map[string][]byte
}

func (s *Store) read() (readResult, error) {
	files := make(map[string][]byte)
	var tickets []model.Ticket
	var sessions []model.Session
	tails := make(map[model.SessionID][]model.TranscriptMessage)
	addSession := func(stored storedSession) {
		sessions = append(sessions, stored.session)
		tails[stored.session.ID] = stored.tail
	}
	isTied := make(map[model.SessionID]bool)
	err := s.readDirectory(ticketsDirectory, files, func(name string, content []byte) error {
		ticket, tiedSessions, err := decodeTicketFile(name, content)
		if err != nil {
			return err
		}
		tickets = append(tickets, ticket)
		for _, stored := range tiedSessions {
			isTied[stored.session.ID] = true
			addSession(stored)
		}
		return nil
	})
	if err != nil {
		return readResult{}, err
	}
	err = s.readDirectory(sessionsDirectory, files, func(name string, content []byte) error {
		stored, err := decodeSessionFile(name, content)
		if err != nil {
			return err
		}
		if !isTied[stored.session.ID] {
			addSession(stored)
		}
		return nil
	})
	if err != nil {
		return readResult{}, err
	}
	loaded, err := model.New(tickets, sessions)
	if err != nil {
		return readResult{}, fmt.Errorf("store %s: %w", s.root, err)
	}
	for id, tail := range tails {
		err = loaded.SetTranscriptTail(id, tail)
		if err != nil {
			return readResult{}, fmt.Errorf("store %s: %w", s.root, err)
		}
	}
	return readResult{model: loaded, files: files}, nil
}

func (s *Store) readDirectory(directory string, files map[string][]byte, decode func(name string, content []byte) error) error {
	entries, err := os.ReadDir(filepath.Join(s.root, directory))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if isTemporaryName(entry.Name()) {
			continue
		}
		relativePath := filepath.Join(directory, entry.Name())
		if !entry.Type().IsRegular() {
			return fmt.Errorf("%w: %s", errStrangeEntry, filepath.Join(s.root, relativePath))
		}
		content, err := os.ReadFile(filepath.Join(s.root, relativePath))
		if err != nil {
			return err
		}
		err = decode(entry.Name(), content)
		if err != nil {
			return fmt.Errorf("%s: %w", filepath.Join(s.root, relativePath), err)
		}
		files[relativePath] = content
	}
	return nil
}

// TODO(design): a change can span two files. A crash between the two renames can leave a store that Load rejects. Only the tie and the untie have a recovery rule.
func (s *Store) write(stored, wanted map[string][]byte) error {
	for _, relativePath := range sortedKeys(wanted) {
		if bytes.Equal(stored[relativePath], wanted[relativePath]) {
			continue
		}
		err := s.replaceFile(relativePath, wanted[relativePath])
		if err != nil {
			return err
		}
	}
	for _, relativePath := range sortedKeys(stored) {
		if _, isWanted := wanted[relativePath]; isWanted {
			continue
		}
		err := os.Remove(filepath.Join(s.root, relativePath))
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) replaceFile(relativePath string, content []byte) error {
	directory := filepath.Join(s.root, filepath.Dir(relativePath))
	err := os.MkdirAll(directory, 0o700)
	if err != nil {
		return err
	}
	temporary, err := os.CreateTemp(directory, temporaryPrefix+filepath.Base(relativePath)+".*")
	if err != nil {
		return err
	}
	_, err = temporary.Write(content)
	if err == nil {
		err = temporary.Sync()
	}
	closeErr := temporary.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(temporary.Name(), filepath.Join(s.root, relativePath))
	}
	if err != nil {
		_ = os.Remove(temporary.Name())
		return err
	}
	return nil
}

func sortedKeys(files map[string][]byte) []string {
	keys := make([]string, 0, len(files))
	for key := range files {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func isTemporaryName(name string) bool {
	return strings.HasPrefix(name, temporaryPrefix)
}

func fileNameOf(id string) (string, error) {
	if id == "" || isTemporaryName(id) || filepath.Base(id) != id {
		return "", fmt.Errorf("%w for ID %q", errBadFileName, id)
	}
	return id + fileSuffix, nil
}
