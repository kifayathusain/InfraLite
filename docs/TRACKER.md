# InfraLite implementation tracker

**Phase 7 start** — Use the [explicit Phase 7 prompt](CODEX-PROMPTS.md#start-phase-7) to begin with [M35](phases/07.md#m35). Prioritize M35–M40, then M41–M45. See verification notes below.

**Default resume** — M27 remains the earliest incomplete milestone. M27–M34 remain partial and can be resumed separately.

| ID | Phase | Deliverable | Status | Evidence or gap |
|---|---|---|---|---|
| [M01](phases/01.md#m01) | 1 | Runnable shell | Done | [Verification](#m01-verification) |
| [M02](phases/01.md#m02) | 1 | State and configuration | Done | [Verification](#m02-verification) |
| [M03](phases/01.md#m03) | 1 | Administrator access | Done | [Verification](#m03-verification) |
| [M04](phases/01.md#m04) | 1 | Docker inventory | Done | [Verification](#m04-verification) |
| [M05](phases/01.md#m05) | 1 | Overview | Done | [Verification](#m05-verification) |
| [M06](phases/01.md#m06) | 1 | Container lifecycle | Done | [Verification](#m06-verification) |
| [M07](phases/01.md#m07) | 1 | Images and housekeeping | Done | [Verification](#m07-verification) |
| [M08](phases/02.md#m08) | 2 | Secret store and registries | Done | [Verification](#m08-verification) |
| [M09](phases/02.md#m09) | 2 | Image resolution | Done | [Verification](#m09-verification) |
| [M10](phases/02.md#m10) | 2 | Deploy wizard | Done | [Verification](#m10-verification) |
| [M11](phases/02.md#m11) | 2 | Configuration and storage | Done | [Verification](#m11-verification) |
| [M12](phases/02.md#m12) | 2 | Upgrades and rollback | Done | [Verification](#m12-verification) |
| [M13](phases/02.md#m13) | 2 | Compose projects | Done | [Verification](#m13-verification) |
| [M14](phases/03.md#m14) | 3 | Inspect and import | Done | [Verification](#m14-verification) |
| [M15](phases/03.md#m15) | 3 | Route editor | Done | [Verification](#m15-verification) |
| [M16](phases/03.md#m16) | 3 | Routing options | Done | [Verification](#m16-verification) |
| [M17](phases/03.md#m17) | 3 | Safe apply and restore | Done | [Verification](#m17-verification) |
| [M18](phases/03.md#m18) | 3 | Integrated deployment | Done | [Verification](#m18-verification) |
| [M19](phases/04.md#m19) | 4 | Register instances | Done | [Verification](#m19-verification) |
| [M20](phases/04.md#m20) | 4 | Provision instances | Done | [Verification](#m20-verification) |
| [M21](phases/04.md#m21) | 4 | Database lifecycle | Done | [Verification](#m21-verification) |
| [M22](phases/04.md#m22) | 4 | Roles and grants | Done | [Verification](#m22-verification) |
| [M23](phases/04.md#m23) | 4 | Connection details | Done | [Verification](#m23-verification) |
| [M24](phases/05.md#m24) | 5 | Manual backup | Done | [Verification](#m24-verification) |
| [M25](phases/05.md#m25) | 5 | Schedules and retention | Done | [Verification](#m25-verification) |
| [M26](phases/05.md#m26) | 5 | Google Cloud Storage | Done | [Verification](#m26-verification) |
| [M27](phases/05.md#m27) | 5 | Restore wizard | Partial | [Verification](#m27-verification) |
| [M28](phases/05.md#m28) | 5 | Application backup sets | Partial | [Verification](#m28-verification) |
| [M29](phases/06.md#m29) | 6 | Account security | Partial | [Verification](#m29-verification) |
| [M30](phases/06.md#m30) | 6 | Failure handling | Partial | [Verification](#m30-verification) |
| [M31](phases/06.md#m31) | 6 | Integrated tests | Partial | [Verification](#m31-verification) |
| [M32](phases/06.md#m32) | 6 | Resource measurements | Partial | [Verification](#m32-verification) |
| [M33](phases/06.md#m33) | 6 | Build and distribution | Partial | [Verification](#m33-verification) |
| [M34](phases/06.md#m34) | 6 | Compatibility rehearsal | Partial | [Verification](#m34-verification) |
| [M35](phases/07.md#m35) | 7 | Docker-compatible host monitoring | Partial | Critical priority |
| [M36](phases/07.md#m36) | 7 | Dashboard and resource charts | Partial | Critical priority |
| [M37](phases/07.md#m37) | 7 | Container actions and existing workloads | Corrective scope verified | [Corrective verification](#phase-7-corrective-verification) |
| [M38](phases/07.md#m38) | 7 | Simplified container creation and deployment | Corrective scope verified | [Corrective verification](#phase-7-corrective-verification) |
| [M39](phases/07.md#m39) | 7 | Caddy connection wizard | Partial | Critical priority |
| [M40](phases/07.md#m40) | 7 | Existing routes and certificates | Partial | Critical priority |
| [M41](phases/07.md#m41) | 7 | Compose discovery and management | Partial | High priority |
| [M42](phases/07.md#m42) | 7 | Responsive navigation and visual redesign | Partial | High priority |
| [M43](phases/07.md#m43) | 7 | Centralized integration settings | Partial | High priority |
| [M44](phases/07.md#m44) | 7 | Health alerts and diagnostics | Partial | High priority |
| [M45](phases/07.md#m45) | 7 | Existing-host end-to-end verification | Partial | High priority |

## Work log

### M01 verification

2026-12-20 · Added the Go/chi executable, Vite/React/TypeScript client, lockfiles, embedded SPA and loopback Docker build. `npm --prefix web ci`, `npm --prefix web run build`, `go build ./cmd/server` and `TestNativeStartup` passed. `docker --context desktop-linux compose -f deploy/compose.yaml config --quiet` and the uniquely named Compose build passed. The rebuilt final image ran as UID 10001 and returned 200 for the root, a deep link, health and readiness, plus a JSON 404 for an unknown API route. Next M02.

### M02 verification

2026-12-20 · Added `internal/platform/config.go`, `state.go`, embedded SQLite migrations, health/readiness and request logging. `go test -v ./internal/platform` and the Linux platform test binary passed. They verified preserved settings after reopening, foreign keys, isolated mode state and actionable data-directory errors. `TestNativeStartup` exercised graceful shutdown. Next M03.

### M03 verification

2026-12-20 · Added administrator setup, Argon2id, login throttling, rotating hashed sessions, idle and absolute expiry, exact-origin and CSRF checks, and audit. `TestAuthLifecycle` passed setup-race, bootstrap replay, expiry, throttling, cross-origin and revocation cases. `npm --prefix web run test` passed initial setup, reload, logout, denied logs after logout and sign-in in Edge against the Go demo server. Next M04.

2026-12-21 · Enabled first-run token logging for the demo Compose project in `deploy/compose.yaml` and `internal/platform/{config,auth}.go`. Documented token retrieval in `README.md`. `go test -count=1 ./internal/platform ./cmd/server` and `go vet ./internal/platform ./cmd/server` passed. Compose config validation passed for the demo, local override and release files. On Docker Desktop, `docker --context desktop-linux compose -p <smoke-project> -f deploy/compose.yaml build infralite` and `run -d infralite` passed. The startup log token matched the token file and the disposable project was removed. Next open milestone M27.

### M04 verification

2026-12-20 · Added the negotiated Docker SDK adapter, redacted inspection and deterministic demo adapter in `internal/docker`, plus the inventory UI. `go test -v ./internal/docker` verified paging, Compose labels, self protection and zero provider writes for discovery using an HTTP engine fixture. `TestLocalDockerFixture` and `TestLocalDockerSocketRecovery` ran against Docker Engine 29.10.2 inside a disposable Linux nested daemon. The external sentinel was discovered, and the same adapter recovered after the Unix socket was moved and restored. Next M05.

### M05 verification

2026-12-20 · Added native host readings, separate manager and daemon statuses, container health counts, and recent audit activity. `TestOverviewHandlesUnavailableAndEmptySources` passed for empty and degraded inventory. The Edge journey with a controlled visibility change observed zero overview requests while hidden and bounded polling after visibility returned. Host readings were shown as unavailable in demo mode. Next M06.

### M06 verification

2026-12-20 · Added scoped ownership, mutable settings, durable jobs, job progress and audit, workload stats and bounded logs. `TestLifecycleAndPreservedVolume`, `TestDemoLogCancellation` and `TestJobRecoveryDoesNotReplay` passed stale-state, self/unmanaged protection, idempotency, cancellation and interrupted-job checks. Playwright started the demo workload, loaded logs and observed a heartbeat from the live stream. The isolated Engine journey started, paused, resumed, restarted, stopped and removed a labeled workload, read its logs, then read its preserved volume marker from a separate fixture container. The external sentinel stayed up. A follow-up Engine run exposed Docker's memory/swap update requirement. After the adapter preserved the swap allowance and sent both limits, the real fixture passed CPU, memory and restart-policy updates and read real container stats. Next M07.

### M07 verification

2026-12-20 · Added image tag/digest inspection, anonymous pulls, local bridge connect/disconnect, named-volume creation and dependency views, per-ID cleanup and disk-usage advice. `TestCleanupRechecksVolumeDependenciesAndIdentity` and `TestImageProtectionAndNetworkChanges` passed in deterministic fixtures. The real Docker fixture rejected stale cleanup of a volume referenced by a container created after preview. Playwright created a demo volume, required the exact name in a separate confirmation and completed removal. The Compose local override rendered successfully with a fixture GID. The real Engine also pulled Alpine anonymously from Docker Hub and inspected its repository digest. A separate real daemon test connected and disconnected a local bridge, checked dependencies, then removed one explicitly labeled dangling image. GHCR reference validation ran locally. A live GHCR pull was outside this verification. Next M08.

### Phase 1 regression

- `go vet ./...`, `gofmt -l cmd internal`, Windows `go build ./cmd/server`, a CGO-disabled Linux/amd64 build, frontend lint/typecheck/build and OpenAPI YAML parsing succeeded.
- The Linux Docker tests were built with `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go test -c -o .local/docker-linux-test-final ./internal/docker`. The test binary ran with the isolated Engine socket and preloaded Alpine fixture. Linux platform and server test binaries passed in a separate container with networking disabled.
- Windows Application Control intermittently blocked generated native executables. The native test and Edge demo journey passed outside the sandbox, and the Linux container checks verified the packaging and platform paths separately.
- `npm --prefix web audit --omit=dev` reported zero runtime npm advisories. The full lockfile audit reported seven moderate development-tool advisories during the image build.
- The Linux container run of `go test -race ./cmd/... ./internal/...` passed with GCC. The opt-in real Docker and browser cases were executed separately.

### M08 verification

2026-12-20 · Added a versioned AES-GCM credential store, non-overwriting `cmd/init-key`, trusted registry CRUD, credential rotation and a redirect-blocking connection probe. `go test ./internal/registry` passed restart, rotation, key failure, on-disk plaintext exclusion and cross-host credential cases. The Edge journey created and tested an encrypted registry profile, then confirmed it could not be deleted while an application referenced it. Next M09.

### M09 verification

2026-12-20 · Implemented registry manifest and paged tag requests, platform selection, digest pinning, digest change detection, local-only resolution and durable image pulls. `go test ./internal/registry` passed pull policies, changed digests, denied credentials, platform selection, missing tags, throttling and interrupted pull fixtures. The HTTP transport refuses redirects. The browser also listed a saved registry's tags. Authenticated Docker Hub and GHCR requests were exercised with deterministic fixtures. Next M10.

### M10 verification

2026-12-20 · Added application drafts, configuration and image preview, labeled deployment workloads, durable history and bounded HTTP readiness with compensation. The frontend build passed and `go test ./internal/applications ./internal/registry` passed against temporary SQLite, a fake Docker engine and a real loopback HTTP fixture. It verified a healthy deploy without publishing a host port, busy target handling and cleanup of the failed candidate with the sentinel intact. `TestLocalApplicationEngine` verified a real HTTP workload on a user-defined network, with no published host port. The Edge journey exercised configuration preview and the deploy wizard. Next M11.

### M11 verification

2026-12-20 · Added literal dotenv import, masked application-scoped secret references, volume and read-only bind validation, revisioned configuration previews, recreation and application duplication. `go test -v ./internal/applications` passed environment, malicious path, reserved mount, port and credential cases. The symlink escape subtest skipped on Windows because symlink creation was unavailable, then passed in the disposable Linux fixture. The real workload preserved a written marker across recreation. The browser saved a secret and deployed its masked reference. Next M12.

### M12 verification

2026-12-20 · Implemented candidate readiness before network alias cutover, stop/start with downtime confirmation for fixed ports and writable volumes, retained digests and configuration, and rollback with a separate deployment record. `go test ./internal/applications` passed the healthy upgrade, failed candidate preservation of the previous HTTP endpoint, and rollback to the recorded digest. After correcting a nil test fixture in the registry regression, the focused suites passed. The Linux Engine verified stop/start and candidate cutover, preservation of the previous HTTP endpoint and marker after a failed upgrade, rollback, and readiness through the packaged probe. Next M13.

### M13 verification

2026-12-20 · Added Compose project discovery, explicit import, redacted previews, source and container identity drift checks, managed file edits, and fixed-argument Compose plugin lifecycle actions. `go test ./internal/compose` passed safe-subset and missing-plugin fixtures. `TestLocalComposePlugin` passed on an isolated Linux Engine with Compose 5.8.1, applying two services and refusing a stop after their environment file changed externally. The browser demo verified project creation, preview and missing-plugin diagnostics.

### Phase 2 regression

- Verified with Linux Docker Engine 29.10.2 inside labeled disposable nested daemons. The Linux test executables were built with `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go test -c`, then run with the fixture socket. The Compose fixture used Compose 5.8.1.
- `npm --prefix web run test` passed the Edge demo journey. `npm --prefix web run lint`, `npm --prefix web run build`, `go vet ./cmd/... ./internal/...`, `go build ./cmd/...` and OpenAPI YAML parsing passed.
- Built the core and optional Compose image targets on local Docker Desktop. The core smoke test returned 200 for `/`, `/apps/example`, health and readiness, and 404 for an unknown API route. It ran as UID 10001. The optional target ran Compose 2.40.3.
- A live credentialed Docker Hub or GHCR pull remains outside local verification. The redirect, host-scoping and denied-credential cases ran against deterministic provider fixtures. No registry account is required for development.
- The complete Go suite passed under the Linux race detector with `go test -race ./cmd/... ./internal/...`. Windows Application Control intermittently rejected a generated registry test binary, so that regression was also verified on Linux.

### M14 verification

2026-12-21 · Added Caddy container discovery, mount and startup-source checks, import inventory, redacted source, adapted hosts and bounded log metadata in `internal/docker/caddy.go` and `internal/proxy/source.go` and `service.go`. `TestInspectPreservesSourceAndDetectsReadOnlyLayouts` passed in a network-disabled Linux container. The real Caddy fixture inspected the installation, aliases and existing imports without changing their original bytes. Next M15.

### M15 verification

2026-12-21 · Added new-site, edit, delete, and explicit extraction previews with an approved-host or shared-bridge destination check in `internal/proxy/editor.go`, `web/src/Proxy.tsx` and `web/src/RouteEditor.tsx`. The network-disabled Linux test binary passed `TestPreviewRouteAndExtractWithoutWrites`. It rejected duplicate and protected domains, controls, unreachable containers and complex extraction, and verified exact preservation of unrelated source and imports. Next M16.

### M16 verification

2026-12-21 · Added redirect graph checks, longest-first path routing, optional prefix stripping, header presets, compression, HTTPS settings and before-and-after source in `internal/proxy/options.go` and `web/src/RouteEditor.tsx`. The Linux fixture passed `TestRouteOptionsOrderStripAndRedirectValidation` for overlapping paths, generated strip rules, HTTPS defaults, internal CA settings and redirect loops. `TestHTTPProbeVerifiesRouteTransportAndHost` passed HTTP and trusted local HTTPS checks. `TestLocalCaddyEngine` passed real Host routing, alias, overlapping prefixes, 308 redirect and header checks with Caddy 2.10 Alpine over local HTTP. Next M17.

### M17 verification

2026-12-21 · Added signed previews, per-file atomic changes, full candidate staging, installed-binary validation and reload, protected journals, probes, revision restore and startup reconciliation in `internal/proxy/apply.go` and `files.go`, migration `00009_proxy.sql` and `web/src/ProxyRevisions.tsx`. The network-disabled Linux suite passed validation failure, external drift, partial write, reload failure, probe failure, failed recovery marked `needs_review`, restart restoration and exact original-byte checks. The real Caddy test passed apply, probe rollback and revision restore without replacing the Caddy container. Next M18.

### M18 verification

2026-12-21 · Added optional domains, candidate publication and previous-workload compensation in `internal/applications`, `internal/proxy/deployment.go`, migration `00010_app_domains.sql` and `web/src/ApplicationDomains.tsx`. The real Caddy and Docker fixture published a new app, upgraded it and verified that an injected Caddy probe failure kept the previous response serving on the same Host. The HTTP fixture leaves public DNS unverified and certificate status unknown. Routed stop/start upgrades are rejected because an existing site needs a parallel candidate for a verified switch. Next M19.

- Compiled the fixture with `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go test -c -o .local/phase3-verified.test ./internal/proxy`. In a disposable Docker Desktop Linux daemon with Caddy preloaded, ran `INFRALITE_TEST_DOCKER_SOCKET=/var/run/docker.sock /tmp/fixture-test -test.v -test.run=TestLocalCaddyEngine` successfully. Windows Application Control blocked the generated Windows test executable.
- `node node_modules/@playwright/test/cli.js test` passed the Edge journey from `web` against a disposable Linux demo console on loopback. It checked signed-out and CSRF protection, optional publication, DNS status, a failed proxy cutover and confirmation of a new Caddy route. `npm --prefix web run build`, `npm --prefix web run lint` and `go vet ./cmd/... ./internal/...` passed.
- `go test -race ./cmd/... ./internal/...` passed in a disposable Go 1.25.7 Linux container. The OpenAPI YAML parsed successfully. Public DNS and ACME issuance were outside the local fixture.

### M19 verification

Added `internal/postgres/connection.go`, `service.go`, migration `00011_postgres_instances.sql` and `web/src/Postgres.tsx`. Compiled with `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go test -c -o .local/phase4-registration.test ./internal/postgres` and ran `/tmp/fixture-test -test.v -test.run=TestLocalPostgresRegistration` in a disposable Docker daemon. PostgreSQL 18 ran on a private bridge without a published port. Discovery left cluster roles unchanged. Wrong credentials were refused without saved state, and a limited operator showed disabled capabilities and bounded log severity. Go build and the frontend build passed. Next M20.

### M20 verification

Added `internal/docker/postgres.go`, `internal/postgres/provision.go`, migration `00012_postgres_provisioning.sql` and the provisioning form. Compiled the Linux test binary and ran `/tmp/fixture-test -test.v -test.run=TestLocalPostgresProvision` in a disposable daemon using a registry-pulled PostgreSQL 18 digest. It passed private endpoint and secret-environment checks, restart persistence, existing-volume refusal and volume retention after injected startup failure. The frontend build passed. Next M21.

### M21 verification

Added `internal/postgres/databases.go`, migration `00013_postgres_databases.sql` and `web/src/PostgresDatabases.tsx`. The frontend build passed. `/tmp/fixture-test -test.v -test.run=TestLocalPostgresDatabases` passed on a disposable PostgreSQL 18 database. It covered a quoted name, duplicate creation, denied CREATEDB, owner change, active clients, external owner drift, maintenance database protection and confirmed deletion of the test-owned database. Ownership-changing operations and drops require an InfraLite-created database with a matching OID and owner. Next M22.

### M22 verification

Added `internal/postgres/roles.go`, `grants.go`, migration `00014_postgres_roles.sql` and `web/src/PostgresRoles.tsx`. `/tmp/fixture-test -test.v -test.run=TestLocalPostgresRoles` passed with real role connections on PostgreSQL 18. It verified existing and future table grants from the owner and a distinct migration creator, sequence access, denied writes and administrative actions, PUBLIC and inherited access, dependency-blocked drops, password rotation, login toggling and revocation. Generated passwords entered PostgreSQL as SCRAM verifiers. The frontend build passed. Next M23.

### M23 verification

Added `internal/postgres/connections.go`, reauthentication in `internal/platform/auth.go` and `web/src/PostgresConnections.tsx`. `TestLocalPostgresConnections` passed against PostgreSQL 18 and authenticated with the generated URI using special characters in the role, database and password. It also checked unknown passwords, no-store responses, denied reveal and audit. `TestConnectionFormatsEscapeNamesAndPasswords` and `TestClientEndpointSeparatesPrivateAndForwardedPorts` passed in a network-disabled fixture. Next M24.

- The combined local PostgreSQL test run passed all five real milestone journeys in a disposable Docker daemon. `go test -race ./cmd/... ./internal/...` passed separately in a disposable Go 1.25.7 Linux container.
- `node node_modules/@playwright/test/cli.js test tests/postgres.spec.ts` passed in Edge against the local console and actual private PostgreSQL fixture. It covered rejected credentials, database and role creation, read-only grant, wrong and correct administrator reauthentication, hiding revealed formats and the pgAdmin shortcut.
- `npm --prefix web run lint`, `npm --prefix web run build`, `go vet ./cmd/... ./internal/...` and OpenAPI YAML parsing passed.


### M24 verification

2026-12-21 — Manual backup uses a private partial file, checks the tool exit and archive listing before finalization, and records source and tool versions, format, bytes and SHA-256. History supports verification and private download. The encrypted globals export excludes role passwords. Updated `internal/backups/{tools,encryption,service}.go` to check compatibility and record the actual `pg_dumpall` version for globals.

- Compiled with `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go test -c -o .local/m24-backups.test ./internal/backups`. Ran `docker --context desktop-linux exec --user postgres --env INFRALITE_TEST_PG_HOST=127.0.0.1 --env INFRALITE_TEST_BACKUP_SMALL_ROOT=/m24-small $id /tmp/m24-backups.test '-test.v' '-test.count=1'` on Engine 29.10.2. The network-disabled PostgreSQL 18.6 fixture used matching client tools. `TestLocalPostgresManualBackup` passed for populated plain and encrypted archives, encrypted globals, metadata and corruption checks, a real `pg_dump` permission failure, and insufficient space on an 8 MiB tmpfs. Failed backups left no final file, partial file or catalog row. The space case exercised preflight. The deterministic tool failure covered cleanup after a partial write. Teardown checked the run label and immutable container ID before removing the fixture.
- The full backup package passed in the Docker fixture, including `TestM24BackupRoutes` for authentication, CSRF, validation, history, private download and rejection of a corrupted archive. The companion real restore regression verified rows, index, foreign key and next sequence value in a fresh database. M27 has additional acceptance cases.
- Updated `web/tests/backups.spec.ts` to use role-based selectors and cover encrypted backup submission, history, the download link, verification and the separate globals export. `node node_modules/@playwright/test/cli.js test tests/backups.spec.ts` passed in Edge with the opt-in mocked API and an ephemeral loopback Vite port.
- Native `go test -count=1 ./internal/backups ./cmd/recover-artifact`, `go vet ./cmd/... ./internal/...`, gofmt, `npm.cmd --prefix web run lint` and `npm.cmd --prefix web run build` passed. The reproducible fixture commands are in [TESTING.md](TESTING.md#phase-5-fixture-commands).

### M25 verification

2026-12-21 — Finished independent local and cloud expiry in `internal/backups/{schedule,service,gcs}.go` and migration `00021_backup_local_expiry.sql`. Cloud-only backups remain available for generation-pinned recovery. Expiry requires a fresh verified backup and protects queued or running work and application backup sets. Schedules use daily IANA wall time. Optional Docker cleanup uses a single environment-configured immutable image ID at 03:00 UTC, with fresh removal checks in `internal/docker/housekeeping.go`, shared scheduling through `cmd/server/main.go`, and outcomes in Jobs.

- Compiled with `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go test -c -o .local/m25-backups.test ./internal/backups`. Ran `docker --context desktop-linux exec --user postgres --env INFRALITE_TEST_PG_HOST=127.0.0.1 --env INFRALITE_TEST_BACKUP_SMALL_ROOT=/m24-small $id /tmp/m25-backups.test '-test.v' '-test.count=1'` in a network-disabled PostgreSQL 18.6 fixture on Engine 29.10.2. The full package passed. `TestLocalPostgresScheduledBackup` observed overlap rejection, a real scheduled dump, a denied upload with a durable failure event and retained old copies, then a verified upload and expiry while a running restore's archive remained protected. `TestLocalPostgresScheduledRestart` killed the worker during a real lock-blocked `pg_dump`. Reopening SQLite recorded `needs_review`, and the same occurrence produced no new job or artifact. Cloud responses came from a loopback fake.
- `TestM25DailyAndCatchup`, `TestM25CloudAndLocalExpiry` and `TestM25CleanupOccurrence` passed in the same fixture. They cover Asia/Kolkata, both DST transitions, one catch-up, preserving previous copies when a dump fails, separate expiry periods, cloud-only retrieval and deletion pinned to exact generations. The authenticated route fixture also passed for CSRF and invalid time zones.
- Compiled with `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go test -c -o .local/m25-docker.test ./internal/docker`. On Docker Desktop, ran the binary with `'-test.v' '-test.count=1' '-test.run=^TestLocalDockerNetworkAndImageCleanup$'` and `INFRALITE_TEST_DOCKER_SOCKET=/var/run/docker.sock INFRALITE_TEST_DOCKER_IMAGE=alpine:3.23` inside a temporary isolated Docker daemon. The fixture refused the exact protected image, removed it once eligible and verified the separate base image remained. Both Docker Desktop fixtures were removed after their labels and IDs were checked.
- Updated `web/src/Backups.tsx` and `web/tests/backups.spec.ts`. Both opt-in Playwright checks passed with `node node_modules/@playwright/test/cli.js test tests/backups.spec.ts` in Edge against a temporary Vite server and mocked API. Frontend lint/build, `go vet ./cmd/... ./internal/...`, local Compose config expansion and OpenAPI YAML parsing passed. [Fixture commands](TESTING.md#phase-5-fixture-commands). Next M26.
- Windows Application Control blocked two executables during `go test -count=1 ./cmd/... ./internal/...`. Applications passed on native retry. Platform remained blocked on Windows, so its Linux binary from `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go test -c -o .local/m25-platform.test ./internal/platform` ran and passed with `'-test.count=1'` in a network-disabled Docker Desktop Alpine container. The other native packages passed in the original run.

### M26 verification

2026-12-21 — Completed destination validation, bounded resumable transfer and retry, durable upload intent in migration `00022_backup_upload_intents.sql`, manifest-last publication and exact-generation removal in `internal/backups/{gcs,service,schedule}.go`. Added opt-in ADC via the official Go OAuth2 library in `gcs_credentials.go` and `cmd/server/main.go`. Token-file credentials remain supported and take priority. The UI in `web/src/Backups.tsx` exposes the pending upload's original destination and submits the displayed generation for deletion.

- Compiled with `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go test -c -o .local/m26-backups.test ./internal/backups`. Ran `docker --context desktop-linux exec --user postgres --env INFRALITE_TEST_PG_HOST=127.0.0.1 --env INFRALITE_TEST_BACKUP_SMALL_ROOT=/m24-small $id /tmp/m26-backups.test '-test.v' '-test.count=1'` in a disposable network-disabled PostgreSQL 18.6 container on Engine 29.10.2. The full backup package passed, including the authenticated destination routes, ADC refresh at a local token endpoint, permission denial, checksum mismatch, server-committed partial range resume and stale-generation rejection.
- `TestLocalPostgresGCS` passed with real PostgreSQL tools and a loopback fake bucket. It kept the local copy after manifest denial, refused an existing object with a foreign upload marker, recovered publication after SQLite reopened and after a catalog commit failure, restored the recorded cloud generation into a fresh database, and retried a failed deletion without affecting a separate object or the local archive. The restored rows, index, foreign key and next sequence value matched the fixture. The container was removed after verifying its ID and run label. Live Cloud Storage and real Google credentials were outside the fixture.
- `node node_modules/@playwright/test/cli.js test tests/backups.spec.ts` passed all three Edge cases, including connection testing, retrying at the pending destination and submitting the displayed generation for removal. `go vet ./cmd/... ./internal/...`, `go build -o .local/m26-server.exe ./cmd/server`, `go mod verify`, frontend lint/build, local Compose expansion and OpenAPI parsing passed. Native tests passed for platform, server and offline recovery. Windows Application Control blocked the initial native backup test executable. `go test -count=1 ./internal/backups` passed on native retry.

[Fixture commands](TESTING.md#phase-5-fixture-commands). Next M27.

### M27 verification

2026-12-21 — Added `restore.go` and PostgreSQL adapter methods to check the live cluster, reject older target/client versions and create a fresh recorded database. Uses `pg_restore --exit-on-error --single-transaction --no-owner --no-privileges` against trusted local archives only. Added deterministic compatibility and failure tests and opt-in `TestLocalPostgresBackupRestore` for rows, indexes, foreign keys and sequence behavior. The first test run failed at the prerequisite archive hard link; rerun was blocked. Real restore, grants remapping, uploaded/GCS archive inputs, extension/target storage preflight and existing-target replacement are not complete. Status Partial.

2026-12-23 — Ran the M27 suite in a uniquely labeled, network-disabled `postgres:18-alpine` fixture on Docker Desktop with PostgreSQL 18.6, matching client tools and no published ports. Built with `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go test -c -o .local/m27-restore-linux.test ./internal/backups`. Copied the binary into the fixture and ran `docker --context desktop-linux exec --user postgres --env INFRALITE_TEST_PG_HOST=127.0.0.1 <fixture-id> /tmp/m27-restore.test '-test.v' '-test.count=1' '-test.run=^(TestLocalPostgresBackupRestore|TestM27.*)$'`.

- `TestLocalPostgresBackupRestore` passed in 8.37 seconds. A real `pg_dump` archive was published and restored by `pg_restore` into a fresh database. The test verified two joined rows, the named index, the foreign key and the next identity value of 3. The current archive finalization uses a same-directory rename. The historical hard-link failure did not recur.
- `TestM27RestoreOnlyFresh`, `TestM27CloudRestore` and `TestM27TrustedImport` also passed. These cover older-target rejection and restore failure recovery, exact-generation and checksum checks against a fake GCS endpoint, and trusted import checksum validation with fixture tools.
- Corrected the Docker copy destination quoting, verified fixture identity before stopping it, and confirmed auto-removal. No application code change was needed. M27 remains Partial. Real uploaded and cloud-archive restores, grant remapping, extension and target storage preflight, and existing-target replacement remain outside this verification.

### M28 verification

2026-12-21 — Added `sets.go`, migration 00018, approved regular-file selection, checked logical archive, optional consistent SQLite snapshot, manifest and staged checksum verification. The fixture includes a marker, traversal rejection and missing-artifact check. Initial run failed at the prerequisite archive hard link; rerun blocked. Named-volume collection, app quiescence/resume and a complete isolated database + file recovery rehearsal remain pending; files are staged separately and the master key must be recovered separately. Status Partial.

### Phase 5 regression and next work

- `npm.cmd --prefix web run build` and `npm.cmd --prefix web run lint` passed.
- `go build ./cmd/server` and `go vet ./cmd/... ./internal/...` passed during implementation. The deterministic suite initially executed, but final runs of `go test -v ./internal/backups` and the compiled workspace test binary were blocked by Windows Application Control. Do not count the blocked runs as passes.
- No real PostgreSQL or Docker mutation was performed. The local Docker socket was denied and no PostgreSQL client was installed on PATH. The opt-in real PostgreSQL fixture is not run.
- The optional recovery Docker target has not been built. No production hosts, credentials, or deployment were accessed.
- Finish and verify M24–M28 before M29. Phase 6 remains untouched.



- Final compile-only recovery suite: `go test -c -o .local/phase5-final.test.exe ./internal/backups` succeeded; `go vet ./cmd/... ./internal/...` and `go build ./cmd/server` succeeded. OpenAPI parsed with the local js-yaml package.
- Added `web/tests/backups.spec.ts` (explicit mocked API fixture). Vite started on loopback port 5179, but `node node_modules/@playwright/test/cli.js test tests/backups.spec.ts` failed at Edge launch (browser closed / Crashpad named-pipe error), before any UI assertions. The Vite process was stopped. Browser coverage is unverified.


### Phase 5 regression during Phase 6

2026-12-21 — The full native command `go test -count=1 ./cmd/... ./internal/...` successfully executed all ordinary package suites, including `internal/backups` (5.609s). This verifies the corrected archive rename, deterministic publication/integrity, daily scheduler, fake GCS success/denial/retry/checksum/stale generation, fresh restore adapter and marker staging fixture. The final targeted rerun of backups was subsequently prevented by Windows Application Control; the prior observed pass remains evidence for that revision. Real PostgreSQL backup/restore, globals/encryption, cloud retention, additional restore inputs and full application sets remain Partial as described above.

### M29 verification

2026-12-21 — Added `internal/platform/security.go`, migration 00019, security routes and login factor consumption in `auth.go`, bounded searchable audit in `audit.go` and `internal/docker/overview.go`, plus `web/src/Security.tsx` and factor-aware sign-in. TOTP is optional, encrypted using the configured master key; recovery codes are high-entropy, hashed, and consumed atomically with session creation. Enrollment is session-bound/expiring; enabling/disabling revokes other sessions. Native `TestAuthLifecycle`, `TestSecurityEnrollmentRecoveryAndRevocation`, `TestTOTPRFCVector`, and `TestAuditBoundedRetention` passed (including CSRF, replay, single-use recovery, revocation and absence of seeded secrets in logs). The final platform package rerun passed after the factor-input and migration retention refinement. Frontend build/lint passed. Browser interaction is unverified because Edge launch failed. Status Partial.

### M30 verification

2026-12-21 — Added `internal/platform/notifications.go`, durable paginated job history and safe interrupted-job diagnostics in `jobs.go`, optional HTTPS notification wiring, `web/src/Jobs.tsx`. `TestJobRecoveryDoesNotReplay`, `TestJobNotificationFailureDoesNotChangeOutcome`, and `TestWebhookRetryIsBounded` passed. `INFRALITE_TEST_CRASH=1 go test -count=1 -v ./internal/platform -run '^TestJobProcessCrashRecovery$'` passed (a real child running the job worker was killed after writing one test-owned fixture marker; restart classified its persisted state as needs_review and did not replay). This is a disposable file-side-effect fixture, not a real provider crash. No actual webhook or external host was contacted; the retry fixture used local TLS. Job-history UI browser acceptance remains unverified. Status Partial.

### M31 verification

2026-12-21 — Added keyboard skip navigation and focus target, responsive overflow fixes and system dark-theme CSS, security and jobs assertions in `web/tests/console.spec.ts`, and repeat runner `web/tests/repeat.mjs`. `npm.cmd --prefix web run test:repeat` launched two independent native demo consoles, but both Playwright runs failed before assertions because Edge exited during launch (Crashpad named-pipe errors). The repeat runner now explicitly selects only the demo spec, rather than opt-in PostgreSQL/mocked-backup specs. Final frontend build/lint passed. The full ordinary native package regression passed; isolated real Docker/Compose/Caddy/PostgreSQL fixture suites and browser sentinel/teardown acceptance remain unverified in this workspace. Status Partial.

### M32 verification

2026-12-21 — Added opt-in `cmd/server/benchmark_test.go` using OS process RSS and CPU time, five-second intervals, default five-minute scenario duration. Native `INFRALITE_TEST_BENCH=1 INFRALITE_TEST_BENCH_SECONDS=5 go test -v ./cmd/server -run '^TestLocalResourceMeasurements$' -count=1` passed. Windows/amd64, Go 1.25.7, demo (3 containers), manager + Go test harness, 5-second warm-up and one 5-second sample per scenario: idle peak RSS 151.04 MiB / CPU 0.00%; overview polling 151.19 MiB / 0.00%; demo log stream 151.24 MiB / 0.00%. RSS exceeds the architecture's 30–60 MiB idle/under-100 MiB typical goals, but includes the test harness and follows Argon2 login; a short sample cannot establish steady-state or sub-1% CPU. Full-duration Linux manager-only measurements, backup peak/client subprocesses, compressed image sizes and capacity tuning remain pending. Docker daemon access denied. Status Partial.

### M33 verification

2026-12-21 — Added `.github/workflows/ci.yml`, `fixtures.yml`, `release.yml`, `deploy-existing.yml`, `deploy/compose.release.yaml`, `deploy/install.sh` and optional full image target with Compose/PostgreSQL tools. Release build is manual, multi-arch, and publishing is explicit opt-in. Existing-release workflow produces a validated plan only; actual operator-controlled install/upgrade uses the local shell script and requires explicit context/apply. Parsed all workflow YAML with local js-yaml, and `docker --context desktop-linux compose -f deploy/compose.yaml config --quiet`, local override with fixture GID, release+local expansion all passed. Git Bash `-n` and both installer dry-run attempts were blocked by MSYS access denied (NtCreateDirectoryObject). Image build failed at Docker buildx lock access denied. Native `go build ./cmd/server` and `TestNativeStartup` passed in ordinary regression. No external image was pushed and no live deployment was performed. Shell runtime, actionlint, Docker build/smoke and optional workflows not executed. Status Partial.

### M34 verification

2026-12-21 — Added `deploy/rehearsal/compose.yaml` with two externally owned web services, Caddy 2.10, PostgreSQL 18, private database network and named volumes, marker pages and SQL fixture, plus `docs/REHEARSAL.md` adoption/coexistence/backup/restore/removal instructions. `docker --context desktop-linux compose -p infralite-rehearsal-syntax -f deploy/rehearsal/compose.yaml config --quiet` passed. Socket access remains denied; the fixture was not started and original marker/volume preservation, failed-update and real database restore/removal journeys not observed. No live host was accessed. Status Partial.

### Phase 6 regression

- Full ordinary native `go test -count=1 ./cmd/... ./internal/...` passed all packages (opt-in external fixtures not counted as passes).
- After final changes, platform and server targeted reruns passed; backups targeted rerun was blocked by intermittent Application Control. `go vet ./cmd/... ./internal/...`, `go build ./cmd/server`, gofmt and frontend build/typecheck/lint passed. OpenAPI YAML parsed with js-yaml.
- All six Phase 6 milestones have implementation changes or fixture tooling and remain Partial. There is no later planned phase.


## Recovery completion follow-up (2026-12-21)

These entries record the follow-up implementation. See the individual milestone entries for subsequent acceptance results.

- **M24:** Added AES-GCM encrypted archive format with authenticated backup ID, separate mandatory-encrypted globals export (role passwords excluded), verification/download/decryption flow, and offline `cmd/recover-artifact` command. Changed `internal/platform/secrets.go`, `internal/backups/{encryption,service,restore,sets}.go`, server wiring and UI. `TestM24EncryptedAndGlobals` and `TestRecoverArtifact` passed for wrong key, invalid globals export, no plaintext publication or partial leak, correct offline decryption and non-overwriting output. Encryption has a 32 MiB plaintext cap and uses private temporary files. See [M24 verification](#m24-verification) for the real fixture results.
- **M25:** Migration 00020 added destination and encryption settings. [M25 verification](#m25-verification) records the independent retention, restart and optional Docker cleanup follow-up.
- **M26:** Added generation-pinned retrieval with a catalog size bound, SHA-256 and archive listing. [M26 verification](#m26-verification) records the later ADC, resumable publication and real PostgreSQL restore fixture results.
- **M27:** Added confirmed trusted custom archive import, 128 MiB limit, SHA-256 verification, bounded version header from pg_restore listing and client-major compatibility, imported archive catalog, cloud retrieval selection and fresh database restore. `TestM27TrustedImport` passed with deterministic tools; `TestM27CloudRestore` rejects bad/stale responses without creating target and cleans temporary files. Wrong-key check in M24 fixture. Imported archive source-name metadata is operator-provided, and arbitrary archives must be trusted because they may execute database code. Existing-target replacement remains disabled; role remapping and extension/target-space preflight remain incomplete. No populated real database equivalence observed.
- **M28:** Added set restore job and UI using the checked staged archive, not the original file. `TestM28RestoreFromStagedSet` passed after deleting the original archive; verified the staged file marker and adapter restore invocation. Files stay in staging for operator review. Named-volume discovery, coordinated quiesce/resume, and full real application recovery remain unimplemented/unverified. Never copies live PGDATA.
- **Regression:** `go test -count=1 ./internal/backups ./cmd/recover-artifact` passed (4.721s/5.752s). `go test -count=1 ./cmd/... ./internal/...` passed all executable package suites except Compose, whose test binary was initially blocked by Windows Application Control; subsequent `go test -count=1 ./internal/backups ./internal/compose` passed both (7.001s/3.959s), including trusted import. Earlier isolated backup test launch was also blocked, followed by observed passes. `npm.cmd --prefix web run build` and `npm.cmd --prefix web run lint` passed after the new UI/import flow. `go vet ./cmd/... ./internal/...` passed. No live host, credential, cloud account, publish or deployment touched.
- **Phase 6:** No new acceptance status claimed. Full-duration resource benchmarks and the release and rehearsal checks remain pending.

## Phase 7 implementation and verification (2026-12-22)

Partial means implementation landed but some acceptance cases are outstanding. Later regression results below supersede intermediate failures.

- **M35** cmd/collector, cmd/server, internal/docker/overview, web/src/Overview and deploy/compose.metrics.yaml. go test ./internal/docker ./cmd/collector passed including TestSnapshot. docker version denied on desktop-linux pipe. Linux comparison pending. Next M36.

- **M36** internal/docker/sampling.go and Overview.tsx. go test ./internal/docker passed including history eviction, npm.cmd --prefix web run typecheck clean. Rate and ranking browser checks pending. Next M37.

- **M37** internal/docker and Inventory.tsx, ContainerActions.tsx. go test ./internal/docker and npm.cmd --prefix web run typecheck passed. Page-local search/sort, row details and sequential bulk submission. Real restart, retention and mixed results pending. Next M38.

- **M38** Applications.tsx, Inventory.tsx, Overview.tsx share draft and deployment history. npm.cmd --prefix web run typecheck clean. go test ./internal/applications blocked twice by Windows Application Control. Local HTTP deployment unverified. Next M39.

- **M39** internal/docker/caddy.go, internal/proxy/service.go, Proxy.tsx. Added connection test and deployment-selected authority diagnostics. go test ./internal/proxy compiled but Windows blocked launch. Private writes pending. See saved selection follow-up below. Next M40.

- **M40** internal/proxy and Proxy.tsx. go test ./internal/proxy ./internal/applications passed on retry including private inspection, single-file upstream and local TLS fixture. npm.cmd --prefix web run build passed. No private API writes or real Caddy restart verified. Next M41.

- **M41** internal/compose and Compose.tsx. go test ./internal/compose and npm.cmd --prefix web run typecheck passed. Import preview checks redaction, drift and no adoption before save. Real service isolation pending. Next M42.

- **M42** App.tsx, style.css, tests/console.spec.ts. npm.cmd --prefix web run build passed. Edge Playwright started for three widths, two themes and focus return. Complete contrast and all-route coverage pending. Next M43.

- **M43** Settings.tsx, App.tsx and Overview.tsx reuse authenticated read endpoints and link to existing credential forms. npm.cmd --prefix web run lint and typecheck passed. Actual integration recovery pending. Next M44.

- **M44** Migration 00023, platform/issues.go, Docker sampling, proxy probes, jobs and Issues.tsx. go test ./internal/platform ./internal/docker ./internal/proxy ./cmd/server passed except proxy launch blocked by Application Control. Controlled-clock threshold and recurrence tests passed. npm.cmd --prefix web run build passed. Real alert recovery pending. Next M45.

- **M45** web/rehearsal.mjs, deploy/rehearsal/workloads, docs/REHEARSAL.md and web/tests/console.spec.ts. node --check web/rehearsal.mjs and docker compose config --quiet for both rehearsal manifests and demo + local + metrics overlays produced no errors. docker --context desktop-linux version denied Engine pipe. No populated rehearsal, live host comparison or M32 overhead measurements. Next M35 real acceptance and outstanding Phase 7 gaps.

### Phase 7 follow-up and final regression

- M35 added deploy/infralite-collector.service and upgrade steps in INSTALL-GOOGLE-VM.md. The collector reads its own Linux OS. Do not infer Windows host metrics from a Docker Desktop VM. Linux cross-builds of cmd/collector and cmd/server succeeded with GOOS=linux CGO_ENABLED=0. No host runtime comparison performed.
- M36, M37, M38, M42 and M43 browser evidence includes real Chrome rendering of dashboard rates, reset suppression, ranking, degraded Docker, inventory search, both creation entry points sharing one URL, deployment, settings, drawer Escape/focus return and Overview overflow at 360/768/1440 in both system themes. Browser data came from the Go demo and deterministic API fixtures. No real Docker lifecycle evidence. Search and sort are scoped to the current page. Bulk actions use individual jobs. Draft storage and encrypted variables follow save. Settings counts are inventory evidence only.
- M39 and M40 added internal/proxy/selection.go and selection_test.go, Caddy candidate discovery in internal/docker/caddy.go and the Proxy.tsx selection form. TestInspectionSelection passed for no-save tests, persistence across service construction, stale revisions, read-only access and environment precedence. Selection uses existing SQLite settings. Caddyfile edits use existing revision and probe flows. Private Admin API writes remain unimplemented because exclusive writer and restart durability cannot be established by live JSON inspection. Existing single-file binds remain inspection only. No expired-certificate fixture or real two-site restart observed.
- M44 uses migration 00023. Tests cover sustained crossings, missing data, acknowledgement, resolution and recurrence. Health is independent of Caddy write access. Failed jobs remain historical. Certificate monitoring checks up to 12 observed hosts per cycle. The real M45 helper includes a controlled health failure and recovery, Compose marker and sibling checks and manager restart. It was syntax-checked only.
- Final `go test ./cmd/... ./internal/...` passed (exit 0, some cached). Earlier Windows Application Control denials were intermittent. `go vet ./cmd/... ./internal/...` passed. `npm.cmd --prefix web run lint` and `npm.cmd --prefix web run build` passed. Edge failed to launch, an earlier Chrome run used an older embedded build, and a later run failed at domain configuration. With freshly built assets, TMP and TEMP set to the local Go temp directory, INFRALITE_BROWSER_CHANNEL=chrome and INFRALITE_BACKUP_UI_FIXTURE=1, `npm.cmd --prefix web test` passed 5 tests in Chrome and skipped one opt-in PostgreSQL journey. No private PostgreSQL fixture was supplied.
- `docker compose -f deploy/rehearsal/compose.yaml config --quiet` and the equivalent for deploy/rehearsal/workloads/compose.yaml passed. With INFRALITE_DOCKER_GID=999, `docker compose -f deploy/compose.yaml -f deploy/compose.local.yaml -f deploy/compose.metrics.yaml config --quiet` passed. These are configuration checks only. No Docker resources were created or mutated. No idle or polling overhead measured. Next acceptance work starts with M35 on an isolated Linux Engine, followed by the outstanding cases above. No publish, push, VM access or deployment.

### Phase 7 Docker Desktop retry

- Both local contexts rejected Docker API access. The workspace approval policy rejected escalation for docker --context desktop-linux version. With INFRALITE_TEST_DOCKER_SOCKET=npipe:////./pipe/dockerDesktopLinuxEngine and INFRALITE_TEST_DOCKER_IMAGE=alpine:3.23, go test -count=1 -run '^TestLocalDockerFixture$' -v ./internal/docker failed on initial image lookup before mutation. M35 and M45 still need an accessible isolated Linux daemon.
- M37 internal/docker/lifecycle_test.go added removal checks for self, Compose, replaced, drifted, discovered and controlled targets. M40 internal/proxy/probe_test.go added a local expired TLS fixture with wrong-host and unavailable-listener checks. In go test -count=1 ./internal/docker ./internal/proxy the Docker package passed. Windows Application Control blocked proxy test launch including standalone and focused retries. New TLS case unverified. go vet ./internal/docker ./internal/proxy passed.

### Phase 7 corrective verification

2026-12-22. M37 and M38 reopened because the Phase 7 inventory still excluded active application containers from lifecycle actions. Compose labels and explicit standalone adoption now exercise separate ownership checks.

| ID | Implementation and observed evidence |
| --- | --- |
| M37.1 | `internal/docker/control.go`, `bulk.go`, `internal/applications/runtime.go`, `internal/compose/container.go` and server wiring. Burst size is limited to ten. `TestBulkLifecycleReturnsIndependentResults` passed with an accepted target, protected target and idempotent replay. |
| M37.2 | Existing `resources` records store full ID, chosen level and a baseline digest. No schema migration. Docker Desktop `TestLocalDockerFixture` passed against an unlabeled Caddy/Alpine container with stop, start, restart, full adoption, release while running, re-adoption, resource updates and retained volume data. |
| M37.3 | `web/src/Inventory.tsx`, `ContainerActions.tsx` and `resources.ts` add server-side filters before pagination, direct row actions, bounded bulk results and native dialogs. The Chrome console suite passed with 360/768/1440 px checks in light and dark themes. |
| M37.4 | Docker previews bind confirmation to the actor, identity and revision. Running removal stops first. InfraLite-managed Caddy route cleanup is optional for eligible standalone and app containers. The project-scoped Compose job previews and removes one stopped member. The Docker fixture read its volume marker after removal and Chrome exercised confirmation cancellation. |
| M38.1 | `internal/applications/delete.go`, `runtime.go` and `web/src/Applications.tsx`. `TestLocalApplicationEngine` passed against Docker Desktop from a disposable Linux Go container. It covered HTTP readiness, stop/start/restart/pause/resume, removal with configuration retained, redeployment and deletion. |
| M38.2 | The quick flow deploys through the same draft and deployment jobs. The advanced flow saves the draft before editing variables, encrypted secrets and storage. Chrome verified quick deploy and redeploy. Docker HTTP health check configuration is available for images that have wget. `TestLocalHTTPHealthCheck` passed in 7.95 seconds on Docker Desktop against Caddy Alpine. |
| M38.3 | `internal/docker/overview.go`, `web/src/Overview.tsx`, and the Compose files add mode and Engine diagnostics. Chrome verified the persistent demo banner and connection retry with a deterministic unavailable response. Local and release-plus-local Compose syntax checks passed. Rendered Compose configuration showed demo on 127.0.0.1:9090 with `state` and local on 127.0.0.1:9091 with `local-state`. |
| M38.4 | `docs/openapi.yaml` parsed with js-yaml. Routes are registered in the authenticated, CSRF-protected router. Browser and Go tests exercise rejected actions and job idempotency. |
| M38.5 | Docker Desktop 29.10.2 supplied the real fixtures. Chrome used the Go demo fixture and verified both themes and mobile/desktop navigation. `TestLocalComposePlugin` passed against Docker Desktop. It imported an external two-service project, restarted and stopped/started one service, rejected direct removal and removed the stopped member through the project. The other member kept its original runtime identity. |

Commands include `go test -count=1 -v -run '^TestLocalDockerFixture$' ./internal/docker`, `go test -count=1 -v -run '^TestLocalApplicationEngine$' ./internal/applications` on Linux, `go vet ./cmd/... ./internal/...`, and `npm.cmd --prefix web run typecheck`, `lint`, `build`, and `test` with `INFRALITE_BROWSER_CHANNEL=chrome` and `INFRALITE_TEST_ONLY_DEMO=1`. The Windows full Go attempt was affected by Application Control executable launch failures. No existing Docker workload or production host was changed.

The final Linux `go test ./cmd/... ./internal/...` and `go vet ./cmd/... ./internal/...` passed. The final frontend lint and build passed, including the build’s TypeScript check. The final Chrome rerun passed both tests (45.8 seconds), including standalone and application Caddy cleanup in the demo and preservation of an unrelated route during app deletion. The full browser suites for PostgreSQL and backups were outside this corrective fixture. The local Docker Desktop instructions use a separate project and loopback port. The Linux upgrade guide preserves the existing data and key.

The Caddy route cleanup acceptance used the demo Caddy fixture. Real Caddy reloads and the Linux VM upgrade remain unverified. The next planned Phase 7 milestone is M39.
