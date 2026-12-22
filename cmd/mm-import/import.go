package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/sekogan/minime/internal/jsonstore"
	"github.com/sekogan/minime/internal/model"
	"github.com/sekogan/minime/internal/store"
)

const (
	databaseName         = "model.db"
	ticketsName          = "tickets"
	sessionsName         = "sessions"
	backupName           = "json-backup"
	workName             = ".import"
	guardName            = "moved-to-model.db"
	directoryPermissions = 0o700
	lockTimeout          = 15 * time.Second
)

var (
	errNoOldData   = errors.New("no data of the old format")
	errExists      = errors.New("it exists already")
	errLiveSession = errors.New("stop these live sessions first")
	errDifference  = errors.New("the new database differs from the old data")
	errStop        = errors.New("the import is done")
)

// counts holds the numbers of imported tickets and sessions.
type counts struct {
	tickets, sessions int
}

// importStore moves the data in the directory from JSON files into a new
// database. It keeps the old files in the directory "json-backup". It
// waits for the lock of the old store until the timeout ends.
//
// An error before the database has its final name changes no data. Then
// the import can run again. An error after that leaves a complete
// database. The next run fails and names the commands that are left.
func importStore(ctx context.Context, root string, timeout time.Duration) (counts, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return counts{}, err
	}
	err = checkDirectory(root)
	if err != nil {
		return counts{}, err
	}
	oldStore, err := jsonstore.New(root)
	if err != nil {
		return counts{}, err
	}
	lockContext, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var imported counts
	err = oldStore.Update(lockContext, func(m *model.Model) error {
		err := importModel(ctx, root, m)
		if err != nil {
			return err
		}
		imported = counts{tickets: len(m.Tickets()), sessions: len(m.Sessions())}
		return errStop
	})
	if errors.Is(err, errStop) {
		return imported, nil
	}
	return counts{}, fmt.Errorf("import %s: %w", root, err)
}

func checkDirectory(root string) error {
	_, err := os.Stat(root)
	if err != nil {
		return err
	}
	present, err := existing(root, databaseName, backupName, ticketsName, sessionsName)
	if err != nil {
		return err
	}
	if present[databaseName] {
		return databaseExistsError(root)
	}
	if present[backupName] {
		return fmt.Errorf("%s: %w", filepath.Join(root, backupName), errExists)
	}
	if !present[ticketsName] && !present[sessionsName] {
		return fmt.Errorf("%s: %w", root, errNoOldData)
	}
	return nil
}

func databaseExistsError(root string) error {
	database := filepath.Join(root, databaseName)
	commands, err := commandsLeft(root)
	if err != nil {
		return err
	}
	if len(commands) == 0 {
		return fmt.Errorf("%s: %w", database, errExists)
	}
	return fmt.Errorf("%s: %w. Its data is complete. Run these commands to finish the import:\n%s",
		database, errExists, strings.Join(commands, "\n"))
}

// commandsLeft returns the shell commands that finish an import which
// stopped after the database got its final name.
func commandsLeft(root string) ([]string, error) {
	guard := filepath.Join(ticketsName, guardName)
	present, err := existing(root, backupName, ticketsName, sessionsName, guard)
	if err != nil {
		return nil, err
	}
	hasOldTickets, err := isFilledDirectory(filepath.Join(root, ticketsName))
	if err != nil {
		return nil, err
	}
	backup := quoted(filepath.Join(root, backupName))
	var moves []string
	if hasOldTickets && !present[guard] {
		moves = append(moves, "mv "+quoted(filepath.Join(root, ticketsName))+" "+backup)
	}
	if present[sessionsName] {
		moves = append(moves, "mv "+quoted(filepath.Join(root, sessionsName))+" "+backup)
	}
	isGuardLeft := (present[backupName] || present[ticketsName]) && !present[guard]
	if len(moves) == 0 && !isGuardLeft {
		return nil, nil
	}
	commands := append([]string{"mkdir -p " + backup}, moves...)
	return append(commands, "mkdir -p "+quoted(filepath.Join(root, guard))), nil
}

func isFilledDirectory(path string) (bool, error) {
	entries, err := os.ReadDir(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return len(entries) > 0, err
}

// existing reports for each name whether the root holds it.
func existing(root string, names ...string) (map[string]bool, error) {
	present := make(map[string]bool, len(names))
	for _, name := range names {
		_, err := os.Lstat(filepath.Join(root, name))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		present[name] = err == nil
	}
	return present, nil
}

func quoted(path string) string {
	return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
}

func importModel(ctx context.Context, root string, m *model.Model) error {
	err := checkNoLiveSession(m)
	if err != nil {
		return err
	}
	workDirectory := filepath.Join(root, workName)
	err = os.RemoveAll(workDirectory)
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(workDirectory) }()
	err = writeDatabase(ctx, workDirectory, m)
	if err != nil {
		return err
	}
	err = store.Publish(filepath.Join(workDirectory, databaseName), root)
	if err != nil {
		return err
	}
	return moveOldFiles(root)
}

func checkNoLiveSession(m *model.Model) error {
	live := m.LiveSessions()
	if len(live) == 0 {
		return nil
	}
	ids := make([]string, 0, len(live))
	for _, session := range live {
		ids = append(ids, string(session.ID))
	}
	return fmt.Errorf("%w: %s", errLiveSession, strings.Join(ids, " "))
}

func writeDatabase(ctx context.Context, directory string, m *model.Model) error {
	err := store.Create(ctx, directory, m)
	if err != nil {
		return err
	}
	newStore, err := store.New(directory)
	if err != nil {
		return err
	}
	written, err := newStore.Load(ctx)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(m.Tickets(), written.Tickets()) || !reflect.DeepEqual(withStoredTimes(m.Sessions()), written.Sessions()) {
		return errDifference
	}
	tails := m.NewTranscriptTails()
	for _, session := range m.Sessions() {
		tail, err := newStore.TranscriptTail(ctx, session.ID)
		if err != nil {
			return err
		}
		if !slices.Equal(tails[session.ID], tail) {
			return errDifference
		}
	}
	return nil
}

// withStoredTimes gives the sessions the times that the database keeps:
// in milliseconds and in UTC.
func withStoredTimes(sessions []model.Session) []model.Session {
	for i := range sessions {
		sessions[i].StateSince = time.UnixMilli(sessions[i].StateSince.UnixMilli()).UTC()
		sessions[i].LastSeenAt = time.UnixMilli(sessions[i].LastSeenAt.UnixMilli()).UTC()
	}
	return sessions
}

func moveOldFiles(root string) error {
	backup := filepath.Join(root, backupName)
	err := os.Mkdir(backup, directoryPermissions)
	if err != nil {
		return err
	}
	for _, name := range []string{ticketsName, sessionsName} {
		err = os.Rename(filepath.Join(root, name), filepath.Join(backup, name))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	tickets := filepath.Join(root, ticketsName)
	err = os.MkdirAll(filepath.Join(tickets, guardName), directoryPermissions)
	if err != nil {
		return err
	}
	return errors.Join(syncDirectory(backup), syncDirectory(tickets), syncDirectory(root))
}

func syncDirectory(path string) error {
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(directory.Sync(), directory.Close())
}
