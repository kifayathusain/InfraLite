# InfraLite

A single-VM hosting manager for Docker, Docker Hub, GHCR, existing Caddy installations and PostgreSQL provisioning. pgAdmin remains the interface for SQL, tables, records and schema administration.

## Start locally

Install Go **1.25.7** and Node.js **24.22.0**. The lockfile was checked with npm **11.19.1**. The same commands work in PowerShell and Linux shells. On Windows, use `npm.cmd` if PowerShell blocks the npm script shim.

```sh
npm --prefix web ci
npm --prefix web run build
go build ./cmd/server
go run ./cmd/server
```

Open [http://127.0.0.1:8080](http://127.0.0.1:8080). On first startup, read `data/demo/bootstrap-token` to set up the administrator. The file expires after 15 minutes and is removed on successful setup. Restart the uninitialized console to issue a new token. SQLite retains the administrator, settings, audit and jobs in `data/demo`. Demo Docker resources are deterministic and reset when the process restarts.

Demo mode serves the console with deterministic Docker and registry fixtures. To use a local Linux Engine, export `INFRALITE_MODE=local` and set `INFRALITE_DOCKER_SOCKET` if the local Unix socket is somewhere other than `/var/run/docker.sock`. On Windows with a local Docker Desktop Engine, set the local named-pipe path explicitly, for example `npipe:////./pipe/dockerDesktopLinuxEngine`. InfraLite uses `data/local` by default for local mode and does not read the Docker CLI context. See [.env.example](.env.example) for the environment variable names. Export them using your shell or pass them through Compose.

For Vite development, run Go with `INFRALITE_ORIGIN=http://127.0.0.1:5173` and start `npm --prefix web run dev`. Open the exact configured origin. Vite proxies API calls to the Go loopback listener.

## Run in a container

Use a known disposable local context. The example keeps the demo listener on host loopback.

```sh
docker --context <disposable-local-context> compose -p infralite-demo -f deploy/compose.yaml up --build -d
docker --context <disposable-local-context> compose -p infralite-demo -f deploy/compose.yaml logs --tail 30 infralite
```

Copy the `bootstrapToken` from the latest `administrator setup available` startup entry, also visible in the container's **Logs** tab in Docker Desktop. Use it within 15 minutes. If it expires before setup, restart the container and use the new entry. Keep startup logs private while the token is valid.

The demo Compose file enables this entry's token field with `INFRALITE_LOG_BOOTSTRAP_TOKEN=1`. Native startup and release Compose use file-based retrieval by default. Local Engine mode always uses file-based retrieval.

To read the token directly from the running container:

```sh
docker --context <disposable-local-context> compose -p infralite-demo -f deploy/compose.yaml exec infralite cat /data/bootstrap-token
```

Open [http://localhost:9090](http://localhost:9090). On a disposable Linux daemon, combine `deploy/compose.yaml` with `deploy/compose.local.yaml` and set `INFRALITE_DOCKER_GID` to the Unix socket group ID. Socket access gives the container effective administration of that daemon.

### Docker Desktop using real Docker

Use a dedicated Compose project and a separate loopback port when a demo instance is already listening on 9090. Docker Desktop must use Linux containers. From the repository in PowerShell:

```powershell
$env:INFRALITE_HTTP_PORT = '9091'
$env:INFRALITE_ORIGIN = 'http://localhost:9091'
$env:INFRALITE_BUILD_TARGET = 'compose'
$env:INFRALITE_DOCKER_GID = (docker --context desktop-linux run --rm --mount 'type=bind,src=/var/run/docker.sock,dst=/var/run/docker.sock,readonly' caddy:2.10-alpine stat -c '%g' /var/run/docker.sock).Trim()
docker --context desktop-linux compose -p infralite-local -f deploy/compose.yaml -f deploy/compose.local.yaml config --quiet
docker --context desktop-linux compose -p infralite-local -f deploy/compose.yaml -f deploy/compose.local.yaml up --build -d
docker --context desktop-linux compose -p infralite-local -f deploy/compose.yaml -f deploy/compose.local.yaml exec infralite cat /data/bootstrap-token
```

Open [http://localhost:9091](http://localhost:9091). The local overlay uses the project-scoped `local-state` volume. Use the same project and files for subsequent rebuilds. [Linux installation and upgrades](docs/INSTALL-GOOGLE-VM.md#upgrade-the-existing-installation-to-the-phase-7-working-tree)

## Docker controls

Discovered workloads are read-only until an administrator enables lifecycle control on an individual container. Select **Manage ownership** to adopt an eligible existing standalone container. Lifecycle control permits state changes. Full management adds supported restart and resource settings, network changes and confirmed removal. Adoption records the full Docker ID and a configuration baseline in SQLite. Resource updates target Linux containers. Updating a memory limit preserves an existing swap allowance or applies Docker's default allowance when no explicit swap limit exists. Removal offers stop and remove for running containers and preserves attached volumes, bind files and images. Application containers use their saved active deployment; imported Compose services use the validated project and exact container ID. [Docker resource constraints](https://docs.docker.com/engine/containers/resource_constraints/#--memory-swap-details)

Public pulls support Docker Hub and GHCR. Cleanup targets one exact resource at a time. An unused dangling image is eligible when it has the opt-in label `io.infralite.cleanup-eligible=true` and no saved image protection. Named-volume deletion requires a volume created by this InfraLite instance and a separate confirmation by name. Build cache and log rotation are advisory. See the [verification guide](docs/TESTING.md) and [tracker](docs/TRACKER.md) for the tested scope.

## Deploy applications and manage Compose

In **Applications**, choose a local image ID or a registry reference, select a user-defined bridge, and review the resolved image and ports. The default endpoint is available on the selected Docker network. To publish a local endpoint, specify a loopback port. Save the draft and deploy it, then use its deployment history to check upgrades, redeployments and rollback. Advanced configuration supports an optional Docker HTTP health check using the image’s wget, separately from deployment readiness.

For saved registry credentials and application secrets, create a private key file once and supply its absolute path in `INFRALITE_MASTER_KEY_FILE`. Keep this file with your recovery material outside the source tree. Docker Hub and GHCR are available by default. Set `INFRALITE_REGISTRY_HOSTS` to a comma-separated list of additional trusted HTTPS registry hosts.

```sh
go run ./cmd/init-key /private/path/infralite.key
```

On a native Linux manager sharing the daemon filesystem, `INFRALITE_BIND_ROOTS` accepts a platform-separated list of approved directories for read-only workload binds. Named volumes can be selected in the application configuration. The containerized manager uses its own local image for disposable HTTP readiness probes on the workload network. For a native manager that cannot reach Docker bridge addresses, set `INFRALITE_PROBE_IMAGE` to a trusted local InfraLite image.

Set `INFRALITE_COMPOSE_ROOT` to an existing absolute project directory and point the manager at the same local Docker daemon used by the Compose plugin. Import a file relative to that root or create a managed file in the console. Imported files stay under outside ownership and can be changed at their source, reviewed, and explicitly accepted. Files created by InfraLite can be replaced from the console. To remove a stopped service instance, open the imported project and preview removal from its container list. Applying the project can recreate the service. The supported subset includes preloaded images, argv commands, literal environment files, named volumes, local bridge networks and explicit loopback port mappings.

The default image is the core build. To include the Docker CLI and Compose plugin, select the `compose` build target.

```sh
docker --context <disposable-local-context> build --target compose -t infralite:compose .
```

## Connect existing local Caddy

Point InfraLite at a disposable local Engine and open **Caddy** to inspect the running installation. For edits, set `INFRALITE_CADDY_CONTAINER` to the target name and `INFRALITE_CADDY_DIR` to the absolute directory containing the Caddyfile, as seen by InfraLite. Caddy must use that same directory through a directory bind with the Caddyfile at its root. When manager and daemon paths differ, set `INFRALITE_CADDY_HOST_DIR` to the bind source as reported by the daemon. Unsupported layouts, single-file binds and API-managed configurations are read-only.

To enable apply and restore, also set `INFRALITE_CADDY_PROBE_ORIGIN` to a Caddy listener reachable from InfraLite on localhost or a private IP, such as `http://127.0.0.1:8081`. For a fixture with both HTTP and HTTPS routes, set `INFRALITE_CADDY_HTTPS_PROBE_ORIGIN` to the HTTPS listener and keep the primary origin on HTTP. The probe uses the route's transport and sends its domain as the HTTP Host. Set `INFRALITE_CADDY_CA_FILE` for an HTTPS listener using a private CA. Local domains can use HTTP only or Internal CA while DNS is unverified. Keep the Caddy admin listener on container loopback. InfraLite checks the candidate with the installed Caddy binary, preserves the original files and updates the active configuration with a reload. [Caddy command line](https://caddyserver.com/docs/command-line)

Routes can select a container on a shared user-defined bridge or a specific operator-approved destination from the comma-separated `INFRALITE_CADDY_UPSTREAMS` host:port list. The manager origin is protected automatically. Add other protected domains with `INFRALITE_CADDY_PROTECTED_HOSTS`. To publish from **Applications**, add a domain in the website settings and select a bridge shared with Caddy. InfraLite verifies candidate readiness and the local route before retiring the previous workload. Published apps need a side-by-side upgrade path, so fixed host ports and writable shared storage can prevent a cutover. Public DNS is reported separately as unverified.

## Provision PostgreSQL locally

In local mode, set `INFRALITE_MASTER_KEY_FILE` and open **PostgreSQL**. Register an explicit endpoint using a dedicated operator. Remote hosts use TLS with hostname verification. Plaintext registration is available for private or loopback IP addresses on a trusted local network. The inspection page reports capabilities, maintenance database storage, client connections and bounded log severity for a linked container.

To provision an instance on a disposable daemon, pull the official PostgreSQL 18 image and copy its repository digest. Enter the digest as `docker.io/library/postgres@sha256:…` in the provisioning form. Run InfraLite in the Compose local manager container or as a Linux host process with access to the daemon's private bridge. The workload uses a fresh volume mounted at `/var/lib/postgresql` and a generated password. Docker publishes no database port. A failed initialization retains its volume. [Official PostgreSQL image](https://hub.docker.com/_/postgres)

```sh
docker --context <disposable-local-context> pull postgres:18-alpine
docker --context <disposable-local-context> image inspect postgres:18-alpine --format '{{json .RepoDigests}}'
```

Database and role deletion apply to resources created by InfraLite with matching live identities. Database drops require a fresh preview, the typed name and no active clients. Role drops require the absence of tracked catalog dependencies and memberships. A restricted operator can be granted `EXECUTE` on `pg_catalog.pg_control_system()` to establish cluster identity in addition to the specific provisioning privileges it needs.

For database access, select a managed role, database and schema. InfraLite applies default grants for existing object owners, the database owner and any additional creators supplied in the form. Apply the preset again with an additional creator when a new role will create objects. The backup preset follows existing row-level security. The access view shows privileges a role already receives via PUBLIC or group membership. [PostgreSQL default privileges](https://www.postgresql.org/docs/18/sql-alterdefaultprivileges.html)

The connection panel provides URI, SQLAlchemy, JDBC, Npgsql, Node and shell environment formats for a registered host, the managed Docker network or an existing SSH tunnel. A tunnel must be established separately. TLS hostname verification still applies to the client endpoint. The reveal action requires the current administrator password and is audited. Set `INFRALITE_PGADMIN_URL` to a trusted HTTPS or loopback HTTP pgAdmin base URL to add its shortcut.

## Working documents

- [Google VM installation guide](docs/INSTALL-GOOGLE-VM.md) covers release deployment, secure access, persistence, integrations and upgrades.
- [Agent instructions](AGENTS.md) define scope and coding standards.
- [Architecture](docs/ARCHITECTURE.md) defines runtime, storage, ownership and failure recovery.
- [API and data contracts](docs/CONTRACTS.md) define shared behavior across features.
- [Local verification](docs/TESTING.md) defines the developer workflow, isolated fixtures and completion criteria.
- [Progress tracker](docs/TRACKER.md) maps every milestone to its specification.
- [Codex prompts](docs/CODEX-PROMPTS.md#start-phase-7) include a focused M35 start and a full Phase 7 run.

## Implementation order

1. [Foundation and Docker](docs/phases/01.md) · M01–M07 · Build a runnable local console and safely manage a disposable Docker workload.
2. [Deployment and Compose](docs/phases/02.md) · M08–M13 · Deploy a local or registry image, update it and recover from a failed update.
3. [Existing Caddy](docs/phases/03.md) · M14–M18 · Graphically add and edit routes on an existing Caddy installation with reversible changes.
4. [PostgreSQL provisioning](docs/phases/04.md) · M19–M23 · Create databases and least-privilege credentials while leaving data administration in pgAdmin.
5. [Backup and recovery](docs/phases/05.md) · M24–M28 · Back up a populated database and prove restoration into a fresh database.
6. [Hardening and packaging](docs/phases/06.md) · M29–M34 · Verify the integrated manager locally and prepare optional distribution.

7. [Hosting management and usability](docs/phases/07.md) — M35–M45 — Improve containerized monitoring, existing workloads, Caddy, Compose and the dashboard.

## Scope decisions

Use a single administrator and local Docker Engine first. Keep the existing Caddy container, existing Compose projects and any external CI deployments functional. Default access is loopback, suitable for an SSH tunnel. Local backup and GCS adapters are included. Licensing, public hosting, live migration and publishing are separate operator decisions.

Leave multi-host orchestration, Kubernetes, Git builds, DNS management, billing, shell access, pgAdmin features, a full monitoring stack and additional backup providers outside this iteration. No external infrastructure is needed to begin.

## Backup and recovery (Phase 5 development)

Open **Backups** after registering a PostgreSQL instance. Local mode uses
`pg_dump` and `pg_restore` from PATH (matching tool major versions, at least
the source server major). The optional `recovery` Docker build target installs
PostgreSQL 18 client tools; it is separate from the core and Compose targets.
The backup directory defaults to the mode-specific state directory's
`backups` subdirectory. Set `INFRALITE_BACKUP_DIR` to an approved private
persistent directory if desired. Archives contain database contents: keep the
directory and downloads private. Select encryption to protect a custom archive using AES-GCM with the existing master key (32 MiB maximum plaintext archive). A separate encrypted globals export uses pg_dumpall without role passwords and is never restored automatically. Private temporary plaintext exists during dump and restore; protect the backup directory and review/remove abandoned partial files after a crash. Retain the master key and original backup ID separately. Offline authenticated recovery (never overwrites an existing output):
    
    go run ./cmd/recover-artifact --key /private/master.key --id <backup-id> --input <archive.dump.enc> --output <new-file>

Review globals SQL before any manual application. Larger archives can be stored unencrypted on protected storage.

    docker --context <disposable-local-context> build --target recovery -t infralite:recovery .

Daily schedules accept IANA zones and separate local and cloud retention
periods. InfraLite skips spring-forward gaps, runs once during a repeated
fall-back time, and submits at most one missed occurrence on catch-up.
**Jobs** records cancellations and flags interrupted running jobs for review.

Retention follows a verified scheduled backup. Schedules with a cloud
destination also require a successful new upload before expiry runs. A
backup whose local copy has expired stays in history while its cloud
generation is retained. Select **Retrieve recorded cloud copy** to restore
it. Cloud expiry can run earlier than local expiry when configured that way.
Queued or running restore jobs and application backup sets protect the
archives they reference.

For optional local Docker cleanup, set `INFRALITE_CLEANUP_IMAGE_ID` to
one exact `sha256:` image ID. InfraLite checks at 03:00 UTC and removes the
image only while it is dangling, labeled `io.infralite.cleanup-eligible=true`,
unreferenced by containers and unprotected in InfraLite. It records the
outcome in **Jobs**, retries ineligible targets on the next daily occurrence,
and stops after removal or confirmed absence.

For optional GCS, set `INFRALITE_GCS_ADC=1` to use Application Default
Credentials with automatic token refresh. Alternatively,
`INFRALITE_GCS_TOKEN_FILE` takes priority and supplies a short-lived token
from a private file the manager rereads per request. Credentials are
configured on the manager. In a container, mount any credential file
read-only and use its in-container path. Grant access to the backup bucket
and scope object operations to the intended prefix where possible.
[Application Default Credentials](https://docs.cloud.google.com/docs/authentication/application-default-credentials)

In **Backups**, add the bucket and prefix and use **Test connection** to
check listing access to that prefix. Uploads resume from Cloud Storage's
committed range, verify CRC32C and object generation, and publish the
manifest last. If publication is interrupted, the local copy stays
available. Select the pending archive and choose **Retry upload** to
reconcile or complete publication at the original destination. To remove a
cloud copy, confirm the backup ID in history. InfraLite checks the displayed
generation and keeps a verified local copy.
[Resumable uploads](https://docs.cloud.google.com/storage/docs/performing-resumable-uploads) ·
[Conditional requests](https://docs.cloud.google.com/storage/docs/request-preconditions)

Restore accepts manager-created local archives, generation-pinned copies recorded in its GCS catalog, and explicitly trusted custom-format imports up to 128 MiB with an independently obtained SHA-256 checksum. Imports require a registered source instance and a compatible pg_restore listing; never import from an untrusted source, because database archives can contain executable SQL. Restore creates a fresh database on the selected registered cluster. It checks archive integrity,
source/target versions and cluster identity. No existing database is replaced;
original owners and grants are intentionally not applied. A failed restore
retains the newly created database for inspection. Verify rows, constraints and
application grants independently before making a restored database live.

Set `INFRALITE_BACKUP_FILE_ROOT` to a dedicated absolute directory with
approved regular application/configuration files (never PGDATA, the master
key, the backup root, or unrelated host data). Each application set copies
selected relative files, the checked logical database archive and optionally
a consistent SQLite snapshot. Snapshot secrets remain encrypted with the
existing master key: store that key separately. Sets are crash-consistent for
files, not an atomic snapshot across the database and application. Staging
verifies the manifest and checksums into `staged-<job-id>` under the backup
root; it does not overwrite live files. The set restore action stages all artifacts, verifies the staged logical archive and restores it into a confirmed fresh database; application files remain in staging for manual review. Automated volume discovery, quiescence and
full-set recovery into live targets are not implemented.

## Account security and job diagnostics

Open **Security** to enroll an optional TOTP authenticator. Enrollment requires
the existing administrator password and the configured 32-byte master key.
Add the displayed Base32 secret in a six-digit, 30-second time-based
authenticator. Confirm within five minutes from the same session. Store the
eight displayed one-time recovery codes separately; they are hashed and are
not shown again. Enter a current code (or one unused recovery code) after
password sign-in. Enabling/disabling TOTP revokes other sessions; Security can
also revoke other sessions after password reauthentication. Do not lose the
master key and recovery codes. Audit search supports action substring and
exact outcome with a retention limit of approximately 10,000 records or 90 days.

The **Jobs** page lists durable job outcomes. Only queued jobs can be cancelled.
A restart never replays an interrupted operation; inspect the current resource
and recovery guidance before retrying. Optional `INFRALITE_NOTIFICATION_WEBHOOK`
is an operator-configured HTTPS URL without userinfo or query. It receives
only job ID and terminal state, with short timeouts and bounded transient
retries. Delivery is best-effort and does not change job outcomes.

## Local verification and distribution

`npm --prefix web run test:repeat` starts two independent demo consoles with
temporary state and repeats the browser journey. The opt-in benchmark in
`cmd/server/benchmark_test.go` measures the manager plus its test harness on
a disposable demo console. Real image size and backup workload require real
local fixtures (see [TESTING.md](docs/TESTING.md)).

The default CI workflow performs formatting, type checks, unit tests and
builds. Optional manual workflows run isolated integration/browser fixtures,
dependency scanning, or a multi-architecture GHCR image build. Publishing
requires explicitly setting the release workflow's publish input; normal CI
does not push an image. The image owner is derived from the repository.
Variants are core, compose, recovery and full (both optional toolsets).

To plan an existing-release install or upgrade from a Linux checkout, run:

    bash deploy/install.sh --image ghcr.io/owner/repo:v0.1.0 --project infralite --dry-run

The installer is dry-run by default and performs no deployment in that mode.
For an actual operator-controlled local deployment, use the verified image
digest or explicit version tag, the same existing project name and an
explicit Docker context, plus `--apply`. Add `--local` and
`INFRALITE_DOCKER_GID` only when you intend to grant the manager Docker access.
For upgrades, take a verified independent backup of state, application data
and master key before application. Keep the old image reference. Upgrade and
rollback use the same installer and persistent volumes; reverting the image
does not revert schema or data migrations. Restore compatible saved state
into an isolated staging volume if rollback needs an older schema. Never
copy only a live SQLite WAL database or delete a volume to undo an upgrade.
The manual existing-release workflow prints a deployment plan only (no SSH).

For the optional compatibility rehearsal, see [REHEARSAL.md](docs/REHEARSAL.md).
No live VM, DNS or cloud account is required.


## Host readings inside Docker

On the Linux host build with `go build -o infralite-collector ./cmd/collector`. Run as an unprivileged service with RuntimeDirectory=infralite-host, RuntimeDirectoryMode=0755 and umask 022. Pass additional filesystem mount paths as arguments. Start before Compose and append `-f deploy/compose.metrics.yaml` to the local stack. Only the collector should write this directory. The five-second snapshot describes the collector's OS (Linux Engine VM when installed there), never the Windows desktop. No network listener or Docker permissions required. Remove the overlay to disable.

Choose **Create container** from Overview or Containers. Both open the Applications draft. Review the digest and ports, save, configure storage and secrets on the draft, then preview and deploy. Caddy publication is optional. Use the active deployment link to inspect the container.

Open Settings → Integrations to inspect sources and retry checks. Inventory counts indicate saved configuration only. Test actual access in the linked module. Operator environment and mounts require manager recreation.

See [upgrading an existing installation](docs/INSTALL-GOOGLE-VM.md#upgrade-the-existing-installation-to-the-phase-7-working-tree) for the collector service and retaining the current data and key. For multiple Caddy installations choose a discovered inspection target, test and save it. An operator-defined INFRALITE_CADDY_CONTAINER always takes precedence. Selection alone cannot authorize changes.
