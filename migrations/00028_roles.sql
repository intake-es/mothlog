-- +goose Up
-- El rol de cada persona. member ve, comenta, asigna y cambia estados; admin
-- gestiona además proyectos, filtros, reglas de aviso, resúmenes, monitores,
-- integraciones, personas y tokens. Quien ya había entrado queda como admin;
-- después, la primera persona que entra es admin y las demás, member.
ALTER TABLE people ADD COLUMN role text NOT NULL DEFAULT 'member' CHECK (role IN ('admin', 'member'));
UPDATE people SET role = 'admin';

-- +goose Down
ALTER TABLE people DROP COLUMN role;
