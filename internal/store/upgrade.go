package store

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const (
	oldSchemaVersion = 1
	backupFileName   = "model-v1.db"
)

//go:embed upgrade.sql
var upgradeSchema string

// Upgrade turns the database in dir from version 1 into version 2 in one
// transaction. It returns the path of a copy of the old database. The
// write lock is held from the copy to the commit. So the copy lacks no
// change. A failed upgrade leaves the database as it was. Any other
// version and a missing database are errors.
func Upgrade(ctx context.Context, dir string) (backupPath string, err error) {
	path := filepath.Join(dir, databaseFileName)
	backupPath = filepath.Join(dir, backupFileName)
	err = upgrade(ctx, path, backupPath)
	if err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	return backupPath, nil
}

func upgrade(ctx context.Context, path, backupPath string) (err error) {
	db, err := openDatabase(path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	_, err = db.ExecContext(ctx, "BEGIN IMMEDIATE")
	if err != nil {
		return err
	}
	defer func() { _, _ = db.ExecContext(context.WithoutCancel(ctx), "ROLLBACK") }()
	var version int
	err = db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version)
	if err != nil {
		return err
	}
	if version != oldSchemaVersion {
		return fmt.Errorf("%w %d: only version %d can be upgraded", errSchemaVersion, version, oldSchemaVersion)
	}
	err = writeBackup(ctx, path, backupPath)
	if err != nil {
		return fmt.Errorf("copy the database to %s: %w", backupPath, err)
	}
	return execute(ctx, db, []statement{{query: upgradeSchema}, {query: "COMMIT"}})
}

// writeBackup copies the last commit of the database at path. It replaces
// the copy of an earlier failed upgrade. "VACUUM INTO" does not keep the
// WAL mode, so writeBackup sets it.
func writeBackup(ctx context.Context, path, backupPath string) error {
	err := os.WriteFile(backupPath, nil, databasePerm)
	if err != nil {
		return err
	}
	err = executeOnce(ctx, path, "VACUUM INTO ?", backupPath)
	if err != nil {
		return err
	}
	err = executeOnce(ctx, backupPath, "PRAGMA journal_mode=WAL")
	if err != nil {
		return err
	}
	return errors.Join(syncPath(backupPath), syncPath(filepath.Dir(backupPath)))
}

func executeOnce(ctx context.Context, path, query string, args ...any) error {
	db, err := openDatabase(path)
	if err != nil {
		return err
	}
	return errors.Join(execute(ctx, db, []statement{{query: query, args: args}}), db.Close())
}
