-- +goose NO TRANSACTION
-- +goose Up
-- Los índices de las columnas de la 00030, aparte y con CONCURRENTLY para no
-- bloquear events mientras se crean. Sin transacción: si falla a medias, el
-- índice queda inválido; IF NOT EXISTS no lo rehace, así que se borra antes.
DROP INDEX CONCURRENTLY IF EXISTS events_trace_span_idx;
CREATE INDEX CONCURRENTLY events_trace_span_idx ON events (project_id, trace_id, span_id) WHERE span_id <> '';
DROP INDEX CONCURRENTLY IF EXISTS events_issue_fingerprint_idx;
CREATE INDEX CONCURRENTLY events_issue_fingerprint_idx ON events (issue_id, fingerprint) WHERE fingerprint IS NOT NULL;

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS events_issue_fingerprint_idx;
DROP INDEX CONCURRENTLY IF EXISTS events_trace_span_idx;
