-- +goose Up
CREATE TABLE application_backup_sets (
 id TEXT PRIMARY KEY,
 backup_id TEXT NOT NULL REFERENCES backup_sets(id),
 manifest TEXT NOT NULL,
 created_at INTEGER NOT NULL
);
-- +goose Down
DROP TABLE application_backup_sets;
