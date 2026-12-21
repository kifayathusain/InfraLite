-- +goose Up
CREATE TABLE apps (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    revision INTEGER NOT NULL,
    config BLOB NOT NULL,
    registry_id TEXT REFERENCES registries(id) ON DELETE RESTRICT,
    active_deployment TEXT,
    created_at INTEGER NOT NULL
);
CREATE TABLE deployments (
    id TEXT PRIMARY KEY,
    app_id TEXT NOT NULL REFERENCES apps(id),
    job_id TEXT NOT NULL UNIQUE REFERENCES jobs(id),
    config BLOB NOT NULL,
    revision INTEGER NOT NULL,
    registry_id TEXT REFERENCES registries(id) ON DELETE RESTRICT,
    image_id TEXT NOT NULL,
    digest TEXT NOT NULL,
    container_id TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL,
    created_at INTEGER NOT NULL
);
CREATE INDEX deployments_app ON deployments(app_id,created_at,id);

-- +goose Down
DROP TABLE deployments;
DROP TABLE apps;
