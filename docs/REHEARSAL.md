# Compatibility rehearsal (M34)

Use a disposable Linux VM or local isolated daemon. **Do not run these steps
against an existing live host.** The supplied Compose file describes two
external web services, an existing Caddy 2.10 installation, private PostgreSQL
18 and named persistent volumes. The app services are intentionally not
InfraLite-managed. There is no public DNS or ACME dependency. PostgreSQL has
no published port. The two sites have marker responses.

## Prepare a run-specific fixture

1. Copy the entire `deploy/rehearsal` directory to a fresh temporary directory
   on the disposable host. Make the copied Caddy directory mount writable by
   changing only the copied Compose file's `./caddy:/etc/caddy:ro` to
   `./caddy:/etc/caddy:rw` if route editing will be rehearsed. Keep the source
   checked-in Caddyfile unchanged.
2. Select an explicitly disposable Docker context and a unique Compose
   project name, e.g. `infralite-rehearsal-<run-id>`. Use those values on every
   command. Preload the required images if using an isolated daemon.
3. Run `docker --context <context> compose -p <project> -f <copy>/compose.yaml config --quiet`
   then `up -d`. Record the exact service IDs, image versions and volume IDs
   before altering any resources. Obtain the Caddy loopback port with
   `docker --context <context> compose -p <project> -f <copy>/compose.yaml port caddy 80`.
4. Check both marker responses with Host headers `site-a.test` and
   `site-b.test`. Query the fixture PostgreSQL tables using psql in its
   container, and record row count, foreign key, index and sequence.
5. Start InfraLite on a separate loopback port and separate state directory
   in local mode, with the disposable Engine socket, a fresh master key,
   compatible PostgreSQL client tools, copied Caddy directory and target
   container name. Configure the shared bridge and Caddy probe origin using
   the reported loopback HTTP port. Register the private PostgreSQL endpoint
   using the fixture operator; use its private IP and explicit plaintext
   setting only on this disposable network.

## Acceptance sequence

| Step | Action | Independent observation |
|---|---|---|
| Discovery | Load containers, Compose, Caddy and PostgreSQL | Two external sites are discovered and remain externally owned; current Caddyfile remains unchanged |
| Route test | Add a new HTTP test alias through InfraLite to site A | New Host returns marker A; both existing Host responses still match |
| Failed update | Preview a change with an unavailable candidate upstream | Reject apply or rollback to old response; inspect revision and error; neither existing site is stopped |
| Backup | Back up the populated rehearsal database | History records verified archive size and SHA-256, then download and compare hash |
| Restore | Restore into a new run-owned database | Compare sorted parent/child rows, index, FK, sequence and reapply/test grants separately |
| Set recovery | Capture a selected marker file plus checked database archive | Stage into a fresh directory and compare checksums; do not overwrite original files |
| Remove manager | Stop only InfraLite; leave existing Compose project up | Both marker responses and source database remain reachable; volume IDs unchanged |

Use a new test-owned target name for each restore. Never delete the source
database, prune the daemon, or adopt the entire external project. If a failed
restore leaves a staged database, verify its recorded identity and use the
normal confirmed removal flow. Rehearse cleanup only against the exact
run-specific Compose project and verify its labels/IDs first. Run `down`
without `-v` if preserving fixture data; delete volumes only for the named
disposable fixture after independent confirmation. Never remove a shared
network or external sentinel.

## Evidence and live boundary

Record engine/Compose versions, image digests, runtime, before/after marker
responses, database comparisons, backup checksum and manager removal result.
The fixture manifest has been prepared, but an actual full run is required;
passing Compose expansion is not evidence that the services ran. In the
current Windows workspace the local Docker socket has returned permission
denied; therefore this compatibility rehearsal is not yet observed. Live
adoption, publishing and deployment remain operator-controlled and optional.

## Phase 7 Linux rehearsal

Use a fresh disposable Linux daemon with no other workloads and a copy of this directory. Install the host collector described in README. Run from the copied directory. Supply IMAGE as a locally built full image. The copy must be traversable by UID 10001 and its Caddy directory writable by that UID. Never change the original directory.

```sh
export INFRALITE_REHEARSAL=iltest$(openssl rand -hex 6)
r=$INFRALITE_REHEARSAL
docker compose -p "$r" up -d
docker compose -p "${r}work" -f workloads/compose.yaml up -d
docker run -d --health-cmd "test -f /tmp/healthy" --health-interval 2s --health-retries 2 --name "$r-standalone" --label io.infralite.fixture="$r" nginx:1.28-alpine
caddy=$(docker compose -p "$r" ps -q caddy)
ip=$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$caddy")
docker run -d --name "$r-manager" --label io.infralite.fixture="$r" --label io.infralite.self=true \
 --network "${r}_public" --group-add "$(stat -c %g /var/run/docker.sock)" -p 127.0.0.1:19090:8080 \
 -v /var/run/docker.sock:/var/run/docker.sock -v /run/infralite-host:/run/infralite-host:ro \
 -v "$PWD/workloads:/projects:ro" -v "$PWD/caddy:/shared" -v "$r-state:/data" \
 -e INFRALITE_HOST_METRICS=snapshot -e INFRALITE_MODE=local -e INFRALITE_DATA_DIR=/data \
 -e INFRALITE_CONTAINER_LOOPBACK=1 -e INFRALITE_ADDR=:8080 -e INFRALITE_ORIGIN=http://127.0.0.1:19090 \
 -e INFRALITE_COMPOSE_ROOT=/projects -e INFRALITE_CADDY_CONTAINER="$caddy" \
 -e INFRALITE_CADDY_DIR=/shared -e INFRALITE_CADDY_HOST_DIR="$PWD/caddy" \
 -e INFRALITE_CADDY_PROBE_ORIGIN="http://$ip" "$IMAGE"
```

After readiness and marker initialization, from the repository run `node web/rehearsal.mjs` in the same shell with Playwright Chromium installed. It checks local labels, IDs, routes, database rows, RAM, lifecycle, service restart, publication, creation and restart. The three stats snapshots are smoke measurements only. Run M32 sampling separately. Discard the entire isolated test VM after recording results. Do not use this helper with a shared context.
