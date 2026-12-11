-- +goose Up
-- La traza y el span de cada evento (de contexts.trace), para saber qué
-- issues salen juntos. NULL: un evento de antes que el servicio aún no ha
-- rellenado en segundo plano; '': no trae. fingerprint es la huella con la que
-- llegó el evento cuando no es la de su issue, porque se fusionó en él; NULL,
-- la de su issue. Columnas sin valor por defecto: no reescribe la tabla. Sus
-- índices van en la 00029, sin transacción y sin bloquear events.
ALTER TABLE events
    ADD COLUMN trace_id    text,
    ADD COLUMN span_id     text,
    ADD COLUMN fingerprint text;

-- La primera vez que se vio el issue por su propia huella, antes de fusionar
-- nada en él: al separar, el que queda vuelve a ella aunque la retención haya
-- borrado sus eventos. NULL: no se ha fusionado nada en él.
ALTER TABLE issues ADD COLUMN own_first_seen timestamptz;

-- El historial de estados y asignaciones de un issue absorbido pasa al que
-- queda con la huella del absorbido en merged_fingerprint: no sale en su
-- historial y vuelve al issue de la huella al separarla.
ALTER TABLE issue_status_changes ADD COLUMN merged_fingerprint text;
ALTER TABLE issue_assignment_changes ADD COLUMN merged_fingerprint text;

-- Las huellas de los issues fusionados en otro: sus eventos van al issue que
-- quedó. Cada huella se busca con la versión de agrupación con que se abrió
-- su issue (grouping_version). origin_issue_id es el id que tenía el issue
-- absorbido; al separar la huella se le devuelve si está libre, y mientras
-- tanto lleva al issue que quedó. Los contadores son los de los eventos que
-- han llegado con esa huella. El estado y el asignado son los que tenía el
-- absorbido, para devolvérselos al separarla.
CREATE TABLE issue_fingerprints (
    project_id       bigint NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    fingerprint      text NOT NULL,
    issue_id         bigint NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
    grouping_version integer NOT NULL DEFAULT 1,
    origin_issue_id  bigint NOT NULL,
    title            text NOT NULL,
    culprit          text NOT NULL DEFAULT '',
    type             text NOT NULL DEFAULT '',
    level            text NOT NULL DEFAULT 'error',
    first_release    text,
    event_count      bigint NOT NULL DEFAULT 0 CHECK (event_count >= 0),
    first_seen       timestamptz NOT NULL,
    last_seen        timestamptz NOT NULL,
    merged_at        timestamptz NOT NULL DEFAULT now(),
    status              text NOT NULL DEFAULT 'open',
    resolved_in_release text,
    fixed_in_release    text,
    resolved_at         timestamptz,
    assignee            text,
    assignee_kind       text CHECK (assignee_kind IN ('user', 'token')),
    assignee_token_id   bigint,
    assigned_at         timestamptz,
    PRIMARY KEY (project_id, fingerprint)
);
CREATE INDEX issue_fingerprints_issue_idx ON issue_fingerprints (issue_id);
CREATE UNIQUE INDEX issue_fingerprints_origin_idx ON issue_fingerprints (origin_issue_id);

-- Fusiones y separaciones, para el historial: quién, desde dónde y con qué
-- otro issue. from_status y to_status, si el estado del issue cambió con ella.
CREATE TABLE issue_merges (
    id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    issue_id       bigint NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
    action         text NOT NULL CHECK (action IN ('merge', 'unmerge')),
    fingerprint    text NOT NULL,
    other_issue_id bigint NOT NULL,
    other_title    text NOT NULL,
    author         text,
    author_kind    text CHECK (author_kind IN ('user', 'token')),
    author_via     text,
    source         text NOT NULL CHECK (source IN ('ui', 'api', 'mcp', 'cli')),
    from_status    text,
    to_status      text,
    created_at     timestamptz NOT NULL DEFAULT now(),
    CHECK ((author IS NULL) = (author_kind IS NULL))
);
CREATE INDEX issue_merges_issue_idx ON issue_merges (issue_id, created_at);

-- +goose Down
DROP TABLE issue_merges;
DROP TABLE issue_fingerprints;
ALTER TABLE issue_assignment_changes DROP COLUMN merged_fingerprint;
ALTER TABLE issue_status_changes DROP COLUMN merged_fingerprint;
ALTER TABLE issues DROP COLUMN own_first_seen;
ALTER TABLE events
    DROP COLUMN fingerprint,
    DROP COLUMN span_id,
    DROP COLUMN trace_id;
