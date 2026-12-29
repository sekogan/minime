-- A time is the number of milliseconds since 1970-01-01 in UTC.
-- A priority is 10 for minor, 20 for major, 30 for critical and 40 for
-- blocker. NULL means that no priority is set.
-- A NULL in created_at or updated_at means that the time is not known.
-- updated_at is the time of the last update in the tracker.
-- creator_session_id is no reference. The session that it names can be
-- gone. The same holds for last_refusal_creator_id and
-- last_failed_session_id.
-- is_pending_start is 1 for the first instance of a pending session.
-- start_failed_at is the time of the last failed start of the session. NULL
-- means that none failed.
-- parked_at is the time when the user parked the session. NULL means that it
-- is not parked.
-- The table limits has one row. starts_full_at is the time when all
-- automatic starts are available again. NULL means that they are.
-- starts_per_hour is the rate that this time belongs to. The columns with
-- "refusal" tell which session requests were refused. last_refusal_at and
-- last_refusal_creator_id are NULL if none was. start_failure_count is the
-- number of failed starts in a row. last_failed_session_id names the session
-- of the last one. start_retry_at is the earliest time of the next trial.
-- Both are NULL if the count is 0.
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
  is_pending_start      INTEGER NOT NULL CHECK (is_pending_start IN (0, 1)),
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
  start_failed_at         INTEGER,
  parked_at               INTEGER,
  UNIQUE (id, instance_id)
) STRICT;
CREATE INDEX sessions_by_ticket ON sessions (ticket_id);
CREATE INDEX sessions_by_instance ON sessions (instance_id);
CREATE TABLE limits (
  id                      INTEGER PRIMARY KEY CHECK (id = 1),
  starts_full_at          INTEGER,
  starts_per_hour         INTEGER CHECK (starts_per_hour > 0),
  refusal_count           INTEGER NOT NULL CHECK (refusal_count >= 0),
  last_refusal_at         INTEGER,
  last_refusal_creator_id TEXT CHECK (last_refusal_creator_id <> ''),
  start_failure_count     INTEGER NOT NULL CHECK (start_failure_count >= 0),
  last_failed_session_id  TEXT CHECK (last_failed_session_id <> ''),
  start_retry_at          INTEGER
) STRICT;
INSERT INTO limits (id, refusal_count, start_failure_count) VALUES (1, 0, 0);
PRAGMA user_version = 9;
