ALTER TABLE tickets ADD COLUMN updated_at INTEGER;
ALTER TABLE sessions DROP COLUMN state_before_dialog;
PRAGMA user_version = 4;
