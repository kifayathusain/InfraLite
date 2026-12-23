# Codex prompts

Open the repository root. Paste one block for a phase or one bullet for a smaller iteration. Instructions assume local work and do not authorize changes to production.

## Resume automatically

```text
Read AGENTS.md, inspect git status and reconcile docs/TRACKER.md with code and tests. Resume the earliest incomplete milestone. Finish its vertical slice, exercise the documented success and failure paths, update evidence and report the next ID. Do not stop for release decisions. If an integration is unavailable, run the independent work and identify precisely what remains unverified.
```

## Phase 1 · Foundation and Docker

```text
Read AGENTS.md and docs/TRACKER.md. Implement M01–M07 from docs/phases/01.md in order, resuming at the first incomplete item. Build a runnable local console and safely manage a disposable Docker workload. Start with a clean checkout. Keep demo mode independent of Docker. Introduce auth before any host operation. Run each local acceptance case, fix regressions and record evidence as you go. Complete all feasible work in this phase without waiting for production access or approvals. Summarize remaining checks and stop before starting another phase.
```

## Phase 2 · Deployment and Compose

```text
Read AGENTS.md and docs/TRACKER.md. Implement M08–M13 from docs/phases/02.md in order, resuming at the first incomplete item. Deploy a local or registry image, update it and recover from a failed update. Reuse Phase 1 jobs and Docker inventory. Use a fake registry and a local HTTP fixture for deployment tests. Run each local acceptance case, fix regressions and record evidence as you go. Complete all feasible work in this phase without waiting for production access or approvals. Summarize remaining checks and stop before starting another phase.
```

## Phase 3 · Existing Caddy

```text
Read AGENTS.md and docs/TRACKER.md. Implement M14–M18 from docs/phases/03.md in order, resuming at the first incomplete item. Graphically add and edit routes on an existing Caddy installation with reversible changes. Use a local Caddy 2.10 fixture with pre-existing routes. Prepare previews before enabling writes through M17. Run each local acceptance case, fix regressions and record evidence as you go. Complete all feasible work in this phase without waiting for production access or approvals. Summarize remaining checks and stop before starting another phase.
```

## Phase 4 · PostgreSQL provisioning

```text
Read AGENTS.md and docs/TRACKER.md. Implement M19–M23 from docs/phases/04.md in order, resuming at the first incomplete item. Create databases and least-privilege credentials while leaving data administration in pgAdmin. Use a disposable PostgreSQL 18 cluster. Test effective grants through real role connections. Run each local acceptance case, fix regressions and record evidence as you go. Complete all feasible work in this phase without waiting for production access or approvals. Summarize remaining checks and stop before starting another phase.
```

## Phase 5 · Backup and recovery

```text
Read AGENTS.md and docs/TRACKER.md. Implement M24–M28 from docs/phases/05.md in order, resuming at the first incomplete item. Back up a populated database and prove restoration into a fresh database. Use local storage first, a fake GCS endpoint and a synthetic dataset. Treat restore as a data-changing job. Run each local acceptance case, fix regressions and record evidence as you go. Complete all feasible work in this phase without waiting for production access or approvals. Summarize remaining checks and stop before starting another phase.
```

## Phase 6 · Hardening and packaging

```text
Read AGENTS.md and docs/TRACKER.md. Implement M29–M34 from docs/phases/06.md in order, resuming at the first incomplete item. Verify the integrated manager locally and prepare optional distribution. Keep release and production operations opt-in. Record measured results and any environment gaps. Run each local acceptance case, fix regressions and record evidence as you go. Complete all feasible work in this phase without waiting for production access or approvals. Summarize remaining checks and stop before starting another phase.
```

## Start Phase 7

Use an explicit Phase 7 request to prioritize existing-host improvements while M27–M34 remain open. An unqualified "continue" still resumes the earliest incomplete milestone under AGENTS.md.

### Start with M35 only

```text
Read AGENTS.md, README.md, docs/TRACKER.md, docs/phases/07.md, docs/ARCHITECTURE.md, docs/CONTRACTS.md and docs/TESTING.md. Inspect git status and preserve existing edits. Implement only M35 in Phase 7. Reproduce missing host metrics in a containerized manager, add a safe opt-in Linux host source, connect it to Overview and document the Compose setup. Verify accurate host scope, degraded states and recovery using disposable fixtures. Run the affected Go, frontend and browser checks. Record changed paths, actual commands, results and unverified behavior in the tracker. Stop before M36. Do not access a live VM, deploy, publish or push.
```

### Complete Phase 7

```text
Follow AGENTS.md. Inspect git status, README.md, docs/TRACKER.md and docs/phases/07.md, then read the relevant architecture, contracts and testing sections. Work specifically on Phase 7, M35 through M45, starting at its first incomplete milestone. Preserve unrelated edits and leave M27–M34 open. Implement each slice end to end in order without waiting for sign-off. Verify acceptance locally, fix failures, update setup guidance and record actual evidence in the tracker after each milestone. Continue independent work if a dependency is unavailable. Use disposable fixtures only. Do not access live hosts, deploy, publish or push. Stop after M45 and report remaining gaps.
```

## One milestone at a time

- **M01** · Implement only M01 from docs/phases/01.md under AGENTS.md. Create the Go module using the repository origin, React/Vite strict TS client, lockfiles, embedded assets, health endpoint, responsive navigation and multi-stage image. Verify all M01 acceptance cases and update docs/TRACKER.md with results.
- **M02** · Implement only M02 from docs/phases/01.md under AGENTS.md. Add SQLite migrations, settings, structured request logs, request IDs, readiness, graceful shutdown and validated demo/local configuration.. Verify all M02 acceptance cases and update docs/TRACKER.md with results.
- **M03** · Implement only M03 from docs/phases/01.md under AGENTS.md. Implement one-time setup, Argon2id passwords, rate-limited login, rotating opaque sessions, idle and absolute expiry, logout, CSRF and audit. Verify all M03 acceptance cases and update docs/TRACKER.md with results.
- **M04** · Implement only M04 from docs/phases/01.md under AGENTS.md. Implement Docker SDK adapter and deterministic fake. Verify all M04 acceptance cases and update docs/TRACKER.md with results.
- **M05** · Implement only M05 from docs/phases/01.md under AGENTS.md. Display CPU, RAM, disk, network, uptime, health counts and recent activity. Verify all M05 acceptance cases and update docs/TRACKER.md with results.
- **M06** · Implement only M06 from docs/phases/01.md under AGENTS.md. Add details, stats, start, stop, pause, resume, restart, protected remove, restart policy and resource updates. Verify all M06 acceptance cases and update docs/TRACKER.md with results.
- **M07** · Implement only M07 from docs/phases/01.md under AGENTS.md. Implement local images, public pull, inspect, tag/digest views, networks, connect/disconnect, named volumes and dependency views. Verify all M07 acceptance cases and update docs/TRACKER.md with results.
- **M08** · Implement only M08 from docs/phases/02.md under AGENTS.md. Implement encrypted credentials, registry CRUD, connection test, rotation and dependency-aware delete. Verify all M08 acceptance cases and update docs/TRACKER.md with results.
- **M09** · Implement only M09 from docs/phases/02.md under AGENTS.md. Support Docker Hub and GHCR public/private pulls, local images, pull policies, platform checks, digest pinning, paged tags when available, update checks and progress. Verify all M09 acceptance cases and update docs/TRACKER.md with results.
- **M10** · Implement only M10 from docs/phases/02.md under AGENTS.md. Capture name, image, network, internal port, optional loopback mapping, restart policy, CPU, memory and readiness check. Verify all M10 acceptance cases and update docs/TRACKER.md with results.
- **M11** · Implement only M11 from docs/phases/02.md under AGENTS.md. Add env editor, dotenv import without expansion or execution, masked secret references, named volumes, read-only binds, approved data roots and networks. Verify all M11 acceptance cases and update docs/TRACKER.md with results.
- **M12** · Implement only M12 from docs/phases/02.md under AGENTS.md. Retain previous digest and configuration. Verify all M12 acceptance cases and update docs/TRACKER.md with results.
- **M13** · Implement only M13 from docs/phases/02.md under AGENTS.md. Group discovered projects. Verify all M13 acceptance cases and update docs/TRACKER.md with results.
- **M14** · Implement only M14 from docs/phases/03.md under AGENTS.md. Discover Caddy container, version, active config source, network and mount layout. Verify all M14 acceptance cases and update docs/TRACKER.md with results.
- **M15** · Implement only M15 from docs/phases/03.md under AGENTS.md. Create and edit domain, aliases, destination container or approved upstream, internal port, enabled state and delete preview. Verify all M15 acceptance cases and update docs/TRACKER.md with results.
- **M16** · Implement only M16 from docs/phases/03.md under AGENTS.md. Add redirects, compression, path matching and optional prefix stripping, header policies, HTTPS settings, automatic WebSocket proxying and certificate status when observable. Verify all M16 acceptance cases and update docs/TRACKER.md with results.
- **M17** · Implement only M17 from docs/phases/03.md under AGENTS.md. Serialize changes. Verify all M17 acceptance cases and update docs/TRACKER.md with results.
- **M18** · Implement only M18 from docs/phases/03.md under AGENTS.md. Add optional domains to the wizard. Verify all M18 acceptance cases and update docs/TRACKER.md with results.
- **M19** · Implement only M19 from docs/phases/04.md under AGENTS.md. Discover PostgreSQL candidates, register explicit endpoints and encrypted credentials, test connectivity and capabilities. Verify all M19 acceptance cases and update docs/TRACKER.md with results.
- **M20** · Implement only M20 from docs/phases/04.md under AGENTS.md. Use the deployment engine to create a pinned official PostgreSQL image, private network, persistent volume and generated initial password. Verify all M20 acceptance cases and update docs/TRACKER.md with results.
- **M21** · Implement only M21 from docs/phases/04.md under AGENTS.md. List names, sizes and owners. Verify all M21 acceptance cases and update docs/TRACKER.md with results.
- **M22** · Implement only M22 from docs/phases/04.md under AGENTS.md. Create login and group roles, reset passwords, toggle LOGIN and manage grants, revocation and safe deletion. Verify all M22 acceptance cases and update docs/TRACKER.md with results.
- **M23** · Implement only M23 from docs/phases/04.md under AGENTS.md. Show private Docker endpoints separately from reachable host or SSH tunnel details. Verify all M23 acceptance cases and update docs/TRACKER.md with results.
- **M24** · Implement only M24 from docs/phases/05.md under AGENTS.md. Use version-compatible pg_dump custom format for selected databases. Verify all M24 acceptance cases and update docs/TRACKER.md with results.
- **M25** · Implement only M25 from docs/phases/05.md under AGENTS.md. Persist daily or cron schedules, IANA zone, next run, overlap prevention, distinct local/cloud retention and failure events. Verify all M25 acceptance cases and update docs/TRACKER.md with results.
- **M26** · Implement only M26 from docs/phases/05.md under AGENTS.md. Add optional GCS destination, prefix and connection test. Verify all M26 acceptance cases and update docs/TRACKER.md with results.
- **M27** · Implement only M27 from docs/phases/05.md under AGENTS.md. Accept trusted local, uploaded or GCS backups. Verify all M27 acceptance cases and update docs/TRACKER.md with results.
- **M28** · Implement only M28 from docs/phases/05.md under AGENTS.md. Support selected app data, volumes, Compose and Caddy files, consistent SQLite snapshot and protected secrets. Verify all M28 acceptance cases and update docs/TRACKER.md with results.
- **M29** · Implement only M29 from docs/phases/06.md under AGENTS.md. Add optional TOTP enrollment, recovery codes, session revocation, security settings, audit search and bounded retention. Verify all M29 acceptance cases and update docs/TRACKER.md with results.
- **M30** · Implement only M30 from docs/phases/06.md under AGENTS.md. Consolidate restart reconciliation, interrupted job diagnostics, safe cancellation, bounded retry and in-app notifications. Verify all M30 acceptance cases and update docs/TRACKER.md with results.
- **M31** · Implement only M31 from docs/phases/06.md under AGENTS.md. Automate the journeys in TESTING.md with Playwright and isolated services. Verify all M31 acceptance cases and update docs/TRACKER.md with results.
- **M32** · Implement only M32 from docs/phases/06.md under AGENTS.md. Provide a repeatable local benchmark of idle, polling, log streaming and backup workloads. Verify all M32 acceptance cases and update docs/TRACKER.md with results.
- **M33** · Implement only M33 from docs/phases/06.md under AGENTS.md. Provide CI for formatting, tests and builds. Verify all M33 acceptance cases and update docs/TRACKER.md with results.
- **M34** · Implement only M34 from docs/phases/06.md under AGENTS.md. Recreate an existing VM layout with external Compose, two sites, Caddy 2.10, PostgreSQL 18, persistent disk and marker data. Verify all M34 acceptance cases and update docs/TRACKER.md with results.

- **M35** — Implement only M35 (Docker-compatible host monitoring) from docs/phases/07.md under AGENTS.md. Verify its acceptance cases and update docs/TRACKER.md with evidence.
- **M36** — Implement only M36 (Dashboard and resource charts) from docs/phases/07.md under AGENTS.md. Verify its acceptance cases and update docs/TRACKER.md with evidence.
- **M37** — Implement only M37 (Container actions and existing workloads) from docs/phases/07.md under AGENTS.md. Verify its acceptance cases and update docs/TRACKER.md with evidence.
- **M38** — Implement only M38 (Simplified container creation and deployment) from docs/phases/07.md under AGENTS.md. Verify its acceptance cases and update docs/TRACKER.md with evidence.
- **M39** — Implement only M39 (Caddy connection wizard) from docs/phases/07.md under AGENTS.md. Verify its acceptance cases and update docs/TRACKER.md with evidence.
- **M40** — Implement only M40 (Existing routes and certificates) from docs/phases/07.md under AGENTS.md. Verify its acceptance cases and update docs/TRACKER.md with evidence.
- **M41** — Implement only M41 (Compose discovery and management) from docs/phases/07.md under AGENTS.md. Verify its acceptance cases and update docs/TRACKER.md with evidence.
- **M42** — Implement only M42 (Responsive navigation and visual redesign) from docs/phases/07.md under AGENTS.md. Verify its acceptance cases and update docs/TRACKER.md with evidence.
- **M43** — Implement only M43 (Centralized integration settings) from docs/phases/07.md under AGENTS.md. Verify its acceptance cases and update docs/TRACKER.md with evidence.
- **M44** — Implement only M44 (Health alerts and diagnostics) from docs/phases/07.md under AGENTS.md. Verify its acceptance cases and update docs/TRACKER.md with evidence.
- **M45** — Implement only M45 (Existing-host end-to-end verification) from docs/phases/07.md under AGENTS.md. Verify its acceptance cases and update docs/TRACKER.md with evidence.

## Review the current phase

```text
Compare the latest implemented phase with its specification, repository instructions and observable behavior. Run targeted tests. Report findings by impact with file locations, reproduction and missing coverage. Separate unfinished code from unverified local tests and optional live operations. Do not change files in this review.
```

## Fix verified gaps

```text
Reproduce the reported gaps for the current phase using disposable fixtures. Add regression tests and make focused fixes. Re-run affected checks, update the tracker and list any unresolved failures. Preserve unrelated edits and do not add deployment prerequisites.
```
