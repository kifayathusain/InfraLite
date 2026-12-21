-- +goose Up
ALTER TABLE deployments ADD COLUMN proxy_revision TEXT NOT NULL DEFAULT '';
ALTER TABLE deployments ADD COLUMN dns_status TEXT NOT NULL DEFAULT '';
ALTER TABLE deployments ADD COLUMN certificate_status TEXT NOT NULL DEFAULT '';
-- +goose Down
ALTER TABLE deployments DROP COLUMN certificate_status;
ALTER TABLE deployments DROP COLUMN dns_status;
ALTER TABLE deployments DROP COLUMN proxy_revision;
