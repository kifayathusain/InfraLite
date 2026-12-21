-- +goose Up
CREATE TABLE projects (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    source TEXT NOT NULL,
    fingerprint TEXT NOT NULL,
    containers BLOB NOT NULL,
    created_locally INTEGER NOT NULL CHECK(created_locally IN (0,1)),
    revision INTEGER NOT NULL
);
-- +goose Down
DROP TABLE projects;
