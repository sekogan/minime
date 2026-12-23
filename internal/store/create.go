package store

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/sekogan/minime/internal/model"
)

const (
	privateDirectoryPattern = ".new-*"
	journalMode             = "wal"
	walSuffix               = "-wal"
	sharedMemorySuffix      = "-shm"
	directoryPermissions    = 0o700
	databasePermissions     = 0o600
)

//go:embed schema.sql
var schema string

var (
	errJournalMode = errors.New("the database does not accept the WAL mode")
	errStaleFile   = errors.New("the file belongs to a missing database")
	errWALLeft     = errors.New("the WAL file is left after the close")
)

// Create creates the database of the store in the directory. The database
// holds the model. Create also creates a missing directory. The database
// is complete as soon as it exists under its name. An existing database is
// an error that wraps fs.ErrExist. It stays as it is. A file
// "model.db-wal" or "model.db-shm" without a database is an error too.
func Create(ctx context.Context, root string, m *model.Model) error {
	if root == "" {
		return errMissingRoot
	}
	err := os.MkdirAll(root, directoryPermissions)
	if err != nil {
		return err
	}
	privateDirectory, err := os.MkdirTemp(root, privateDirectoryPattern)
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(privateDirectory) }()
	privatePath := filepath.Join(privateDirectory, databaseFileName)
	err = writeNewDatabase(ctx, privatePath, m)
	if err != nil {
		return fmt.Errorf("%s: %w", privatePath, err)
	}
	return publish(privatePath, root)
}

// publish links a complete and closed database file into the directory of
// a store under its final name. An existing database is an error that
// wraps fs.ErrExist. It stays as it is.
//
// A file "model.db-wal" or "model.db-shm" without a database is an error
// too. SQLite would apply the old content of such a file to the new
// database. Another process can publish a database at the same time and
// open it. Its files are valid. publish then returns the error for an
// existing database.
func publish(path, root string) error {
	target := filepath.Join(root, databaseFileName)
	for _, suffix := range []string{walSuffix, sharedMemorySuffix} {
		err := checkNoStaleFile(target, suffix)
		if err != nil {
			return err
		}
	}
	err := os.Link(path, target)
	if err != nil {
		return err
	}
	return syncPath(root)
}

func checkNoStaleFile(database, suffix string) error {
	_, err := os.Lstat(database + suffix)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = os.Lstat(database)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s%s: %w. Move it away or bring %s back", database, suffix, errStaleFile, database)
	}
	if err != nil {
		return err
	}
	return fmt.Errorf("%s: %w", database, fs.ErrExist)
}

func writeNewDatabase(ctx context.Context, path string, m *model.Model) error {
	err := os.WriteFile(path, nil, databasePermissions)
	if err != nil {
		return err
	}
	err = fillDatabase(ctx, path, m)
	if err != nil {
		return err
	}
	_, err = os.Lstat(path + walSuffix)
	if err == nil {
		return errWALLeft
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return syncPath(path)
}

func fillDatabase(ctx context.Context, path string, m *model.Model) (err error) {
	wanted, err := rowsFromModel(m)
	if err != nil {
		return err
	}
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
	statements := []statement{{query: "BEGIN IMMEDIATE"}, {query: schema}}
	statements = append(statements, difference(rows{}, wanted)...)
	statements = append(statements, statement{query: "COMMIT"})
	return execute(ctx, db, statements)
}

func syncPath(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(file.Sync(), file.Close())
}
