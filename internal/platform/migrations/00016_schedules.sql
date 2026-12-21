-- +goose Up
CREATE TABLE schedules (
 id TEXT PRIMARY KEY,
 instance_id TEXT NOT NULL REFERENCES postgres_instances(id),
 database_name TEXT NOT NULL,
 actor TEXT NOT NULL,
 zone TEXT NOT NULL,
 hour INTEGER NOT NULL,
 minute INTEGER NOT NULL,
 local_days INTEGER NOT NULL,
 cloud_days INTEGER NOT NULL,
 next_run INTEGER NOT NULL,
 enabled INTEGER NOT NULL DEFAULT 1,
 UNIQUE(instance_id,database_name)
);
-- +goose Down
DROP TABLE schedules;
