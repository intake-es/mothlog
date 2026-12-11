-- +goose Up
-- Cuándo dijo Linear por primera vez que no encontraba la issue de un enlace
-- al leer su estado desde un webhook: se borró o la clave no ve su equipo. El
-- historial del issue lo enseña una sola vez.
ALTER TABLE issue_links ADD COLUMN missing_at timestamptz;

-- +goose Down
ALTER TABLE issue_links DROP COLUMN missing_at;
