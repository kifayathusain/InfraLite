-- +goose Up
CREATE TABLE issues (
 id INTEGER PRIMARY KEY,
 condition TEXT NOT NULL, target TEXT NOT NULL, evidence TEXT NOT NULL,
 first_seen INTEGER NOT NULL, last_seen INTEGER NOT NULL,
 acknowledged INTEGER NOT NULL DEFAULT 0, resolved INTEGER,
 UNIQUE(condition,target)
);
-- +goose Down
DROP TABLE issues;
