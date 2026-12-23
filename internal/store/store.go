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
	schemaVersion    = 2
	beginUpdate      = "BEGIN IMMEDIATE; PRAGMA defer_foreign_keys = ON"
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
// before it. A write outside Update is a change of its own. The database
// checks its references at once. If its context ends, it can return an
// error although it is stored.
type Store struct {
	path       string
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
		err = createEmpty(ctx, dir)
	}
	if err != nil {
		return nil, err
	}
	return connect(ctx, path)
}

// Clone opens another connection to the same database and returns it as a
// new Store. The caller closes it. The two stores do not depend on each
// other. A missing database is an error.
//
// A clone that is made inside Update is not a part of that Update. It
// reads the last committed state. A write on it waits for the end of the
// Update. So a write on it inside the callback fails after 60 seconds, or
// when its context ends.
func (s *Store) Clone(ctx context.Context) (*Store, error) {
	return connect(ctx, s.path)
}

// Close closes the connection of the store.
func (s *Store) Close() error {
	return errors.Join(s.conn.Close(), s.db.Close())
}

// Load returns the model of the last finished Update. The model holds no
// transcript tails. TranscriptTail reads them. Load does not wait for a
// running Update of another store. A wait for another lock of the database
// ends with the context. Without a deadline it ends after 60 seconds at
// most. A Load inside Update is an error.
func (s *Store) Load(ctx context.Context) (loaded *model.Model, err error) {
	err = s.runInTransaction(ctx, "BEGIN", func() error {
		stored, err := readRows(ctx, s.conn)
		if err != nil {
			return s.withPath(err)
		}
		loaded, err = stored.toModel()
		if err != nil {
			return s.withPath(err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return loaded, nil
}

// Update runs change in one write transaction. No other process writes
// between a read and a write of change. If change returns an error or
// panics, nothing is written. An Update inside change is an error.
//
// The writes of change can stand in any order. Update checks the references
// between the objects after the last one. A broken reference is an error.
//
// Update waits for a running Update until the context ends. Without a
// deadline it waits 60 seconds at most. A context that ends after change
// returns does not stop the commit.
func (s *Store) Update(ctx context.Context, change func() error) error {
	return s.runInTransaction(ctx, beginUpdate, change)
}

// UpdateModel loads the model, calls change on it and writes the difference
// and the new transcript tails in one Update.
func (s *Store) UpdateModel(ctx context.Context, change func(*model.Model) error) error {
	locked := context.WithoutCancel(ctx)
	return s.Update(ctx, func() error {
		stored, err := readRows(locked, s.conn)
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
		wanted, err := rowsFromModel(m)
		if err != nil {
			return s.withPath(err)
		}
		err = execute(locked, s.conn, difference(stored, wanted))
		if err != nil {
			return s.withPath(err)
		}
		return nil
	})
}

func (s *Store) runInTransaction(ctx context.Context, begin string, change func() error) error {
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
	_, err := s.conn.ExecContext(ctx, begin)
	if err != nil {
		return s.withPath(err)
	}
	s.isUpdating = true
	err = change()
	if err != nil {
		return err
	}
	_, err = s.conn.ExecContext(locked, "COMMIT")
	if isBrokenForeignKey(err) {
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

func createEmpty(ctx context.Context, dir string) error {
	empty, err := model.New(nil, nil, nil)
	if err != nil {
		return err
	}
	err = Create(ctx, dir, empty)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	return err
}

func connect(ctx context.Context, path string) (*Store, error) {
	db, err := openDatabase(path)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	err = checkSchemaVersion(ctx, db)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("%s: %w", path, err), db.Close())
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("%s: %w", path, err), db.Close())
	}
	return &Store{path: path, db: db, conn: conn}, nil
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
		return fmt.Errorf("%w %d: this \"mm\" needs version %d. Run \"mm store upgrade\"", errSchemaVersion, version, schemaVersion)
	}
	return nil
}
