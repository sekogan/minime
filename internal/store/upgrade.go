package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const (
	oldSchemaVersion = 7
	backupFileName   = "model-v7.db"
)

const (
	moveOldTables = `PRAGMA defer_foreign_keys = ON;
CREATE TEMP TABLE old_tickets AS SELECT * FROM tickets;
CREATE TEMP TABLE old_instances AS SELECT * FROM instances;
CREATE TEMP TABLE old_sessions AS SELECT * FROM sessions;
CREATE TEMP TABLE old_limits AS SELECT * FROM limits;
DROP TABLE sessions;
DROP TABLE instances;
DROP TABLE tickets;
DROP TABLE limits;`
	copyOldRows = `INSERT INTO tickets (id, title, type, kind, priority, created_at, updated_at)
SELECT * FROM old_tickets;
INSERT INTO instances (id, log_offset, foreground_session_id, is_pending_start)
SELECT *, 0 FROM old_instances;
INSERT INTO sessions (id, ticket_id, work_dir, name, prompt_head, state, state_since, last_seen_at,
  instance_id, transcript_tail, has_stopped_during_turn, priority, initial_prompt, creator_session_id, created_at)
SELECT * FROM old_sessions;
REPLACE INTO limits (id, starts_full_at, starts_per_hour, refusal_count, last_refusal_at,
  last_refusal_creator_id, start_failure_count)
SELECT *, 0 FROM old_limits;`
)

// Upgrade turns the database in dir from version 7 into version 8. It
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
	return execute(ctx, db, []statement{{query: moveOldTables}, {query: schema}, {query: copyOldRows}, {query: "COMMIT"}})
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
