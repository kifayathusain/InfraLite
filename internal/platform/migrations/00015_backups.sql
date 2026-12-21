-- +goose Up
CREATE TABLE backup_sets (
 id TEXT PRIMARY KEY,
 instance_id TEXT NOT NULL REFERENCES postgres_instances(id),
 database_name TEXT NOT NULL,
 source_version TEXT NOT NULL,
 source_major INTEGER NOT NULL,
 tool_version TEXT NOT NULL,
 format TEXT NOT NULL,
 bytes INTEGER NOT NULL CHECK(bytes>0),
 checksum TEXT NOT NULL,
 verification TEXT NOT NULL,
 created_at INTEGER NOT NULL,
 schedule_id TEXT NOT NULL DEFAULT '',
 restored_at INTEGER,
 remote_generation TEXT NOT NULL DEFAULT '',
 remote_destination TEXT NOT NULL DEFAULT ''
);
-- +goose Down
DROP TABLE backup_sets;
