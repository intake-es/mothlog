-- +goose Up
-- La versión de la agrupación con la que se abrió cada issue. Los que ya hay
-- se abrieron con la 1. La ingesta busca el issue de un evento con la huella
-- de la versión actual y, si no hay ninguno, con la de las anteriores.
ALTER TABLE issues ADD COLUMN grouping_version integer NOT NULL DEFAULT 1;

-- +goose Down
ALTER TABLE issues DROP COLUMN grouping_version;
