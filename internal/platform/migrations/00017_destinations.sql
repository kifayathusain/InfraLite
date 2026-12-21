-- +goose Up
ALTER TABLE backup_sets ADD COLUMN remote_manifest_generation TEXT NOT NULL DEFAULT '';
CREATE TABLE destinations (
 id TEXT PRIMARY KEY,
 bucket TEXT NOT NULL,
 prefix TEXT NOT NULL,
 UNIQUE(bucket,prefix)
);
-- +goose Down
ALTER TABLE backup_sets DROP COLUMN remote_manifest_generation;
DROP TABLE destinations;

