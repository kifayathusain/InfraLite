# HTTP, state and job contracts

Build these contracts incrementally. See [OpenAPI](openapi.yaml) for the routes shipped through Phase 4. Prefix all routes below with /api/v1. Use JSON with camelCase, opaque string IDs and UTC RFC 3339 timestamps. Lists return items and nextCursor with default 50 and maximum 200 rows. Never forward raw Docker inspect responses or unfiltered provider errors.

| Area | Representative routes |
|---|---|
| Health and auth | GET /health, GET /ready, POST /setup, POST /session, GET /session, DELETE /session |
| Overview | GET /overview, GET /events, GET /audit |
| Docker | GET /containers, GET /containers/{id}, POST /containers/{id}/actions, GET /containers/{id}/logs, GET /images, POST /images/pull, GET /volumes, GET /networks |
| Housekeeping | POST /cleanup/preview, POST /cleanup/apply |
| Registry | GET and POST /registries, POST /registries/{id}/test, GET /registries/{id}/tags |
| Apps | GET and POST /apps, POST /apps/{id}/deployments, GET /apps/{id}/deployments, POST /deployments/{id}/rollback |
| Compose | GET /projects, POST /projects/import, POST /projects/{id}/actions |
| Proxy | GET /proxy/routes, GET /proxy/logs, GET /proxy/managed, POST /proxy/preview, POST /proxy/apply, GET /proxy/revisions, POST /proxy/revisions/{id}/restore |
| PostgreSQL | GET and POST /instances, GET and POST /instances/{id}/databases, GET and POST /instances/{id}/roles, POST /instances/{id}/connections |
| Recovery | GET and POST /backups, POST /backups/{id}/verify, POST /restores, GET and POST /schedules, GET and POST /destinations |
| Jobs | GET /jobs/{id}, GET /jobs/{id}/events, POST /jobs/{id}/cancel |

Use GET for reads, POST for creation/actions, PATCH for partial edits and DELETE for removal. Document additional routes alongside each feature. Health returns minimal status. Readiness reflects core SQLite and migration status. Protect all operational routes and event streams. Before M03 expose only harmless development endpoints. Setup requires a short-lived bootstrap token and an atomic zero-admin check. Never trust arbitrary forwarding headers.

## Example request

POST /apps/{id}/deployments with an Idempotency-Key header and a CSRF token. Desired settings are saved on the application before scheduling.

```json
{
  "expectedRevision": 3,
  "mode": "upgrade",
  "expectedDigest": "sha256:0000000000000000000000000000000000000000000000000000000000000000",
  "confirmDowntime": true
}
```

Return 202 with jobId, state and a Location header. Repeated submissions with the same actor, operation, key and payload return the same job. Reject different payloads under the same key with 409. Record the resolved image digest and effective configuration revision.

Use 201 for synchronous creation, 204 for empty success, 400 for malformed input, 401/403 for authentication/permission, 404 for missing targets, 409 for drift or conflicts, 422 for invalid fields and 503 for unavailable integrations. Example conflict body follows.

```json
{"code":"revision_conflict","message":"The route changed. Refresh the preview.","requestId":"req_42","fields":{}}
```

## Durable state

| Tables | Required invariants |
|---|---|
| goose_db_version, settings | Ordered versions, unique setting keys. Use Goose's own version table |
| users, sessions, recovery_codes | Unique administrator login, hashed tokens, expiry and revocation |
| secrets, registries | Key version, nonce and ciphertext. No plaintext auth values in responses |
| resources, apps, deployments, projects | Provider identity, owner mode, baseline hash, desired revision, immutable deployment snapshots with secret references |
| proxy_revisions | Before/after hashes, protected original bytes and apply status. Host and path conflicts are checked against the authoritative Caddyfile and its adapted configuration at preview and apply |
| postgres_instances, destinations | Validated endpoint, capability flags and credential reference |
| postgres_provisioning, postgres_databases, postgres_roles, postgres_grants, postgres_drop_previews | Provisioning resource identities and retained volumes, object ownership verified against PostgreSQL OIDs, encrypted login references, explicit grant scopes and creator roles, short-lived actor-bound confirmations |
| schedules, backup_sets, artifacts | Unique schedule occurrence, manifest, size, checksum, location, verification level and expiry |
| jobs, job_events, audit_logs | Scoped idempotency, target lock, step, outcome, actor, request ID, timestamps and redacted details |

Enable SQLite foreign keys on each connection, use a busy timeout and local WAL where appropriate. Start with one writer. Test fresh startup and upgrades. No SQLite transaction spans Docker, network or file I/O. Use the SQLite backup API or a consistent snapshot, never copy only a live WAL database file.

## Operation lifecycle

1. Validate the request and authorization. For destructive operations preview exact affected IDs, dependencies and loss. Bind confirmation to actor, target, revision and expiry. Reject stale previews.
2. Persist queued intent, serialize by affected resource and recheck observed identity. Store step boundaries before irreversible effects. Acquire locks in stable order.
3. Transition queued → running → succeeded, failed, cancelled or needs_review. Accept cancellation only at safe points. On restart reconcile unfinished operations against actual state. Never blindly replay deletes, restores or password changes.
4. Publish bounded SSE progress with monotonic event IDs, reconnect support and polling fallback. Close connections on logout. Never log tokens, dumps, environment values or connection strings. Treat application log content as sensitive and render as text.
5. Record sanitized actor, action, target, outcome and correlation ID. Report partial effects and precise recovery options if compensation fails.

## Phase 5 recovery routes

All are authenticated and mutating routes require CSRF. Recovery job
submissions return 202 with `jobId` and `state`.
- `GET/POST /backups`: list checked archives or create with `instanceId` and `database`, optional `encrypt` (32 MiB maximum), or `globals` for a separate encrypted cluster export.
- `GET /backups/{id}/download`: private archive attachment, rechecked before download.
- `POST /backups/{id}/verify`: checksum and archive-list check.
- `GET/POST /schedules`: daily time (`hour`, `minute`), IANA `zone`, independent `localDays` and `cloudDays`, `enabled`, optional `destinationId` and `encrypt`, and instance/database. Saving an existing pair updates it and computes its next UTC occurrence. A missed interval submits at most one catch-up.
- `GET/POST /destinations`: bucket and prefix. `POST /destinations/{id}/test` checks listing access within the configured prefix.
- `POST /backups/{id}/upload`: `destinationId`. A pending intent is retried at the original destination. The manifest is published last and `pendingDestination` remains in backup history until both generations are recorded.
- `POST /backups/{id}/cloud-delete`: exact `confirmId`, recorded archive `generation` and verified local copy. A stale generation or active restore prevents deletion.
- `POST /restores`: `backupId`, target `instanceId`, new `database` and matching `confirmName`; optional `useCloud` retrieves the exact catalogued generation.
- `GET/POST /backup-sets`: `backupId`, relative `files`, `includeState`.
- `POST /backup-sets/{id}/stage`: verify and stage artifacts, not live replacement.
- `POST /backup-sets/{id}/restore`: stage all artifacts and restore the staged archive to `instanceId`, new `database`, matching `confirmName`.
- `POST /backups/import`: raw application/octet-stream, up to 128 MiB, with `X-Backup-Instance`, `X-Backup-Database`, `X-Backup-SHA256`, and `X-Confirm-Trusted-Archive: yes`; authenticated and CSRF-protected. Custom-format only.

The verification field distinguishes archive listing/checksum from completed
restore. Actual dataset equivalence remains a separately observed outcome.
Scheduled expiry protects a fresh verified local backup and any archives
referenced by queued or running jobs or application backup sets. For a
cloud schedule, expiry also requires a freshly verified upload to the same
destination. When a retained backup has `localExpired: true`, its catalogued
cloud generation is still available for cloud restore. Local-only actions
return 409 for that copy. Retention removes the catalog entry when neither copy remains.

## Phase 6 contracts

- `GET /security` returns TOTP enabled/availability, remaining recovery code
  count and active session count. It never returns saved factor material.
- `POST /security/totp/begin` (password reauthentication) returns a fresh
  Base32 secret and expiry. `POST /security/totp/confirm` accepts password
  and `code`, returns recovery codes once. `POST /security/totp/disable`
  requires password and current unused factor or recovery code.
- `POST /session` accepts optional `code`; when enabled, missing, incorrect
  or replayed factors return 401 `factor_required`. Recovery codes are
  consumed in the same transaction as session creation.
- `POST /security/sessions/revoke` accepts the password and revokes all other
  sessions. Every security mutation requires authenticated session/CSRF.
- `GET /audit?action=...&outcome=...&cursor=...&limit=...` filters action
  substring and exact outcome.
- `GET /jobs?cursor=...&limit=...` lists the signed-in actor's durable jobs
  without payloads. Cancellation remains queued-only. The optional webhook
  sends terminal state and opaque job ID; it is not a durable external queue.

