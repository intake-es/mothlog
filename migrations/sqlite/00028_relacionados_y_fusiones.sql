-- +goose Up
-- Como la 00028 de Postgres.
ALTER TABLE events ADD COLUMN trace_id TEXT;
ALTER TABLE events ADD COLUMN span_id TEXT;
ALTER TABLE events ADD COLUMN fingerprint TEXT;
ALTER TABLE issues ADD COLUMN own_first_seen INTEGER;
ALTER TABLE issue_status_changes ADD COLUMN merged_fingerprint TEXT;
ALTER TABLE issue_assignment_changes ADD COLUMN merged_fingerprint TEXT;

CREATE TABLE issue_fingerprints (
    project_id       INTEGER NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    fingerprint      TEXT NOT NULL,
    issue_id         INTEGER NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
    grouping_version INTEGER NOT NULL DEFAULT 1,
    origin_issue_id  INTEGER NOT NULL,
    title            TEXT NOT NULL,
    culprit          TEXT NOT NULL DEFAULT '',
    type             TEXT NOT NULL DEFAULT '',
    level            TEXT NOT NULL DEFAULT 'error',
    first_release    TEXT,
    event_count      INTEGER NOT NULL DEFAULT 0 CHECK (event_count >= 0),
    first_seen       INTEGER NOT NULL,
    last_seen        INTEGER NOT NULL,
    merged_at        INTEGER NOT NULL DEFAULT (now()),
    status              TEXT NOT NULL DEFAULT 'open',
    resolved_in_release TEXT,
    fixed_in_release    TEXT,
    resolved_at         INTEGER,
    assignee            TEXT,
    assignee_kind       TEXT CHECK (assignee_kind IN ('user', 'token')),
    assignee_token_id   INTEGER,
    assigned_at         INTEGER,
    PRIMARY KEY (project_id, fingerprint)
) STRICT;
CREATE INDEX issue_fingerprints_issue_idx ON issue_fingerprints (issue_id);
CREATE UNIQUE INDEX issue_fingerprints_origin_idx ON issue_fingerprints (origin_issue_id);

CREATE TABLE issue_merges (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    issue_id       INTEGER NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
    action         TEXT NOT NULL CHECK (action IN ('merge', 'unmerge')),
    fingerprint    TEXT NOT NULL,
    other_issue_id INTEGER NOT NULL,
    other_title    TEXT NOT NULL,
    author         TEXT,
    author_kind    TEXT CHECK (author_kind IN ('user', 'token')),
    author_via     TEXT,
    source         TEXT NOT NULL CHECK (source IN ('ui', 'api', 'mcp', 'cli')),
    from_status    TEXT,
    to_status      TEXT,
    created_at     INTEGER NOT NULL DEFAULT (now()),
    CHECK ((author IS NULL) = (author_kind IS NULL))
) STRICT;
CREATE INDEX issue_merges_issue_idx ON issue_merges (issue_id, created_at);

-- +goose Down
DROP TABLE issue_merges;
DROP TABLE issue_fingerprints;
ALTER TABLE issue_assignment_changes DROP COLUMN merged_fingerprint;
ALTER TABLE issue_status_changes DROP COLUMN merged_fingerprint;
ALTER TABLE issues DROP COLUMN own_first_seen;
ALTER TABLE events DROP COLUMN fingerprint;
ALTER TABLE events DROP COLUMN span_id;
ALTER TABLE events DROP COLUMN trace_id;
