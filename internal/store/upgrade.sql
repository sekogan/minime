ALTER TABLE sessions ADD COLUMN creator_session_id TEXT CHECK (creator_session_id <> '');
ALTER TABLE sessions ADD COLUMN created_at INTEGER;
PRAGMA user_version = 5;
