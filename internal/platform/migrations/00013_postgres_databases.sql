-- +goose Up
CREATE TABLE postgres_databases (
    instance_id TEXT NOT NULL REFERENCES postgres_instances(id),
    name TEXT NOT NULL,
    oid INTEGER NOT NULL,
    owner TEXT NOT NULL,
    PRIMARY KEY(instance_id,name)
);
CREATE TABLE postgres_drop_previews (
    token TEXT PRIMARY KEY,
    actor TEXT NOT NULL,
    instance_id TEXT NOT NULL REFERENCES postgres_instances(id),
    name TEXT NOT NULL,
    oid INTEGER NOT NULL,
    owner TEXT NOT NULL,
    expires INTEGER NOT NULL
);
-- +goose Down
DROP TABLE postgres_drop_previews;
DROP TABLE postgres_databases;
