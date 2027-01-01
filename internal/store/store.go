// Package store keeps the sessions, the tickets and the instances in a
// SQLite database. It also keeps the state of the limit of the automatic starts,
// the failed starts in a row and the user-facing errors.
//
// The database is the file "model.db" in the directory of the store. It
// uses the WAL mode of SQLite. The files "model.db-wal" and
// "model.db-shm" belong to it while they exist. WAL needs memory that all
// processes share. So the directory must be on a local disk.
//
// The database keeps times in milliseconds. A time that is read back is
// shortened and in UTC.
//
// After a power loss the last changes can be missing. The database still
// holds a complete earlier state.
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
)

const (
	databaseFileName   = "model.db"
	driverName         = "sqlite"
	connectionValues   = "?mode=rw&_pragma=busy_timeout(60000)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)"
	schemaVersion      = 11
	schemaVersionQuery = "PRAGMA user_version"
	beginUpdate        = "BEGIN IMMEDIATE; PRAGMA defer_foreign_keys = ON"
)

var (
	errMissingDir    = errors.New("missing directory of the store")
	errSchemaVersion = errors.New("wrong schema version")
	errNestedUpdate  = errors.New("Update inside Update")
	errClosed        = errors.New("the store is closed")
	// errBrokenReference is the error for a change that leaves a session
	// or an instance with a reference to an object that does not fit.
	// SQLite does not say which reference it is.
	errBrokenReference = errors.New("a ticket, an instance or a foreground session is not stored")
)

// Store keeps the sessions, the tickets and the instances in a SQLite
// database in one directory. Several processes may use one directory at
// once.
//
// A Store has one open connection. Its caller closes it. Only one
// goroutine at a time may use a Store. Another goroutine uses a Clone. If
// two goroutines share a Store, a call of one joins the open Update of the
// other. No error reports this.
//
// Each method works inside and outside Update. A read sees the writes
// before it. A write outside Update is an Update of its own.
type Store struct {
	path       string
	fileInfo   os.FileInfo
	db         *sql.DB
	conn       *sql.Conn
	isUpdating bool
}

// Open opens the store in the directory dir. It creates a missing
// directory and a missing database.
func Open(ctx context.Context, dir string) (*Store, error) {
	if dir == "" {
		return nil, errMissingDir
	}
	path := filepath.Join(dir, databaseFileName)
	_, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		err = create(ctx, dir)
		if errors.Is(err, fs.ErrExist) {
			err = nil
		}
	}
	if err != nil {
		return nil, err
	}
	return connect(ctx, path)
}

// Version returns a number that identifies the state of the database for
// this Store. The number changes after each commit of another connection. It
// can also change without one. It does not change after a commit of this
// Store. The numbers of two stores do not compare.
func (s *Store) Version(ctx context.Context) (int64, error) {
	var version int64
	err := s.conn.QueryRowContext(ctx, "PRAGMA data_version").Scan(&version)
	if err != nil {
		return 0, s.withPath(err)
	}
	return version, nil
}

// Clone opens another connection to the same database and returns it as a
// new Store. The caller closes it. A missing database is an error.
//
// A clone that is made inside Update is not a part of that Update. It
// reads the last committed state. A write on it inside the callback fails
// after 60 seconds, or when its context ends.
func (s *Store) Clone(ctx context.Context) (*Store, error) {
	return connect(ctx, s.path)
}

// IsReplaced reports whether another file is now at the path of the
// database. The store then reads and writes a file that no other process
// sees. A missing database counts as replaced.
func (s *Store) IsReplaced() (bool, error) {
	fileInfo, err := os.Stat(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return !os.SameFile(s.fileInfo, fileInfo), nil
}

// Close closes the connection of the store.
func (s *Store) Close() error {
	return errors.Join(s.conn.Close(), s.db.Close())
}

// Update runs change in one write transaction. No other process writes
// between a read and a write of change. If change returns an error or
// panics, nothing is written. An Update inside change is an error. A
// database that a newer "mm" upgraded after Open is an error too.
//
// The writes of change can stand in any order. Update checks the references
// between the objects after the last one. A broken reference is an error.
//
// Update waits for a running Update until the context ends. Without a
// deadline it waits 60 seconds at most. A context that ends after change
// returns does not stop the commit.
func (s *Store) Update(ctx context.Context, change func() error) error {
	if s.isUpdating {
		return s.withPath(errNestedUpdate)
	}
	locked := context.WithoutCancel(ctx)
	isCommitted := false
	defer func() {
		s.isUpdating = false
		if !isCommitted {
			s.rollBack(locked)
		}
	}()
	_, err := s.conn.ExecContext(ctx, beginUpdate)
	if err != nil {
		return s.withPath(err)
	}
	s.isUpdating = true
	err = checkSchemaVersion(s.conn.QueryRowContext(ctx, schemaVersionQuery))
	if err != nil {
		return s.withPath(err)
	}
	err = change()
	if err != nil {
		return err
	}
	_, err = s.conn.ExecContext(locked, "COMMIT")
	if constraintCode(err) == constraintForeignKey {
		return s.withPath(errBrokenReference)
	}
	if err != nil {
		return s.withPath(err)
	}
	isCommitted = true
	return nil
}

func (s *Store) rollBack(ctx context.Context) {
	_, err := s.conn.ExecContext(ctx, "ROLLBACK")
	if err == nil {
		return
	}
	_, err = s.conn.ExecContext(ctx, "BEGIN; ROLLBACK")
	if err != nil {
		_ = s.Close()
	}
}

// connect opens an existing database. IsReplaced of the returned store also
// notices a replacement of the file during the opening.
func connect(ctx context.Context, path string) (*Store, error) {
	fileInfo, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	db, err := openDatabase(path)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	err = checkSchemaVersion(db.QueryRowContext(ctx, schemaVersionQuery))
	if err != nil {
		return nil, errors.Join(fmt.Errorf("%s: %w", path, err), db.Close())
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("%s: %w", path, err), db.Close())
	}
	return &Store{path: path, fileInfo: fileInfo, db: db, conn: conn}, nil
}

// withPath adds the path of the database to the error. sql.ErrConnDone
// means that the store is closed.
func (s *Store) withPath(err error) error {
	if errors.Is(err, sql.ErrConnDone) {
		err = errClosed
	}
	return fmt.Errorf("%s: %w", s.path, err)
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

func checkSchemaVersion(row *sql.Row) error {
	var version int
	err := row.Scan(&version)
	if err != nil {
		return err
	}
	if version > schemaVersion {
		return fmt.Errorf("%w %d: this \"mm\" knows version %d. Install a newer \"mm\"", errSchemaVersion, version, schemaVersion)
	}
	if version == oldSchemaVersion {
		return fmt.Errorf("%w %d: this \"mm\" needs version %d. Run \"mm store upgrade\"", errSchemaVersion, version, schemaVersion)
	}
	if version != schemaVersion {
		return fmt.Errorf("%w %d: this \"mm\" needs version %d", errSchemaVersion, version, schemaVersion)
	}
	return nil
}
