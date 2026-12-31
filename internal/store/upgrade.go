package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const (
	oldSchemaVersion = 9
	backupFileName   = "model-v9.db"
)

const upgradeSchema = `ALTER TABLE limits DROP COLUMN refusal_count;
ALTER TABLE limits DROP COLUMN last_refusal_at;
ALTER TABLE limits DROP COLUMN last_refusal_creator_id;
CREATE TABLE user_facing_errors (
  id          INTEGER PRIMARY KEY,
  instance_id TEXT NOT NULL CHECK (instance_id <> ''),
  session_id  TEXT CHECK (session_id <> ''),
  text        TEXT NOT NULL CHECK (text <> ''),
  cause       TEXT NOT NULL,
  raw_data    TEXT NOT NULL,
  count       INTEGER NOT NULL CHECK (count > 0),
  last_at     INTEGER NOT NULL,
  UNIQUE (instance_id, text)
) STRICT;
PRAGMA user_version = 10;`

// Upgrade turns the database in dir from version 9 into version 10. It
// returns the path of a copy of the old database. The copy holds every
// change up to the upgrade. It replaces an earlier copy. A failed upgrade
// leaves the database as it was. Any other version and a missing database
// are errors.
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
	err = db.QueryRowContext(ctx, schemaVersionQuery).Scan(&version)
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

// writeBackup copies the database at path. It replaces an existing file at
// backupPath only with a complete copy. After an earlier failure that file is
// as it was. The copy has the WAL mode too.
func writeBackup(ctx context.Context, path, backupPath string) error {
	dir := filepath.Dir(backupPath)
	privateDir, err := os.MkdirTemp(dir, privateDirPattern)
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(privateDir) }()
	privatePath := filepath.Join(privateDir, backupFileName)
	err = writeCopy(ctx, path, privatePath)
	if err != nil {
		return err
	}
	err = os.Rename(privatePath, backupPath)
	if err != nil {
		return err
	}
	return syncPath(dir)
}

func writeCopy(ctx context.Context, path, copyPath string) error {
	err := os.WriteFile(copyPath, nil, databasePerm)
	if err != nil {
		return err
	}
	err = executeOnce(ctx, path, "VACUUM INTO ?", copyPath)
	if err != nil {
		return err
	}
	err = executeOnce(ctx, copyPath, "PRAGMA journal_mode=WAL")
	if err != nil {
		return err
	}
	return syncClosedDatabase(copyPath)
}

func executeOnce(ctx context.Context, path, query string, args ...any) error {
	db, err := openDatabase(path)
	if err != nil {
		return err
	}
	return errors.Join(execute(ctx, db, []statement{{query: query, args: args}}), db.Close())
}
