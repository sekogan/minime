CREATE TABLE limits (
  id                      INTEGER PRIMARY KEY CHECK (id = 1),
  starts_full_at          INTEGER,
  starts_per_hour         INTEGER CHECK (starts_per_hour > 0),
  refusal_count           INTEGER NOT NULL CHECK (refusal_count >= 0),
  last_refusal_at         INTEGER,
  last_refusal_creator_id TEXT CHECK (last_refusal_creator_id <> '')
) STRICT;
INSERT INTO limits (id, refusal_count) VALUES (1, 0);
PRAGMA user_version = 7;
