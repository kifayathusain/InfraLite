# InfraLite | Instructions for Codex

Build a small, single-host Docker management application. Use [README.md](README.md) as the index and [the tracker](docs/TRACKER.md) for progress. These are implementation specifications. Only code, tests and observed results establish completion.

## How to work

1. Inspect git status, applicable instructions, current code and the requested milestone. Read [architecture](docs/ARCHITECTURE.md), [contracts](docs/CONTRACTS.md) and [local verification](docs/TESTING.md) as relevant. Preserve unrelated edits.
2. For “continue”, start at the earliest incomplete milestone. For a whole phase, work through its milestones in order without stopping for sign-off. Resolve small ambiguities with the simplest compatible choice. Record significant deviations in the affected document.
3. Deliver each feature end to end, including the minimum schema, adapter, service, HTTP route, accessible UI and tests it needs. Introduce components when first used. Avoid scaffolding future modules. Keep the app runnable between milestones.
4. Exercise the acceptance cases, fix failures, then update the tracker with changed paths, actual commands, results and next work. If a dependency is missing, run independent checks and continue independent tasks. Mark unverified behavior explicitly.
5. Report outcomes, limitations and the next ID. Stop at the requested boundary. Do not publish, push, deploy or access live hosts by default.

## Development boundary

Local development and disposable fixtures are sufficient. No production VM, SSH, public DNS, cloud account, real registry credentials, signed release, governance review, approval ticket or preproduction environment is required. Do not invent gates. Use deterministic fakes for unavailable external services and run local integration tests where specified. Never silently replace a failed real operation with simulated success.

Use only test-owned resources for automated mutations. No host-wide prune, arbitrary shell endpoints, arbitrary SQL console or access to unrelated data. Protect the manager itself. Check ownership and fresh target identity before destructive operations. Product confirmations for data loss belong in the UI and API. They do not require a developer to approve each milestone.

## Coding conventions

- Go follows Effective Go and Go Code Review Comments. Use gofmt, go vet, explicit dependencies, small consumer-owned interfaces at system boundaries, context deadlines and wrapped errors. Close streams and rows, bound concurrency, propagate cancellation and keep transactions short. Prefer standard packages. Avoid global mutable state and panic for expected failures.
- TypeScript strict mode, React function components, hooks lint rules, semantic HTML and keyboard access. Use typed API calls, stable query keys and mutation invalidation. Show loading, empty, error and retry states. Keep secrets out of URLs, storage, analytics, query caches and toast messages.
- Parameterize values, quote validated identifiers with driver support and use migrations for every schema change. Use fixed executables and argument arrays when an SDK cannot do the job. Never interpolate untrusted data into commands or configuration.
- Apply OWASP guidance for sessions, CSRF, validation, access control, secrets and safe logs. Enforce permissions server-side. Prefer vetted libraries. Commit dependency lockfiles and document new runtime requirements.
- Keep changes small and idiomatic. Test observable behavior, error paths and persistence. No skipped tests disguised as passes, TODO-only implementations, unrelated refactors or speculative frameworks. Update user-facing setup instructions when commands change.
