-- A time is the number of milliseconds since 1970-01-01 in UTC.
-- A priority is 10 for minor, 20 for major, 30 for critical and 40 for
-- blocker. NULL means that no priority is set.
-- A NULL in created_at or updated_at means that the time is not known.
-- updated_at is the time of the last update in the tracker.
-- activity_at is the time of the last activity of the ticket in minime. It
-- starts when the ticket is added. It does not count the present sessions of
-- the ticket, except for the removed ones. NULL means that the time is not
-- known.
-- expired_at is the time when a check found that the session or the ticket is
-- old. The grace period before the deletion starts then. NULL means that no grace
-- period runs.
-- removed_at is the time when the user removed the session or the ticket. NULL
-- means that it is not removed.
-- creator_session_id is no reference. The session that it names can be
-- gone. The same holds for last_failed_session_id.
-- is_pending_start is 1 for the first instance of a pending session.
-- start_failed_at is the time of the last failed start of the session. NULL
-- means that none failed.
-- parked_at is the time when the user parked the session. NULL means that it
-- is not parked.
-- The table limits has one row. starts_full_at is the time when all
-- automatic starts are available again. NULL means that they are.
-- starts_per_hour is the rate that this time belongs to. start_failure_count
-- is the number of failed starts in a row. last_failed_session_id names the
-- session of the last one. start_retry_at is the earliest time of the next
-- trial. Both are NULL if the count is 0.
-- The table user_facing_errors has one row for all equal errors. instance_id and
-- session_id are no references. What they name can be gone. session_id is NULL
-- if the session is not known. count tells how often the error happened.
-- last_at is the time of the last occurrence. The row with the highest id is the
-- one that happened last.
CREATE TABLE tickets (
  id          TEXT PRIMARY KEY CHECK (id <> ''),
  title       TEXT NOT NULL,
  type        TEXT NOT NULL,
  kind        TEXT NOT NULL,
  priority    INTEGER CHECK (priority > 0),
  created_at  INTEGER,
  updated_at  INTEGER,
  activity_at INTEGER,
  expired_at  INTEGER,
  removed_at  INTEGER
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
  expired_at              INTEGER,
  removed_at              INTEGER,
  UNIQUE (id, instance_id)
) STRICT;
CREATE INDEX sessions_by_ticket ON sessions (ticket_id);
CREATE INDEX sessions_by_instance ON sessions (instance_id);
CREATE TABLE limits (
  id                      INTEGER PRIMARY KEY CHECK (id = 1),
  starts_full_at          INTEGER,
  starts_per_hour         INTEGER CHECK (starts_per_hour > 0),
  start_failure_count     INTEGER NOT NULL CHECK (start_failure_count >= 0),
  last_failed_session_id  TEXT CHECK (last_failed_session_id <> ''),
  start_retry_at          INTEGER
) STRICT;
INSERT INTO limits (id, start_failure_count) VALUES (1, 0);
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
PRAGMA user_version = 12;
