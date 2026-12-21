-- +goose Up
ALTER TABLE backup_sets ADD COLUMN local_expired INTEGER NOT NULL DEFAULT 0 CHECK (local_expired IN (0, 1));

-- +goose Down
ALTER TABLE backup_sets DROP COLUMN local_expired;
