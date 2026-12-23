# Install InfraLite on a Google Cloud VM

Deploy InfraLite as a standalone Docker Compose service on an existing Linux
Compute Engine VM alongside existing workloads, such as IELTS AI TestLab,
Codexis Lab and Caddy. This guide assumes Docker Engine and Compose v2 are
already installed and that the operator has SSH and sudo access.

The initial installation uses a loopback-only port and SSH tunnelling, so it
does not require public DNS, a new firewall rule or changes to existing Caddy
routes. InfraLite runs in real Docker management mode and uses embedded SQLite.
Go, Node.js, Redis and a separate management database are not required on the VM.

> Docker socket access is equivalent to powerful host administrative access.
> Restrict access to trusted administrators. Do not expose port 9090 publicly.
> This guide is based on the repository configuration, not a verified live VM
> deployment. Consult [the tracker](TRACKER.md) for the current verification
> status, particularly backup/restore and release packaging.

## 1. Deployment configuration

| Setting | Value |
| --- | --- |
| Repository | https://github.com/kifayathusain/InfraLite |
| Container name | `infralite` |
| Installation directory | `/opt/infralite` |
| Host port | `127.0.0.1:9090` |
| Container port | `8080` |
| Database | Embedded SQLite |
| Image variant | `full` |
| Docker mode | `local` |
| Restart policy | `unless-stopped` |
| Initial access | SSH tunnel |
| Optional reverse proxy | Existing Caddy |

The full image includes Docker CLI, Compose v2 and PostgreSQL 18 client
tools in addition to the InfraLite application.

## 2. Build and publish a release

1. Open [GitHub Actions](https://github.com/kifayathusain/InfraLite/actions).
2. Select **Build release image (manual)** and choose **Run workflow**.
3. Select the branch containing the intended release (for example, `main`).
4. Enter tag `v0.1.0`, variant `full` and publish `true`.
5. Wait for a successful workflow and confirm the resulting GHCR package.

The resulting example image reference is:

```text
ghcr.io/kifayathusain/infralite:v0.1.0-full
```

Use the actual published version if different. The image reference is an
example, not a claim that the version has already been published. For stronger
release reproducibility, use the verified registry digest instead of a tag.

## 3. Connect to the VM and check prerequisites

From Windows PowerShell:

```powershell
ssh ielts-prod
```

Replace the SSH alias if using a different VM. Run the following inside Linux:

```bash
hostname
sudo docker version
sudo docker compose version
free -h
df -h
sudo ss -ltnp | grep ':9090'
```

No output from the port check normally means no listener exists on port 9090.
If the port is in use, choose another free port and update the host mapping,
trusted origin, SSH tunnel and browser URL consistently. Do not stop existing
workloads to free a port without checking their purpose.

## 4. Pull the image

If the package is private, authenticate first using a GitHub personal access
token (classic) with `read:packages` and access to the package. Enter the token
at the password prompt, not in the command line or in the Compose file.
Skip authentication for public packages.

```bash
sudo docker login ghcr.io -u kifayathusain
```

Pull the published version:

```bash
sudo docker pull ghcr.io/kifayathusain/infralite:v0.1.0-full
```

## 5. Prepare persistent storage and encryption key

The image runs as UID/GID 10001. On a **new installation**, create its private
directories:

```bash
sudo mkdir -p /opt/infralite
sudo install -d -m 0700 -o 10001 -g 10001 /opt/infralite/data
sudo install -d -m 0700 -o 10001 -g 10001 /opt/infralite/secrets
cd /opt/infralite
```

Generate the required 32-byte binary master key once. The shell's noclobber
setting prevents overwriting an existing file.

```bash
sudo sh -c 'umask 077; set -C; head -c 32 /dev/urandom > /opt/infralite/secrets/master.key'
sudo chown 10001:10001 /opt/infralite/secrets/master.key
sudo chmod 600 /opt/infralite/secrets/master.key
sudo stat -c '%s bytes' /opt/infralite/secrets/master.key
```

The expected size is 32 bytes. If the key already exists, especially if
encrypted state exists, preserve it and do not generate a replacement.
The key enables encrypted registry and database credentials, TOTP and encrypted
backups. Store a secure recovery copy outside the VM, separately from the
encrypted data.

The installed layout is:

```text
/opt/infralite/
├── compose.yaml
├── .env
├── data/
│   ├── state.db
│   └── backups/
└── secrets/
    └── master.key
```

InfraLite creates the state database and backup directory as needed.

## 6. Create the environment configuration

For a new installation, create the following file using the VM's actual Docker
socket group. Do not overwrite an existing installation's environment file.

```bash
sudo tee /opt/infralite/.env > /dev/null <<EOF
INFRALITE_IMAGE=ghcr.io/kifayathusain/infralite:v0.1.0-full
INFRALITE_DOCKER_GID=$(stat -c '%g' /var/run/docker.sock)
INFRALITE_ORIGIN=http://localhost:9090
EOF
sudo chmod 600 /opt/infralite/.env
```

This assumes the standard rootful Docker socket at `/var/run/docker.sock`.
If Docker uses a different socket, adapt the bind mount and group ID.

## 7. Create the Docker Compose file

Run `sudo nano /opt/infralite/compose.yaml` and paste the configuration below.
This is a VM-specific configuration based on the repository's release and
local-mode Compose examples. It deliberately uses host directories for
persistent state and the read-only external key.

```yaml
services:
  infralite:
    image: "${INFRALITE_IMAGE}"
    container_name: infralite
    restart: unless-stopped

    labels:
      io.infralite.self: "true"

    ports:
      - "127.0.0.1:9090:8080"

    environment:
      INFRALITE_MODE: "local"
      INFRALITE_ADDR: ":8080"
      INFRALITE_ORIGIN: "${INFRALITE_ORIGIN}"
      INFRALITE_CONTAINER_LOOPBACK: "1"
      INFRALITE_DATA_DIR: "/data"
      INFRALITE_DOCKER_SOCKET: "/var/run/docker.sock"
      INFRALITE_MASTER_KEY_FILE: "/secrets/master.key"
      INFRALITE_BACKUP_DIR: "/data/backups"

    group_add:
      - "${INFRALITE_DOCKER_GID}"

    volumes:
      - /var/run/docker.sock:/var/run/docker.sock
      - ./data:/data
      - ./secrets/master.key:/secrets/master.key:ro

    logging:
      driver: json-file
      options:
        max-size: "10m"
        max-file: "3"
```

The self label protects the manager from its own lifecycle controls. Do not
remove it. The socket group lets the non-root application access Docker without
changing the socket's permissions.

## 8. Start and verify

```bash
cd /opt/infralite
sudo docker compose config --quiet
sudo docker compose up -d
sudo docker compose ps
sudo docker compose logs --tail 100 infralite

curl -fsS http://localhost:9090/api/v1/health
curl -fsS http://localhost:9090/api/v1/ready
```

Expected responses:

```json
{"status":"ok"}
{"status":"ready"}
```

Readiness verifies SQLite, not every integration. After login, check Docker
inventory against `sudo docker ps -a` and confirm the manager is in local mode.
Existing containers are initially read-only until their control is explicitly
enabled. Do not test destructive operations against existing live workloads.

## 9. Create the administrator and access the console

Open another Windows PowerShell window and keep the tunnel running:

```powershell
ssh -N -L 9090:127.0.0.1:9090 ielts-prod
```

Open [http://localhost:9090](http://localhost:9090) in your local browser.
Use this exact origin; a different hostname or port will not pass the trusted
origin checks.

In the VM SSH session, read the one-time bootstrap token:

```bash
sudo docker exec infralite cat /data/bootstrap-token
```

Enter the token in the setup screen and create the administrator with a strong,
unique password. Keep the token private. It expires after 15 minutes and is
removed after successful setup. Before initial setup, restart InfraLite to
issue a fresh token if needed:

```bash
sudo docker restart infralite
```

No new public firewall rule is necessary for the SSH tunnel. Consider enabling
TOTP after setup and store recovery codes securely.

## 10. Connect the existing Caddy installation

Start with inspection only. Identify the Caddy container and inspect its mounts
and networks (replace `caddy` with the actual container name):

```bash
sudo docker ps --format '{{.Names}}\t{{.Image}}' | grep -i caddy
sudo docker inspect caddy --format '{{json .Mounts}}'
sudo docker inspect caddy --format '{{json .NetworkSettings.Networks}}'
```

InfraLite supports editing a Caddyfile at the root of a directory bind shared
with Caddy. Single-file binds and unsupported/API-managed layouts are read-only.
Before enabling edits, identify the actual Caddy container, configuration
directory, Docker network and reachable private HTTP/HTTPS probe listeners.

The corresponding environment settings include
`INFRALITE_CADDY_CONTAINER`, `INFRALITE_CADDY_DIR`,
`INFRALITE_CADDY_HOST_DIR`, `INFRALITE_CADDY_PROBE_ORIGIN`,
`INFRALITE_CADDY_HTTPS_PROBE_ORIGIN` and, for a private CA,
`INFRALITE_CADDY_CA_FILE`. Mount only the required configuration directory at
the path visible to InfraLite. Keep the Caddy admin listener on container
loopback. See [Caddy integration](../README.md#connect-existing-local-caddy).

The initial installation does not modify existing Caddy routes.

### Optional domain-based access

To use `https://infralite.codexislab.com` later:

1. Configure restricted administrative access, preferably a VPN or a suitable
   access control mechanism.
2. Point the DNS record to the VM where applicable.
3. Declare the existing Caddy network as an external Compose network and
   connect the InfraLite service to it. Retain the loopback-only host mapping.
4. Add a Caddy reverse proxy route to `infralite:8080` preserving the original
   Host header. Validate the configuration before reloading.
5. Set `INFRALITE_ORIGIN=https://infralite.codexislab.com` in the environment
   file and recreate InfraLite. Use the exact HTTPS origin thereafter.

The first-install SSH tunnel remains the recommended approach. Once the origin
is changed to HTTPS, direct HTTP access over the tunnel is no longer the
configured browser origin.

## 11. Optional integrations

The basic installation provides Docker management. Full-image tools are
available, but the corresponding integrations still require appropriate
configuration:

- For Compose editing, mount an approved project directory at a consistent
  absolute host/container path and configure `INFRALITE_COMPOSE_ROOT`.
- For PostgreSQL, register an explicit reachable endpoint and a dedicated
  operator. Use a suitable private network and TLS settings. Do not publish a
  database port merely to allow the manager to reach it.
- For Google Cloud Storage backups, configure the bucket and required IAM
  permissions and enable `INFRALITE_GCS_ADC=1` if using application default
  credentials. Check that the VM's service account credentials are accessible
  to the container before relying on the integration.

See the [README](../README.md) and [.env.example](../.env.example) for the
available integration settings. Enable only the integrations you use.

## 12. Upgrade InfraLite

Publish the next version through GitHub Actions. Before upgrading, record the
current image reference and preserve a consistent copy of InfraLite's state,
including SQLite and backup catalog. Securely preserve the existing master key
separately. One simple method is to stop only InfraLite briefly and back up the
data directory while it is stopped; do not copy only the live SQLite file.

Edit `INFRALITE_IMAGE` in `/opt/infralite/.env` to the newly published version.
Then run:

```bash
cd /opt/infralite
sudo docker compose config --quiet
sudo docker compose pull infralite
sudo docker compose up -d --no-deps infralite
sudo docker compose logs --tail 50 infralite
```

Repeat the health and login checks. The state and key survive container
recreation. If recovery requires downgrading after a schema migration, use the
compatible prior image and the pre-upgrade state snapshot rather than assuming
an old binary can read a newly migrated database.

## 13. Routine management

Run these commands from `/opt/infralite`.

| Operation | Command |
| --- | --- |
| Status | `sudo docker compose ps` |
| Follow logs | `sudo docker compose logs -f infralite` |
| Restart | `sudo docker compose restart infralite` |
| Stop | `sudo docker compose stop infralite` |
| Start | `sudo docker compose start infralite` |
| Resource usage | `sudo docker stats infralite --no-stream` |
| Remove manager containers/network, retain bind-mounted data | `sudo docker compose down` |

Do not delete the host data or master key directories unless intentionally
discarding the installation and its recovery material.

## 14. Troubleshooting and verification status

- **Image not found or unauthorized:** check the release workflow, the exact
  published tag and GHCR credentials/package access.
- **Docker unavailable in the UI:** verify the socket exists, compare its
  group ID with `INFRALITE_DOCKER_GID`, and recreate the manager after correcting
  the configuration. Do not make the socket world-writable.
- **State or key permission error:** verify the private paths are readable or
  writable as appropriate by UID 10001 and the original key is 32 bytes.
- **Untrusted host/origin:** access the exact `INFRALITE_ORIGIN` value, including
  the protocol and port.
- **Missing bootstrap token:** check startup logs; the token is only issued
  before administrator setup. Do not delete the SQLite database to reset it.

At the time of writing, phases 1–4 are marked complete and phases 5–6 are
partial in the tracker. The GHCR release and live VM installation have not been
verified as part of writing this guide. Retain existing backup/recovery
mechanisms until the remaining InfraLite recovery functionality is verified.
For current milestone evidence see [TRACKER.md](TRACKER.md).

## Upgrade the existing installation to the Phase 7 working tree

No Phase 7 image has been published. Build from this checkout on a compatible build host with `docker build --target full -t infralite:phase7-local .` and transfer the image with Docker save/load if needed. Match the VM CPU architecture. Keep the existing project name, local mode, socket group, origin, key, data and backup paths.

1. In /opt/infralite record the current image ID and Compose files. Stop only InfraLite with `sudo docker compose stop infralite`. Back up the entire stopped data directory, including WAL/SHM, secrets, .env, Compose files and any separately mounted backup paths to protected independent storage. Verify the backup before proceeding. Retain the old image.
2. Build the Linux collector from the same checkout with `CGO_ENABLED=0 go build -o infralite-collector ./cmd/collector` on Linux. Install it and deploy/infralite-collector.service with the commands below. Add absolute mount points after ExecStart's executable to include additional disks. The default measures /.
3. Copy deploy/compose.metrics.yaml alongside the installed compose.yaml. Update INFRALITE_IMAGE in .env to the locally loaded image. For future operations use both files or merge the metrics environment and read-only mount into the existing service.
4. For Compose, mount only the approved project directory at /projects and set INFRALITE_COMPOSE_ROOT=/projects. Read-only mounts support external files. For Caddy discovery choose an inspection target in Caddy. To enable file changes, set INFRALITE_CADDY_CONTAINER to the existing name, mount the existing Caddy configuration directory read/write at /shared, set INFRALITE_CADDY_DIR=/shared and INFRALITE_CADDY_HOST_DIR to the exact daemon-side source. UID 10001 needs directory access. Configure INFRALITE_CADDY_PROBE_ORIGIN or INFRALITE_CADDY_HTTPS_PROBE_ORIGIN with a reachable private IP and scheme. Never publish 2019. A single-file bind stays read-only until a separately planned Caddy mount migration. Leave independent writers read-only.
5. Verify the existing admin login, issue history migration, readings after two samples, unchanged container IDs and Caddy routes. For rollback stop only InfraLite, restore the stopped pre-upgrade state and matching key, previous Compose files and original image reference before restarting. Image rollback alone cannot reverse SQLite migrations.

```sh
sudo install -m 0755 infralite-collector /usr/local/bin/
sudo install -m 0644 deploy/infralite-collector.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now infralite-collector
sudo systemctl status infralite-collector --no-pager
cd /opt/infralite
sudo docker compose -f compose.yaml -f compose.metrics.yaml config --quiet
sudo docker compose -f compose.yaml -f compose.metrics.yaml up -d --no-deps --pull never infralite
sudo docker compose ps infralite
```


### Rebuild and upgrade with the existing state

On the authorized build machine, from this checkout, run `docker build --target full -t infralite:phase7-local .`. Transfer that exact image to the VM using `docker save -o infralite-phase7.tar infralite:phase7-local` and `sudo docker load -i infralite-phase7.tar` on the VM. The collector is optional for container operations.

From the installed Compose directory, save the original image reference and Compose invocation. Stop only the manager with `sudo docker compose stop infralite`. Copy the entire stopped state directory, including any SQLite journals, and any separate backup path to protected storage. Preserve the original master key separately.

Set `INFRALITE_IMAGE=infralite:phase7-local` in the existing environment file. Keep the service, Compose project, loopback binding, origin, state mount and key mount as installed. Run:

```bash
sudo docker compose config --quiet
sudo docker compose up -d --no-deps --pull never infralite
sudo docker compose logs --tail 50 infralite
curl -fsS http://localhost:9090/api/v1/ready
```

Include existing `-p` and `-f` options in every command where the installation uses them. After signing in, verify Docker Engine status and check that existing application and deployment records are visible. For rollback, stop InfraLite and restore the previous image reference, configuration and stopped state snapshot together.
