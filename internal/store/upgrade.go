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
	oldestSchemaVersion   = 10
	backupFileNamePattern = "model-v%d.db"
)

const (
	addActivityAndExpiry = `ALTER TABLE tickets ADD COLUMN activity_at INTEGER;
ALTER TABLE tickets ADD COLUMN expired_at INTEGER;
ALTER TABLE sessions ADD COLUMN expired_at INTEGER;`
	fillActivity = `UPDATE tickets SET activity_at =
  coalesce((SELECT max(s.state_since) FROM sessions s WHERE s.ticket_id = tickets.id), ?)`
	addRemoval = `ALTER TABLE tickets ADD COLUMN removed_at INTEGER;
ALTER TABLE sessions ADD COLUMN removed_at INTEGER;
PRAGMA user_version = 12;`
)

// Upgrade turns the database in dir from version 10 or 11 into version 12. No
// session and no ticket is removed after it. In version 10 a ticket has no
// ActivityAt. It becomes the latest StateSince of the sessions of the ticket. It
// becomes now for a ticket without a session.
//
// Upgrade returns the path of a copy of the old database. The copy holds every
// change up to the upgrade. It replaces an earlier copy. A failed upgrade
// leaves the database as it was. Any other version and a missing database
// are errors.
func Upgrade(ctx context.Context, dir string, now time.Time) (backupPath string, err error) {
	path := filepath.Join(dir, databaseFileName)
	backupPath, err = upgrade(ctx, path, now)
	if err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	return backupPath, nil
}

func canUpgrade(version int) bool {
	return version >= oldestSchemaVersion && version < schemaVersion
}

func upgradeStatements(version int, now time.Time) []statement {
	var statements []statement
	if version == oldestSchemaVersion {
		statements = append(statements, statement{query: addActivityAndExpiry}, statement{query: fillActivity, args: []any{now.UnixMilli()}})
	}
	return append(statements, statement{query: addRemoval}, statement{query: "COMMIT"})
}

func upgrade(ctx context.Context, path string, now time.Time) (backupPath string, err error) {
	db, err := openDatabase(path)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	_, err = db.ExecContext(ctx, "BEGIN IMMEDIATE")
	if err != nil {
		return "", err
	}
	defer func() { _, _ = db.ExecContext(context.WithoutCancel(ctx), "ROLLBACK") }()
	var version int
	err = db.QueryRowContext(ctx, schemaVersionQuery).Scan(&version)
	if err != nil {
		return "", err
	}
	if !canUpgrade(version) {
		return "", fmt.Errorf("%w %d: only the versions from %d to %d can be upgraded", errSchemaVersion, version, oldestSchemaVersion, schemaVersion-1)
	}
	backupPath = filepath.Join(filepath.Dir(path), backupFileName(version))
	err = writeBackup(ctx, path, backupPath)
	if err != nil {
		return "", fmt.Errorf("copy the database to %s: %w", backupPath, err)
	}
	return backupPath, execute(ctx, db, upgradeStatements(version, now))
}

func backupFileName(version int) string {
	return fmt.Sprintf(backupFileNamePattern, version)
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
	privatePath := filepath.Join(privateDir, filepath.Base(backupPath))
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
