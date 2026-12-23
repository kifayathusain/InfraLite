# Solution architecture

## Runtime

Serve the embedded React, Vite and TypeScript build and same-origin JSON API from one Go process using chi. Use SQLite (modernc.org/sqlite, database/sql and numbered embedded Goose migrations) on local persistent storage. Use slog for JSON logs. Prefer TanStack Query for server state, lightweight CSS or Tailwind and accessible controls. No runtime Node, Redis, message broker or separate worker service.

Browser requests go through HTTP handlers to feature services. Services coordinate SQLite and narrowly scoped adapters for Docker Engine SDK, Caddy, pgx, storage and clocks. Read current state from the owning system. Persist intent, revision history and job evidence. Avoid generic repositories and distributed architecture.

| Location | Responsibility |
|---|---|
| cmd/server | Config, migrations, dependency wiring, HTTP startup and graceful shutdown |
| internal/platform | Shared HTTP, auth, persistence, secret store, job execution and audit as needed |
| internal/{docker,applications,compose} | Paths under internal for discovery, lifecycle and deployment |
| internal/{caddy,postgres,backups} | Paths under internal for domain-specific workflows |
| web/src | Feature pages, typed client and shared components |
| deploy, tests | Compose examples, fixture definitions, integration tests and Playwright |
| docs | Keep the implementation record here |

Use a multi-stage Docker build. Put compiled web assets inside a Go package before go:embed. Provide a clean-checkout build command. SPA fallback excludes API routes. Run as a non-root user with only necessary access. Socket group access still grants effective host administration. Keep Docker credentials and the raw socket away from the browser.

## Configuration contract

Introduce variables with their consuming milestone. Supply a safe .env.example with placeholders and ignore local state, dumps, secrets and generated assets.

| Setting | Behavior |
|---|---|
| INFRALITE_ADDR | Native default 127.0.0.1:8080. Container listens on :8080 with host mapping 127.0.0.1:9090:8080 |
| INFRALITE_ORIGIN | Exact trusted browser origin. Compose example http://localhost:9090 |
| INFRALITE_CONTAINER_LOOPBACK | Explicit opt-in for an HTTP wildcard listener inside a container with a loopback-only host port mapping. The Compose examples set this to 1 |
| INFRALITE_DATA_DIR | Writable SQLite and private state directory, container /data |
| INFRALITE_MODE | Explicit demo or local. Demo uses isolated fixtures and no host socket. Separate data directories |
| INFRALITE_DOCKER_SOCKET | Local Unix socket or an explicit local Windows named pipe. Missing access disables Docker actions with diagnostics |
| INFRALITE_MASTER_KEY_FILE | Read-only external key file, 32 random bytes. Required only for secret-backed operations |
| INFRALITE_REGISTRY_HOSTS | Comma-separated HTTPS registry hosts trusted in addition to Docker Hub and GHCR |
| INFRALITE_PROBE_IMAGE | Optional trusted local InfraLite image used to probe workload bridge addresses from the daemon |
| INFRALITE_COMPOSE_ROOT | Absolute root for Compose imports and manager-created Compose files |
| INFRALITE_CADDY_DIR | Optional shared configuration directory, for example /managed/caddy |
| INFRALITE_CADDY_CONTAINER | Configured Caddy identity. Verify actual mounts and in-container paths |
| INFRALITE_CADDY_HOST_DIR | Optional daemon-side bind source when its path differs from the manager's configuration directory |
| INFRALITE_CADDY_PROBE_ORIGIN, INFRALITE_CADDY_HTTPS_PROBE_ORIGIN | Private listener origins for Host-aware HTTP and HTTPS checks |
| INFRALITE_CADDY_CA_FILE | Optional CA bundle for trusted local HTTPS probes |
| INFRALITE_CADDY_UPSTREAMS, INFRALITE_CADDY_PROTECTED_HOSTS | Explicit upstream host:port allowlist and additional protected hostnames |
| INFRALITE_PGADMIN_URL | Optional HTTPS or loopback HTTP shortcut that contains no credentials or query parameters |
| INFRALITE_BACKUP_DIR | Writable backup root, example /backups |
| INFRALITE_BIND_ROOTS | Explicit list of allowed host data roots. Empty disables new host mounts |
| INFRALITE_TIMEZONE | Default UTC. Support Asia/Kolkata for schedules |

A disabled integration must not stop startup. Configure credentials only for selected providers. Keep secrets outside the image, repository and plaintext settings. Use a maintained authenticated encryption implementation with unique nonces, record-bound associated data and key version. Never generate a replacement for a missing key over existing encrypted data. Back up the key separately. Recovering encrypted settings requires both state and key.

## Adoption and coexistence

| State | Permitted operations |
|---|---|
| Discovered | Inventory, redacted details and bounded logs. No automatic mutation |
| Operator-controlled | Explicitly enabled lifecycle actions on chosen resources. External configuration remains authoritative |
| Managed | Manager-created or explicitly imported configuration with a saved baseline. Enable edits and rollback within captured scope |
| Drifted | Compare observed identity and configuration against baseline. Refresh or reconcile before changes |

Determine ownership per resource. A managed proxy route can target an externally deployed app. Never adopt a whole project merely because a label matches. Recheck immutable IDs and versions on execution. Exclude self-removal, management path lockout and automatic edits to existing pipelines. Display unsupported fields before import and preserve them or decline editing.

## Integration decisions

- Docker uses negotiated Engine API versions. No default host port for proxied apps. Connect only required containers to a shared user-defined proxy network. Use container aliases and internal ports. Keep databases off public networks. Resolve host paths in the daemon's filesystem, not the manager's container. Deny privileged mode, host namespaces, socket mounts and unapproved paths for new applications.
- Compose discovery uses labels. Full stack changes require the real project files, environment and a compatible Compose v2 executable. Support an optional image variant with the plugin. Validate structured configuration, restrict host capabilities and resolve project paths consistently. Missing plugin leaves discovery functional.
- Caddy uses its existing Caddyfile as authority. Mount the configuration directory in both containers. A single-file bind mount can retain a stale inode after rename. Detect that case and present migration instructions. Use the installed Caddy binary via constrained Docker exec for validation and reload. Never publish its admin API.
- PostgreSQL uses pgx for provisioning. Prefer a private network and a dedicated role with only needed privileges. Support TLS verification for remote endpoints. Local Docker TLS settings are explicit. For PostgreSQL 18 official images mount the parent /var/lib/postgresql and verify actual PGDATA. Never repoint an existing cluster automatically.
- Backups stream through compatible PostgreSQL tools or a short-lived pinned client container. Use non-TTY streams, check exit status and keep stderr separate. Limit heavy jobs to one by default. Use application default credentials for GCS when configured.

## Capacity goals

Measure idle memory of 30–60 MiB, typical use under 100 MiB, idle CPU below 1% of one core and compressed core image under 80 MiB as targets. Evaluate a 128 MiB limit after measurement. Report optional tools and job peaks separately. Prefer bounded log buffers, polling only while visible, pagination and backpressure. Record misses as engineering work without blocking local development.


## Phase 2 deployment behavior

The registry client checks repository-scoped manifests and rejects HTTP redirects. Docker pulls use the selected platform and resolved digest. Registry credentials and application secrets are separate encrypted records. Deployment snapshots reference secrets by ID.

A deployment candidate starts with automatic restart disabled. For stateless services the candidate receives a temporary network alias until readiness passes. InfraLite disables automatic restart on the old workload, stops it, switches the new alias and checks readiness again. Stop/start plans use explicit downtime confirmation when either revision publishes a fixed port or has writable storage. The previous container, digest and configuration are retained. Rollback uses a fresh deployment of the retained configuration. Schema changes and volume data require their own recovery.

Compose files are parsed into a strict supported subset and converted to structured input for the fixed Docker CLI. Compose v2 is optional. Actions check the source fingerprint, environment-file contents and current container identities. InfraLite can replace source files it created. Imported source files are edited at their source and explicitly reviewed before the manager updates its baseline.

## Phase 5 implementation boundary

Recovery uses native PostgreSQL client tools in local mode and a separate
optional recovery image target. Backup artifacts are private files with
SQLite catalog rows written only after finalization. The worker serializes
heavy operations. Daily schedules use an occurrence idempotency key and
persist the next UTC instant. The optional GCS JSON API integration uses
opt-in Application Default Credentials or an operator-managed token file.
Upload intent persists before network I/O. A retry can accept an existing
object only when its intent marker, checksum and size match. The manifest
is published last, and its generation and the archive generation are
recorded together. Local and cloud expiration
use separate thresholds. Cloud expiration requires a freshly verified
replacement at the same destination, and catalog entries track cloud-only
archives until their generation expires. The daily scheduler can also
enqueue cleanup for an operator-selected immutable image ID. Existing
target replacement is deliberately disallowed until verified recovery and
client-disconnect safeguards are implemented. Application sets contain a
logical dump, selected regular files under an approved root, and optional
consistent SQLite snapshot; they do not contain the encryption key.

## Phase 6 account security, jobs and distribution

- TOTP uses RFC 6238 six-digit SHA-1 codes with a 30-second step and one-step
  clock tolerance; the accepted step is persisted. Recovery codes contain
  128 random bits and only their SHA-256 hashes are stored. Enrollment data
  uses the existing record-bound encrypted secret store and is bound to the
  current session for five minutes. Factor consumption and session creation
  happen in the same SQLite transaction.
- Security mutations require existing-session CSRF and password
  reauthentication. Enabling/disabling TOTP revokes other sessions. Audit
  retention is bounded by age and record IDs (90 days/10,000 entries).
- Durable job history is the in-app notification source. A best-effort
  optional HTTPS webhook sends only job ID and terminal state. A single
  bounded delivery queue, timeout and limited retries cannot change the job
  result. No automatic retry or replay of destructive provider operations.
- Distribution keeps the loopback-only Compose mapping, non-root application
  process and opt-in tool variants. Existing-release planning is independent
  of image build/publish. Local fixtures and measured evidence, not release
  readiness, establish implementation status.

## Phase 7 design constraints

[Phase 7](phases/07.md) extends the current implementation. The following rules apply as each feature lands.

- Keep the metrics provider separate from the Docker adapter. Require an explicit source for containerized host readings. Do not bypass container detection, grant privileged mode or mount the host root. Bound sample history, concurrency, timeouts and collection overhead. Label the Linux environment actually measured.
- Keep ownership checks on the server. Discovery, test connection and viewing settings grant no control. Revalidate each bulk target at execution. Preserve self-protection, external Compose ownership and independent deployment pipelines.
- Caddyfile remains the default authority. M39–M40 add optional API authority only for an explicitly approved private target with protected access and verified restart persistence. Prefer container loopback via a constrained adapter. Never publish the admin port or accept arbitrary request forwarding. Require one writer per installation. Keep ambiguous authority or unverified persistence read-only. Never write through a single-file bind.
- Share connection status, permissions and diagnostics across Settings, Overview and feature pages. Reuse existing secret references and redact errors. Operator-defined path and network restrictions cannot be widened through the UI.

### Phase 7 implementation decisions

The optional Linux service atomically publishes one private-directory snapshot. The manager samples every ten seconds and keeps 60 points in memory. It rotates through up to six running workloads sequentially per cycle, with an eight-second cycle deadline. Inventory and bulk controls reuse detail revision checks and existing jobs. There is no separate bulk job store. Caddy discovery pins an optional inspection ID in settings and never promotes it to a writer. API-only inspection stays read-only pending a demonstrable persistence and writer check. Alert observations are stored in SQLite independently of dashboard navigation.


### Container lifecycle dispatch

The Docker service validates the full ID, current state and operation revision at submission and again in the worker. Standalone control is explicit and is keyed by the immutable ID in `resources`. Import does not grant control over a replacement. A full adoption captures a digest of image, mounts, ports, networks and mutable settings. The previous settings-only digest remains readable and is replaced when an administrator refreshes it or InfraLite updates the configuration.

Application-owned actions also verify the active deployment, application and deployment labels, and resolved image. Runtime status comes from Docker and queued jobs. Historical deployment outcomes remain separate. Compose container actions require an imported project with matching source and membership. Direct deletion of a Compose member is denied. The project-scoped removal job can remove a confirmed stopped member by full ID and atomically refreshes stored membership after Docker succeeds. A single worker uses the existing durable job and audit records for all operations.
