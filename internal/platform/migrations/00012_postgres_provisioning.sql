-- +goose Up
ALTER TABLE postgres_instances ADD COLUMN private_name TEXT NOT NULL DEFAULT '';
CREATE TABLE postgres_provisioning (
    job_id TEXT PRIMARY KEY REFERENCES jobs(id),
    name TEXT NOT NULL,
    image TEXT NOT NULL,
    secret_id TEXT NOT NULL REFERENCES secrets(id),
    network_id TEXT NOT NULL DEFAULT '',
    volume_name TEXT NOT NULL DEFAULT '',
    container_id TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL
);
-- +goose Down
DROP TABLE postgres_provisioning;
ALTER TABLE postgres_instances DROP COLUMN private_name;
