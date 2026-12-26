-- A time is the number of milliseconds since 1970-01-01 in UTC.
-- A priority is 10 for minor, 20 for major, 30 for critical and 40 for
-- blocker. NULL means that no priority is set.
-- A NULL in created_at or updated_at means that the time is not known.
-- updated_at is the time of the last update in the tracker.
-- creator_session_id is no reference. The session that it names can be
-- gone.
CREATE TABLE tickets (
  id         TEXT PRIMARY KEY CHECK (id <> ''),
  title      TEXT NOT NULL,
  type       TEXT NOT NULL,
  kind       TEXT NOT NULL,
  priority   INTEGER CHECK (priority > 0),
  created_at INTEGER,
  updated_at INTEGER
) STRICT, WITHOUT ROWID;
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
  last_seen_at            INTEGER NOT NULL,
  instance_id             TEXT REFERENCES instances (id),
  transcript_tail         TEXT NOT NULL CHECK (json_valid(transcript_tail)),
  has_stopped_during_turn INTEGER NOT NULL CHECK (has_stopped_during_turn IN (0, 1)),
  priority                INTEGER CHECK (priority > 0),
  initial_prompt          TEXT CHECK (initial_prompt <> ''),
  creator_session_id      TEXT CHECK (creator_session_id <> ''),
  created_at              INTEGER,
  UNIQUE (id, instance_id)
) STRICT;
CREATE INDEX sessions_by_ticket ON sessions (ticket_id);
CREATE INDEX sessions_by_instance ON sessions (instance_id);
CREATE TABLE watchers (
  name      TEXT PRIMARY KEY CHECK (name <> ''),
  synced_at INTEGER NOT NULL
) STRICT, WITHOUT ROWID;
PRAGMA user_version = 5;
