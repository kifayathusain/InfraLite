-- +goose Up
CREATE TABLE administrator_totp (
 user_id TEXT PRIMARY KEY REFERENCES users(id),
 secret_id TEXT NOT NULL REFERENCES secrets(id),
 enabled INTEGER NOT NULL DEFAULT 0 CHECK(enabled IN (0,1)),
 pending_until INTEGER NOT NULL,
 pending_session BLOB NOT NULL,
 last_step INTEGER NOT NULL DEFAULT -1
);
CREATE TABLE recovery_codes (
 user_id TEXT NOT NULL REFERENCES users(id),
 code_hash BLOB NOT NULL,
 PRIMARY KEY(user_id,code_hash)
);
DELETE FROM audit_logs WHERE id <= (SELECT coalesce(max(id),0)-10000 FROM audit_logs) OR created_at < strftime('%s','now') - 7776000;
-- +goose StatementBegin
CREATE TRIGGER audit_retention AFTER INSERT ON audit_logs BEGIN
 DELETE FROM audit_logs WHERE id <= NEW.id - 10000 OR created_at < NEW.created_at - 7776000;
END;
-- +goose StatementEnd
-- +goose Down
DROP TRIGGER audit_retention;
DROP TABLE recovery_codes;
DROP TABLE administrator_totp;


