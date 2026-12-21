-- +goose Up
CREATE TABLE backup_uploads (
    backup_id TEXT PRIMARY KEY REFERENCES backup_sets(id),
    destination_id TEXT NOT NULL REFERENCES destinations(id),
    intent_id TEXT NOT NULL UNIQUE
);

-- +goose Down
DROP TABLE backup_uploads;
