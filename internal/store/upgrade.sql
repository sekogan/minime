-- This turns a database of version 1 into version 2.
DROP INDEX sessions_by_ticket;
ALTER TABLE sessions RENAME TO old_sessions;
CREATE TABLE instances (
  id                    TEXT PRIMARY KEY CHECK (id <> ''),
  log_offset            INTEGER NOT NULL CHECK (log_offset >= 0),
  foreground_session_id TEXT,
  FOREIGN KEY (foreground_session_id, id) REFERENCES sessions (id, instance_id)
) STRICT, WITHOUT ROWID;
CREATE TABLE sessions (
  id                      TEXT PRIMARY KEY CHECK (id <> ''),
  ticket_id               TEXT REFERENCES tickets (id) ON DELETE RESTRICT,
  work_dir                TEXT NOT NULL,
  name                    TEXT NOT NULL,
  prompt_head             TEXT NOT NULL,
  state                   TEXT NOT NULL,
  state_since             INTEGER NOT NULL,
  state_before_dialog     TEXT CHECK (state_before_dialog <> ''),
  last_seen_at            INTEGER NOT NULL,
  instance_id             TEXT REFERENCES instances (id),
  transcript_tail         TEXT NOT NULL CHECK (json_valid(transcript_tail)),
  has_stopped_during_turn INTEGER NOT NULL CHECK (has_stopped_during_turn IN (0, 1)),
  priority                INTEGER CHECK (priority > 0),
  UNIQUE (id, instance_id)
) STRICT;
INSERT INTO instances (id, log_offset)
SELECT instance_id, log_offset FROM old_sessions WHERE instance_id IS NOT NULL;
INSERT INTO sessions (id, ticket_id, work_dir, name, prompt_head, state, state_since,
  state_before_dialog, last_seen_at, instance_id,
  transcript_tail, has_stopped_during_turn, priority)
SELECT id, ticket_id, work_dir, name, prompt_head, state, state_since,
  state_before_dialog, last_seen_at, instance_id,
  transcript_tail, has_stopped_during_turn, priority
FROM old_sessions;
UPDATE instances SET foreground_session_id = (SELECT id FROM sessions WHERE instance_id = instances.id);
DROP TABLE old_sessions;
CREATE INDEX sessions_by_ticket ON sessions (ticket_id);
CREATE INDEX sessions_by_instance ON sessions (instance_id);
PRAGMA user_version = 2;
