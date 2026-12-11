-- +goose Up
-- Como la 00029 de Postgres; SQLite no tiene CONCURRENTLY.
CREATE INDEX IF NOT EXISTS events_trace_span_idx ON events (project_id, trace_id, span_id) WHERE span_id <> '';
CREATE INDEX IF NOT EXISTS events_issue_fingerprint_idx ON events (issue_id, fingerprint) WHERE fingerprint IS NOT NULL;

-- +goose Down
DROP INDEX IF EXISTS events_issue_fingerprint_idx;
DROP INDEX IF EXISTS events_trace_span_idx;
