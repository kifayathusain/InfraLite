-- +goose Up
CREATE TABLE resources (
    id TEXT PRIMARY KEY,
    owner TEXT NOT NULL CHECK (owner IN ('operator-controlled','managed')),
    baseline TEXT NOT NULL
);
CREATE TABLE jobs (
    id TEXT PRIMARY KEY,
    actor TEXT NOT NULL,
    operation TEXT NOT NULL,
    target TEXT NOT NULL,
    idempotency_key TEXT NOT NULL,
    payload BLOB NOT NULL,
    request_id TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('queued','running','succeeded','failed','cancelled','needs_review')),
    message TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    UNIQUE(actor, operation, idempotency_key)
);
CREATE UNIQUE INDEX jobs_target_lock ON jobs(target) WHERE state IN ('queued','running');
CREATE TABLE job_events (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    job_id TEXT NOT NULL REFERENCES jobs(id),
    state TEXT NOT NULL,
    message TEXT NOT NULL,
    created_at INTEGER NOT NULL
);
CREATE INDEX job_event_order ON job_events(job_id,id);

-- +goose Down
DROP TABLE job_events;
DROP TABLE jobs;
DROP TABLE resources;
