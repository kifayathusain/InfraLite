-- +goose Up
ALTER TABLE schedules ADD COLUMN destination_id TEXT NOT NULL DEFAULT '';
ALTER TABLE schedules ADD COLUMN encrypt INTEGER NOT NULL DEFAULT 0;
-- +goose Down
ALTER TABLE schedules DROP COLUMN encrypt;
ALTER TABLE schedules DROP COLUMN destination_id;
