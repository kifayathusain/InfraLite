-- +goose Up
CREATE TABLE postgres_roles (
    instance_id TEXT NOT NULL REFERENCES postgres_instances(id),
    name TEXT NOT NULL,
    oid INTEGER NOT NULL,
    secret_id TEXT REFERENCES secrets(id),
    PRIMARY KEY(instance_id,name)
);
ALTER TABLE postgres_drop_previews ADD COLUMN kind TEXT NOT NULL DEFAULT 'database';
CREATE TABLE postgres_grants (
    instance_id TEXT NOT NULL REFERENCES postgres_instances(id),
    database_oid INTEGER NOT NULL,
    role_oid INTEGER NOT NULL,
    schema_name TEXT NOT NULL,
    preset TEXT NOT NULL,
    creators TEXT NOT NULL,
    PRIMARY KEY(instance_id,database_oid,role_oid)
);
-- +goose Down
DROP TABLE postgres_grants;
ALTER TABLE postgres_drop_previews DROP COLUMN kind;
DROP TABLE postgres_roles;
