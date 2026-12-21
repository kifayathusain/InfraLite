-- +goose Up
CREATE TABLE managed_volumes (
    name TEXT PRIMARY KEY,
    identity TEXT NOT NULL
);
CREATE TABLE protected_images (
    id TEXT PRIMARY KEY
);

-- +goose Down
DROP TABLE protected_images;
DROP TABLE managed_volumes;
