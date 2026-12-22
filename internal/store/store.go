// Package store keeps the model in a SQLite database.
//
// The database is the file "model.db" in the directory of the store. It
// uses the WAL mode of SQLite. The files "model.db-wal" and
// "model.db-shm" belong to it while they exist. WAL needs memory that all
// processes share. So the directory must be on a local disk.
//
// The database keeps times in milliseconds. A model that is read back has
// shortened times in UTC.
//
// After a power loss the last changes can be missing. The database still
// holds a complete earlier model.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"

	"github.com/sekogan/minime/internal/model"
)

const (
	databaseFileName = "model.db"
	driverName       = "sqlite"
	connectionValues = "?mode=rw&_pragma=busy_timeout(60000)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)"
	schemaVersion    = 1
)

var (
	errMissingRoot   = errors.New("missing directory of the store")
	errSchemaVersion = errors.New("wrong schema version")
	errOldFormat     = errors.New("the data has the old format")
)

// Store keeps the model in a SQLite database in one directory. Several
// processes may use one directory at once.
type Store struct {
	root string
}

// New returns a store for the directory. The directory and the database
// are created on first use.
func New(root string) (*Store, error) {
	if root == "" {
		return nil, errMissingRoot
	}
	return &Store{root: root}, nil
}

// Load returns the model of the last finished Update. The model holds no
// transcript tails. TranscriptTail reads them. Load does not wait for a
// running Update. A wait for another lock of the database ends with the
// context. Without a deadline it ends after 60 seconds at most.
func (s *Store) Load(ctx context.Context) (*model.Model, error) {
	db, err := s.open(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	loaded, err := load(ctx, db)
	if err != nil {
		return nil, s.withPath(err)
	}
	return loaded, nil
}

// Update loads the model, calls change on it and writes the difference and
// the new transcript tails in one transaction. No other Update runs from
// the load to the write. If change returns an error, nothing is written.
//
// Update waits for a running Update until the context ends. Without a
// deadline it waits 60 seconds at most. A context that ends after the
// wait does not stop the write.
func (s *Store) Update(ctx context.Context, change func(*model.Model) error) error {
	db, err := s.open(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	conn, err := db.Conn(ctx)
	if err != nil {
		return s.withPath(err)
	}
	defer func() { _ = conn.Close() }()
	_, err = conn.ExecContext(ctx, "BEGIN IMMEDIATE")
	if err != nil {
		return s.withPath(err)
	}
	ctx = context.WithoutCancel(ctx)
	defer func() { _, _ = conn.ExecContext(ctx, "ROLLBACK") }()
	stored, err := readRows(ctx, conn)
	if err != nil {
		return s.withPath(err)
	}
	m, err := stored.toModel()
	if err != nil {
		return s.withPath(err)
	}
	err = change(m)
	if err != nil {
		return err
	}
	wanted, err := rowsOfModel(m)
	if err != nil {
		return s.withPath(err)
	}
	statements := difference(stored, wanted)
	if len(statements) == 0 {
		return nil
	}
	err = execute(ctx, conn, append(statements, statement{query: "COMMIT"}))
	if err != nil {
		return s.withPath(err)
	}
	return nil
}

// TranscriptTail returns the transcript tail of the session as the last
// finished Update left it. The tail is empty if the last end of a turn
// carried none or if no turn ended yet. An unknown session is an error
// that wraps model.ErrUnknownSession. TranscriptTail waits like Load.
func (s *Store) TranscriptTail(ctx context.Context, id model.SessionID) ([]model.TranscriptMessage, error) {
	db, err := s.open(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	var encoded string
	err = db.QueryRowContext(ctx, selectTranscriptTail, string(id)).Scan(&encoded)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w %q", model.ErrUnknownSession, id)
	}
	if err != nil {
		return nil, s.withPath(err)
	}
	tail, err := decodeTranscriptTail(encoded)
	if err != nil {
		return nil, s.withPath(fmt.Errorf("transcript tail of session %q: %w", id, err))
	}
	return tail, nil
}

func load(ctx context.Context, db *sql.DB) (*model.Model, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	stored, err := readRows(ctx, tx)
	if err != nil {
		return nil, err
	}
	return stored.toModel()
}

// open opens the database and checks its schema version. It creates a
// missing database.
func (s *Store) open(ctx context.Context) (*sql.DB, error) {
	_, err := os.Stat(s.path())
	if errors.Is(err, fs.ErrNotExist) {
		err = s.createEmpty(ctx)
	}
	if err != nil {
		return nil, err
	}
	db, err := openDatabase(s.path())
	if err != nil {
		return nil, s.withPath(err)
	}
	err = checkSchemaVersion(ctx, db)
	if err != nil {
		_ = db.Close()
		return nil, s.withPath(err)
	}
	return db, nil
}

func (s *Store) createEmpty(ctx context.Context) error {
	err := s.checkNoOldFormat()
	if err != nil {
		return err
	}
	empty, err := model.New(nil, nil)
	if err != nil {
		return err
	}
	err = Create(ctx, s.root, empty)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	return err
}

func (s *Store) checkNoOldFormat() error {
	for _, name := range []string{"tickets", "sessions"} {
		oldPath := filepath.Join(s.root, name)
		_, err := os.Lstat(oldPath)
		if err == nil {
			return fmt.Errorf("%s is missing and %s exists: %w. Import it with \"go run ./cmd/mm-import DIR\" in the minime repository",
				s.path(), oldPath, errOldFormat)
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (s *Store) path() string {
	return filepath.Join(s.root, databaseFileName)
}

func (s *Store) withPath(err error) error {
	return fmt.Errorf("%s: %w", s.path(), err)
}

// openDatabase returns a handle with at most one connection. While a
// caller holds that connection, a call on the handle waits forever. The
// file must exist.
func openDatabase(path string) (*sql.DB, error) {
	db, err := sql.Open(driverName, dataSourceName(path))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

func dataSourceName(path string) string {
	return "file:" + (&url.URL{Path: path}).EscapedPath() + connectionValues
}

func checkSchemaVersion(ctx context.Context, db *sql.DB) error {
	var version int
	err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version)
	if err != nil {
		return err
	}
	if version > schemaVersion {
		return fmt.Errorf("%w %d: this \"mm\" knows version %d. Install a newer \"mm\"", errSchemaVersion, version, schemaVersion)
	}
	if version != schemaVersion {
		return fmt.Errorf("%w %d: this \"mm\" needs version %d", errSchemaVersion, version, schemaVersion)
	}
	return nil
}
