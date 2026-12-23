# Local development and verification

## Developer experience

M01 should establish the following command contract and record exact tool versions in the README. The Phase 1 implementation uses the following commands. Support PowerShell and Linux shells. Use a Vite proxy for same-origin development if running separate servers.

```sh
npm --prefix web ci
npm --prefix web run build
go build ./cmd/server
go run ./cmd/server
```

Default local demo mode should work without Docker. Build frontend assets before running Go checks that embed them. Maintain scripts for each check as its feature lands.

```sh
go vet ./...
go test ./...
npm --prefix web run lint
npm --prefix web run typecheck
npm --prefix web run test
npm --prefix web run build
docker --context <disposable-local-context> compose -f deploy/compose.yaml config --quiet
docker --context <disposable-local-context> compose -f deploy/compose.yaml build
```

Run gofmt on changed Go files and verify formatting. Use go test -race ./... on a compatible toolchain for concurrent code. Add integration and Playwright scripts with fixture setup and teardown. Document how to install the browser. Fast tests should not require network services.

## Phase 1 fixture commands

Install Chromium once with `npm --prefix web exec -- playwright install chromium`. Run `npm --prefix web run test` after building the frontend. The script starts the application through a Go test on an ephemeral loopback port, creates temporary SQLite state and runs the browser journey against the demo adapter. Playwright can use an installed Edge browser when `INFRALITE_BROWSER_CHANNEL=msedge` is exported. Test output omits credentials, traces, screenshots and video.

For the real Engine journey, use a disposable Linux daemon or VM and preload an Alpine image inside that daemon. Export `INFRALITE_TEST_DOCKER_SOCKET` as that daemon's local socket path and `INFRALITE_TEST_DOCKER_IMAGE` as the preloaded image reference, then run:

```sh
go test -v ./internal/docker -run '^TestLocalDocker'
```

The fixture uses run-specific identities, closes all log streams and tears down its labeled containers and volumes. It checks an external sentinel, an actual volume marker and a volume referenced after cleanup was previewed. The companion cases cover bridge connections and cleanup of a disposable dangling image. Set INFRALITE_TEST_PUBLIC_PULL to a public reference to exercise an anonymous pull. Set INFRALITE_TEST_SOCKET_RENAME=1 only inside a disposable daemon whose Unix socket can be moved and restored.

For a container smoke test, use the demo image on an explicitly local context with a unique Compose project and a free loopback port. Check the homepage, a deep link, `/api/v1/health` and `/api/v1/ready` for 200 and an unknown API route for a JSON 404. Remove only the smoke project and its state volume afterward. The Compose examples use port 9090 by default.

## Phase 3 fixture commands

Run `go test -v ./internal/proxy` for the filesystem, route and recovery cases. For the real Caddy journey, preload `caddy:2.10-alpine` in an isolated Linux daemon and run from a Linux process that shares the daemon filesystem and can reach its bridge networks. Compile with CGO disabled because the test program also serves as the static HTTP fixture image:

```sh
CGO_ENABLED=0 INFRALITE_TEST_DOCKER_SOCKET=/var/run/docker.sock go test -count=1 -v ./internal/proxy -run '^TestLocalCaddyEngine$'
```

The test binds a temporary Caddyfile and uses labeled local resources with a dedicated bridge. It exercises Host headers, prefix routing, reload, rollback and two application versions without registered domains. The Playwright demo adds a Caddy route and checks the application publication and failure states.

## Phase 4 fixture commands

The real PostgreSQL tests require a disposable Linux daemon. For provisioning, pull the official `postgres:18-alpine` image in that daemon so its registry digest is available. Start a separate PostgreSQL 18 fixture on a run-owned bridge with the credential from `internal/postgres/local_integration_test.go` and no published port. Run the Go test process from Linux with access to the bridge and set `INFRALITE_TEST_PG_HOST`, `INFRALITE_TEST_PG_CONTAINER` and `INFRALITE_TEST_DOCKER_SOCKET` to the fixture IP, immutable container ID and disposable socket.

```sh
go test -count=1 -v ./internal/postgres -run '^TestLocalPostgres'
go test -race ./cmd/... ./internal/...
```

Tear down the disposable daemon after the real tests. These cases create isolated databases, roles and provisioning resources. The ordinary suite also checks connection escaping and endpoint policy without Docker. The opt-in browser journey in `web/tests/postgres.spec.ts` uses a fresh local console with a master key, the PostgreSQL fixture IP in `INFRALITE_WEB_PG_HOST` and a loopback pgAdmin shortcut at `http://127.0.0.1:5050`.

## Test isolation

- Level 1 uses temporary SQLite, fake clocks, filesystem roots, fake Docker, registry and storage adapters. Assert exact calls, redaction, conflict handling and zero writes during discovery.
- Level 2 uses an isolated local Docker daemon or disposable VM for destructive integration scenarios. Use unique per-run labels, Compose project name, network, volumes and dynamic loopback ports. Verify both run label and immutable identity before deletion. Use an external sentinel within the fixture. No global prune or default shared host cleanup.
- Level 3 uses Playwright against the local application and fixture stack. Verify browser-visible outcomes and independent service state. Tag fake-only tests. Use local HTTP with Host headers or internal TLS so tests require no domain or ACME registration.
- Before storing traces, mask tokens, credentials and sensitive logs. Clean up test-owned resources even after failure. Retain only sanitized diagnostics.

## Reference journeys

| Scenario | Observable result |
|---|---|
| Initial setup | First admin succeeds once, logout revokes API and stream access, restart retains state |
| Docker | Discover an external sentinel, start a managed echo service, read logs, restart and preview cleanup. Sentinel and volume marker remain |
| Deployment | Simulate private pull, run the fixture, switch versions, inject bad readiness and verify a real HTTP response from the previous version |
| Existing Caddy | Record original files and response, add an alias, test Host routing, reject invalid edit, simulate reload failure and restore original bytes and behavior |
| PostgreSQL | Create an owner, app and reader. Under the owner create fixtures before and after grants. Test inserts, generated IDs, reader denial and password rotation |
| Backup | Seed related tables, sequence, index and file marker. Schedule a dump, upload to fake GCS, restore into a new database, compare sorted data, constraints and next insert. Reject a damaged copy |
| Recovery | Interrupt a job, restart, reconcile progress and prove no duplicate deployment or destructive replay |
| Coexistence | Change a file outside the manager, observe conflict, reconcile, then remove the manager and verify existing sites still respond |

## Completion rule

For each milestone demonstrate its happy path and applicable failure cases. Add service or adapter tests, route tests for permissions and invalid input, and a visible interaction test for UI work. Run affected regression checks. Record exact evidence and limitations. A fake pass does not establish that a real integration ran. Missing external credentials are expected. Missing required local integration coverage is tracked as Partial while independent work continues.

## Benchmark protocol

Record OS, architecture, Docker version and fixture count. After warmup collect one sample every five seconds for five minutes idle and five minutes with a dashboard open. Repeat with log streaming and one backup. Capture manager memory, CPU, peak job memory, compressed image size and any restarts. Distinguish Docker's local image size from the compressed registry layers. Record the data and follow-up work without claiming unmeasured performance.

## Phase 2 fixture commands

`go test ./internal/registry ./internal/applications ./internal/compose` runs registry transport, SQLite, loopback HTTP and deterministic Docker checks. The existing Playwright command covers registry settings, app deployment, secret references, recreation, rollback and Compose discovery.

For Engine checks, use a disposable Linux daemon whose bridge is reachable from the test process. Export `INFRALITE_TEST_DOCKER_SOCKET` and run `go test -v ./internal/applications -run '^TestLocalApplicationEngine$'`. The test imports a unique workload image from its own test executable, creates labeled storage and a network, and verifies HTTP readiness and marker persistence through recreation, failure recovery and rollback. Optionally export `INFRALITE_TEST_PROBE_IMAGE` to a preloaded InfraLite image to exercise the readiness helper.

With the Compose plugin present and `alpine:3.23` preloaded on the isolated daemon, run `go test -v ./internal/compose -run '^TestLocalComposePlugin$'` using the same socket variable. It applies a two-service fixture and rejects an action after an externally changed environment file.

## Phase 5 fixture commands

Run the deterministic recovery suite with:

    go test -count=1 -v ./internal/backups

The fixture supplies a private temporary directory, fake PostgreSQL tools,
SQLite, an injected schedule time, and a local HTTP GCS fake. This does not
establish that real pg_dump/pg_restore or a cloud bucket were exercised.
Run frontend lint and build and the existing integration regression:

    npm --prefix web run lint
    npm --prefix web run build
    go vet ./cmd/... ./internal/...

For M24, use a disposable PostgreSQL 18 server with matching `pg_dump`,
`pg_dumpall` and `pg_restore` clients. Set `INFRALITE_TEST_PG_HOST` and, if
needed, `INFRALITE_TEST_PG_PORT`. Set `INFRALITE_TEST_BACKUP_SMALL_ROOT` to a
dedicated writable filesystem with less than 16 MiB available to exercise
the insufficient-space case. The test creates its own populated database,
checks catalog metadata against the archive, verifies plain and encrypted
artifacts, and rejects corrupted copies and a backup attempted by a role
without table access.

    go test -count=1 -v ./internal/backups -run '^TestLocalPostgresManualBackup$'

On Windows with Docker Desktop, the cached `postgres:18-alpine` image can
provide both server and tools without a published port. In PowerShell, set
`GOOS=linux`, `GOARCH=amd64` (or match the image architecture) and
`CGO_ENABLED=0` in the environment, then run
`go test -c -o .local/m24-backups.test ./internal/backups`. Use the
`desktop-linux` context to start a uniquely named, run-labeled container
with `--pull never --network none`,
`--tmpfs /var/lib/postgresql:rw,size=256m`,
`--tmpfs /m24-small:rw,size=8m,mode=1777` and the disposable password from
`internal/backups/local_integration_test.go` in `POSTGRES_PASSWORD`.
Wait for `pg_isready -q -h 127.0.0.1 -U postgres`, copy the binary to
`/tmp/m24-backups.test` and make it executable. With the container ID in
`$id`, run:

```powershell
docker --context desktop-linux exec --user postgres --env INFRALITE_TEST_PG_HOST=127.0.0.1 --env INFRALITE_TEST_BACKUP_SMALL_ROOT=/m24-small $id /tmp/m24-backups.test '-test.v' '-test.count=1'
```

This runs the backup package, including the companion restore integration.
Check the exact container ID and run label before removing the fixture and
its volumes with `docker --context desktop-linux rm --force --volumes $id`.

For M25, use the same disposable fixture with the binary compiled as
`.local/m25-backups.test`. Run the whole backup package to include the fake
clock and GCS expiry checks, or filter to the two real scheduler fixtures:

```powershell
docker --context desktop-linux exec --user postgres --env INFRALITE_TEST_PG_HOST=127.0.0.1 $id /tmp/m25-backups.test '-test.v' '-test.count=1' '-test.run=^TestLocalPostgresScheduled'
```

The fixture makes a real dump, rejects an upload at a loopback GCS fake,
and verifies local expiry after a successful scheduled run. A child worker
is killed while its own `pg_dump` waits on a lock in the disposable database.
The reopened manager state records `needs_review` and skips replay.

For optional scheduled Docker cleanup, preload `alpine:3.23` on an isolated
Docker daemon. Set `INFRALITE_TEST_DOCKER_SOCKET` to its local socket path and
`INFRALITE_TEST_DOCKER_IMAGE=alpine:3.23` and run:

    go test -count=1 -v ./internal/docker -run '^TestLocalDockerNetworkAndImageCleanup$'

The fixture rejects deletion while its exact image is protected, then deletes
that labeled dangling image while leaving the base image present.

For M26, use the same network-disabled PostgreSQL container with the binary
compiled as `.local/m26-backups.test`, then copy it into the container and
make it executable as above:

```powershell
docker --context desktop-linux exec --user postgres --env INFRALITE_TEST_PG_HOST=127.0.0.1 $id /tmp/m26-backups.test '-test.v' '-test.count=1' '-test.run=^Test(M26|LocalPostgresGCS)'
```

The fixture starts a loopback fake GCS endpoint in the test process. It covers
denied uploads, checksum mismatch, resuming after a partial write, retaining the
local archive during a pending upload, manifest-last publication, recovery after
a catalog commit failure, restoration from the exact cloud generation, and a
stale-generation delete. A separate loopback token endpoint checks ADC refresh
and token caching with a temporary fixture credential file.

For the isolated mocked-API UI fixture, start Vite on port 5179 and set
`INFRALITE_BACKUP_UI_FIXTURE=1`, `INFRALITE_TEST_BASE_URL=http://127.0.0.1:5179`
and a supported `INFRALITE_BROWSER_CHANNEL`. Run from `web`:

    node node_modules/@playwright/test/cli.js test tests/backups.spec.ts

For the real database fixture with a disposable PostgreSQL 18 host, export
`INFRALITE_TEST_PG_HOST` (and optional `INFRALITE_TEST_PG_PORT`), install the
matching client tools, and run:

    go test -count=1 -v ./internal/backups -run '^TestLocalPostgresBackupRestore$'

The test uses the same disposable fixture password as Phase 4 and creates
run-specific source and target databases. It compares rows, an index, a
foreign key and a sequence. Grant reapplication and the isolated
application-set restore with a file marker remain separate acceptance cases.

## Phase 6 local verification

Fast backend regression and source checks:

    go test -count=1 ./cmd/... ./internal/...
    go vet ./cmd/... ./internal/...
    go build ./cmd/server
    npm --prefix web run build
    npm --prefix web run lint

Security tests exercise the RFC TOTP vector, password-protected enrollment,
CSRF, replay prevention, one-use recovery, session revocation, audit retention
and log redaction. Notification tests verify bounded retry and that failure
does not change the durable outcome. Interrupted-operation tests use reopened
SQLite intent; this is not proof of an actual process kill during a real
provider operation.

For the isolated demo UI suite, install Chromium or set
`INFRALITE_BROWSER_CHANNEL=msedge`, then run:

    npm --prefix web run test:repeat

The repeat runner starts a new temporary state directory for each journey.
Opt-in PostgreSQL and mocked backup UI tests are separate, not implicit demo
tests. Browser assertions cover keyboard skip navigation, mobile overflow,
system theme, security/Jobs views and the existing deployment journey.
Browser launch failures do not establish visible interaction or teardown.

Resource measurements (default five minutes per scenario, sample every five
seconds): export `INFRALITE_TEST_BENCH=1` and run:

    go test -count=1 -v ./cmd/server -run '^TestLocalResourceMeasurements$'

Set `INFRALITE_TEST_BENCH_SECONDS=5` for a short smoke sample, not a full capacity
measurement. The demo sampler reports OS, Go, architecture, fixture count,
RSS and one-core CPU of the manager plus test harness. It runs idle, HTTP
overview polling and a demo log stream. A real backup and compressed image
size require the local recovery/client and Docker fixtures, and remain a
separate measurement. The observed short Windows sample is recorded in the
tracker; it is not a Linux/container benchmark.

M33: parse and lint workflow YAML; run the installer dry-run twice on a Linux
shell, validate release and local Compose expansion, build the core image and
smoke it on an isolated context. No publication is required. The M34
[compatibility rehearsal](REHEARSAL.md) supplies the fixture layout, observed
markers to compare and safe teardown boundaries.

To exercise actual process interruption in a disposable native fixture
instead of just reopening a prepared database:

    INFRALITE_TEST_CRASH=1 go test -count=1 -v ./internal/platform -run '^TestJobProcessCrashRecovery$'

This kills its own child test worker after one marker write and verifies
persisted job state/no duplicate side effect. It does not kill or mutate a
real Docker, Caddy or PostgreSQL provider operation.

## Phase 7 verification

Use the [milestone acceptance cases](phases/07.md) and [existing-host rehearsal](REHEARSAL.md). Start from a populated disposable Docker context. Never use production resources or real credentials.

1. Exercise deterministic samples and failures first. Build the web assets before Go checks. Run affected tests, Go vet, frontend lint, typecheck, build and browser tests. Record exact commands and distinguish fake, native and containerized results.
2. Run the manager in Docker with and without the configured host source. Compare samples with independent Linux readings over matching intervals and document tolerances. On Docker Desktop identify the Linux VM separately from Windows. Record idle and polling overhead.
3. Test discovered and controlled resources separately. Exercise stale IDs, CSRF, self-protection, failed jobs and rollback. Verify existing routes and persistent markers before and after each mutation. Use separate fixtures for Caddyfile and API authority.
4. Run the UI journeys at 360, 768 and 1440 px in both themes. Check keyboard focus, actionable errors and retry. Include a running unhealthy service and a disconnected integration.
5. Record evidence and gaps per ID. If Docker is unavailable, continue independent tests and leave real Docker acceptance unverified. Clean up by fixture identity only.

### Windows Phase 7 regression

Use the repo Go toolchain if Go is absent on PATH. Set TEMP and TMP to an existing writable project-local temporary directory for canonical fixture paths. Set INFRALITE_BROWSER_CHANNEL=chrome and INFRALITE_BACKUP_UI_FIXTURE=1, then run npm.cmd --prefix web run build and npm.cmd --prefix web test. The PostgreSQL journey requires its own dedicated database fixture and separate bootstrap state. The Linux rehearsal is documented in REHEARSAL.md.


### Phase 7 corrective acceptance

On Windows use the repository Go toolchain if needed and set `TEMP` and `TMP` to `.local/gotmp` using an absolute path. Build the frontend before running Playwright with `INFRALITE_BROWSER_CHANNEL=chrome`. Set `INFRALITE_TEST_ONLY_DEMO=1` for the Phase 7 console suite. It covers inventory and confirmation dialogs, app runtime and removal, and light/dark overflow at 360, 768 and 1440 pixels.

With an authorized disposable Docker Desktop context, set `INFRALITE_TEST_DOCKER_SOCKET=npipe:////./pipe/dockerDesktopLinuxEngine` and `INFRALITE_TEST_DOCKER_IMAGE=caddy:2.10-alpine` for `go test -count=1 -v -run '^TestLocalDockerFixture$' ./internal/docker` and `go test -count=1 -v -run '^TestLocalComposePlugin$' ./internal/compose`. Preload the fixture image. These tests use uniquely identified resources and verify cleanup by live test labels. The application Engine fixture runs on Linux with bridge reachability and tests HTTP readiness, runtime actions, retained configuration, redeployment and deletion.

The Docker health fixture uses `INFRALITE_TEST_HTTP_IMAGE=caddy:2.10-alpine` and `go test -count=1 -v -run '^TestLocalHTTPHealthCheck$' ./internal/docker`. The test checks that Docker reports healthy after running the configured inside-container HTTP probe.
