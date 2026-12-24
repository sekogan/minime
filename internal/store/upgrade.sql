ALTER TABLE tickets ADD COLUMN created_at INTEGER;
ALTER TABLE sessions ADD COLUMN initial_prompt TEXT CHECK (initial_prompt <> '');
CREATE TABLE watchers (
  name      TEXT PRIMARY KEY CHECK (name <> ''),
  synced_at INTEGER NOT NULL
) STRICT, WITHOUT ROWID;
PRAGMA user_version = 3;
