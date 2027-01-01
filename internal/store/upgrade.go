package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const (
	oldSchemaVersion = 10
	backupFileName   = "model-v10.db"
)

const (
	upgradeSchema = `ALTER TABLE tickets ADD COLUMN activity_at INTEGER;
ALTER TABLE tickets ADD COLUMN expired_at INTEGER;
ALTER TABLE sessions ADD COLUMN expired_at INTEGER;
PRAGMA user_version = 11;`
	fillActivity = `UPDATE tickets SET activity_at =
  coalesce((SELECT max(s.state_since) FROM sessions s WHERE s.ticket_id = tickets.id), ?)`
)

// Upgrade turns the database in dir from version 10 into version 11. The
// ActivityAt of a ticket becomes the latest StateSince of its sessions. It
// becomes now for a ticket without a session.
//
// Upgrade returns the path of a copy of the old database. The copy holds every
// change up to the upgrade. It replaces an earlier copy. A failed upgrade
// leaves the database as it was. Any other version and a missing database
// are errors.
func Upgrade(ctx context.Context, dir string, now time.Time) (backupPath string, err error) {
	path := filepath.Join(dir, databaseFileName)
	backupPath = filepath.Join(dir, backupFileName)
	err = upgrade(ctx, path, backupPath, now)
	if err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	return backupPath, nil
}

func upgrade(ctx context.Context, path, backupPath string, now time.Time) (err error) {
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
	return execute(ctx, db, []statement{
		{query: upgradeSchema},
		{query: fillActivity, args: []any{now.UnixMilli()}},
		{query: "COMMIT"},
	})
}

// writeBackup copies the database at path to backupPath. It replaces an existing
// file there only with a complete copy. The copy has the WAL mode too.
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
