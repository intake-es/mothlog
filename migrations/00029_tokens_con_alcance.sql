-- +goose Up
-- Lo que puede hacer cada token: scope read, write (comentar, asignar y
-- cambiar estados) o admin; projects, los ids de los proyectos que ve
-- separados por espacios, o NULL si ve todos; expires_at, cuándo deja de
-- valer; created_by, la persona que lo creó. Los de antes siguen como
-- estaban: admin, todos los proyectos, sin caducidad ni dueño.
ALTER TABLE api_tokens
    ADD COLUMN scope      text NOT NULL DEFAULT 'admin' CHECK (scope IN ('read', 'write', 'admin')),
    ADD COLUMN projects   text,
    ADD COLUMN expires_at timestamptz,
    ADD COLUMN created_by text REFERENCES people (login) ON UPDATE CASCADE ON DELETE SET NULL;
CREATE INDEX api_tokens_created_by_idx ON api_tokens (created_by) WHERE created_by IS NOT NULL;

-- Los proyectos que la persona deja ver al conceder el acceso al MCP, como
-- api_tokens.projects; NULL, todos.
ALTER TABLE oauth_requests ADD COLUMN granted_projects text;
ALTER TABLE oauth_grants ADD COLUMN projects text;

-- +goose Down
ALTER TABLE oauth_grants DROP COLUMN projects;
ALTER TABLE oauth_requests DROP COLUMN granted_projects;
DROP INDEX api_tokens_created_by_idx;
ALTER TABLE api_tokens
    DROP COLUMN created_by,
    DROP COLUMN expires_at,
    DROP COLUMN projects,
    DROP COLUMN scope;
