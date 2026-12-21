-- +goose Up
CREATE TABLE app_secrets (
    app_id TEXT NOT NULL REFERENCES apps(id),
    secret_id TEXT NOT NULL REFERENCES secrets(id),
    name TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY(app_id,secret_id)
);

-- +goose Down
DROP TABLE app_secrets;
