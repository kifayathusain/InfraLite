-- +goose Up
CREATE TABLE postgres_instances (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    host TEXT NOT NULL,
    port INTEGER NOT NULL,
    maintenance TEXT NOT NULL,
    username TEXT NOT NULL,
    tls TEXT NOT NULL,
    secret_id TEXT NOT NULL REFERENCES secrets(id),
    container_id TEXT NOT NULL DEFAULT '',
    cluster_identity TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    UNIQUE(host, port)
);
-- +goose Down
DROP TABLE postgres_instances;
