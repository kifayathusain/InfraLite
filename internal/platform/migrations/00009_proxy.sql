-- +goose Up
CREATE TABLE proxy_revisions (
    id TEXT PRIMARY KEY,
    job_id TEXT NOT NULL UNIQUE,
    actor TEXT NOT NULL,
    before_hash TEXT NOT NULL,
    after_hash TEXT NOT NULL,
    state TEXT NOT NULL,
    message TEXT NOT NULL DEFAULT '',
    certificates TEXT NOT NULL DEFAULT '{}',
    created_at INTEGER NOT NULL
);
CREATE INDEX proxy_revision_state ON proxy_revisions(state,created_at);
-- +goose Down
DROP TABLE proxy_revisions;
