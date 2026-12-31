package store

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

const (
	privateDirPattern  = ".new-*"
	journalMode        = "wal"
	walSuffix          = "-wal"
	sharedMemorySuffix = "-shm"
	dirPerm            = 0o700
	databasePerm       = 0o600
)

//go:embed schema.sql
var schema string

var (
	errJournalMode = errors.New("the database does not accept the WAL mode")
	errStaleFile   = errors.New("the file belongs to a missing database")
	errWALLeft     = errors.New("the WAL file is left after the close")
)

// create creates an empty database in dir. The database is complete as
// soon as it exists under its name. An existing database is an error that
// wraps fs.ErrExist.
func create(ctx context.Context, dir string) error {
	err := os.MkdirAll(dir, dirPerm)
	if err != nil {
		return err
	}
	privateDir, err := os.MkdirTemp(dir, privateDirPattern)
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(privateDir) }()
	privatePath := filepath.Join(privateDir, databaseFileName)
	err = writeNewDatabase(ctx, privatePath)
	if err != nil {
		return fmt.Errorf("%s: %w", privatePath, err)
	}
	return publish(privatePath, dir)
}

// publish links a complete and closed database file into dir under its
// final name. An existing database is an error that wraps fs.ErrExist.
func publish(path, dir string) error {
	databasePath := filepath.Join(dir, databaseFileName)
	for _, suffix := range []string{walSuffix, sharedMemorySuffix} {
		err := checkNoStaleFile(databasePath, suffix)
		if err != nil {
			return err
		}
	}
	err := os.Link(path, databasePath)
	if err != nil {
		return err
	}
	return syncPath(dir)
}

// checkNoStaleFile rejects a WAL or shared memory file without a database.
// SQLite would apply its old content to the new database. Another process
// can publish a database at the same time. The file is then valid and the
// error wraps fs.ErrExist.
func checkNoStaleFile(databasePath, suffix string) error {
	_, err := os.Lstat(databasePath + suffix)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = os.Lstat(databasePath)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s%s: %w. Move it away or bring %s back", databasePath, suffix, errStaleFile, databasePath)
	}
	if err != nil {
		return err
	}
	return fmt.Errorf("%s: %w", databasePath, fs.ErrExist)
}

func writeNewDatabase(ctx context.Context, path string) error {
	err := os.WriteFile(path, nil, databasePerm)
	if err != nil {
		return err
	}
	err = fillDatabase(ctx, path)
	if err != nil {
		return err
	}
	return syncClosedDatabase(path)
}

// syncClosedDatabase syncs a database that no connection has open. A WAL file
// next to it is an error, because the database file alone is then not complete.
func syncClosedDatabase(path string) error {
	_, err := os.Lstat(path + walSuffix)
	if err == nil {
		return errWALLeft
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return syncPath(path)
}

func fillDatabase(ctx context.Context, path string) (err error) {
	db, err := openDatabase(path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	var mode string
	err = db.QueryRowContext(ctx, "PRAGMA journal_mode=WAL").Scan(&mode)
	if err != nil {
		return err
	}
	if mode != journalMode {
		return fmt.Errorf("%w: the mode is %q", errJournalMode, mode)
	}
	return execute(ctx, db, []statement{{query: "BEGIN IMMEDIATE"}, {query: schema}, {query: "COMMIT"}})
}

func syncPath(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(file.Sync(), file.Close())
}
