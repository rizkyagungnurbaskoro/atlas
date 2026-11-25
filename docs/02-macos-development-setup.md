# Atlas — macOS Development Environment Setup

> **Out of date.** Sections 6 and 8 create `atlas-network` and
> `atlas-proxy` by hand. A proxy created that way has no
> `atlas.proxy=true` label, so `atlas init` and the Controller refuse to
> use it. Run `atlas init` instead, as in the
> [quick start](quickstart.md). For integration tests, see
> [testing-integration.md](testing-integration.md).

**Project:** Atlas — Lightweight Self-Hosted PaaS  
**Platform:** macOS (Apple Silicon ARM64)  
**Editor:** VSCodium  
**Go:** 1.27.4  
**Docker:** 29.9.3  
**Repository:** https://github.com/rizkyagungnurbaskoro/atlas

## 1. Overview

This document describes how to configure, run, and validate Atlas on an Apple Silicon Mac.

Atlas was migrated from Windows to macOS in November 2026. The migration successfully verified native Go compilation, Docker Engine connectivity, persistent Docker volumes, Nginx reverse proxy configuration, automatic routing synchronization, and application deployment.

The original Windows environment remains a separate installation.

## 2. Prerequisites

Install the following software:

- Homebrew
- Git
- Go
- Docker Desktop
- VSCodium

Install development tools using Homebrew:

```bash
brew install go git
brew install --cask docker-desktop vscodium
```

Verify the architecture and installed tools:

```bash
uname -m
go version
docker --version
git --version
```

Expected architecture: `arm64`.

Launch Docker Desktop and confirm that Docker Engine is running.

## 3. Clone the Repository

```bash
mkdir -p ~/Projects
cd ~/Projects

git clone https://github.com/rizkyagungnurbaskoro/atlas.git

cd atlas
codium .
```

If the repository is private, GitHub authentication is required.

## 4. Configure Docker Connectivity

On macOS, Docker Desktop provides its Unix socket at:

```text
$HOME/.docker/run/docker.sock
```

The Docker CLI can automatically use the active Docker context, but Atlas's current Go Docker client requires an explicit `DOCKER_HOST` environment variable.

Configure Zsh:

```bash
echo 'export DOCKER_HOST="unix://$HOME/.docker/run/docker.sock"' >> ~/.zshrc

source ~/.zshrc
```

Verify Docker Engine:

```bash
docker info --format '{{.ServerVersion}}'
```

Verify the Atlas Docker SDK connection:

```bash
go run ./cmd/dockercheck
```

Expected successful output:

```text
Atlas connected to Docker Engine!
Found 0 containers
```

The number of containers may differ.

## 5. Build and Test Atlas

Run all Go tests:

```bash
go test ./...
```

Build the CLI and controller:

```bash
go build ./cmd/atlas
go build ./cmd/controller
```

These commands generate native macOS binaries in the repository directory.

The `.gitignore` excludes the generated root-level binaries.

## 6. Configure Docker Networking

Atlas uses a shared Docker bridge network named `atlas-network`.

Create the network if it does not already exist:

```bash
docker network inspect atlas-network >/dev/null 2>&1 || \
docker network create atlas-network
```

Verify:

```bash
docker network inspect atlas-network \
  --format '{{.Name}} | {{.Driver}} | {{.Scope}}'
```

Expected:

```text
atlas-network | bridge | local
```

## 7. Configure Persistent Storage

For development testing, create a persistent volume owned by the
example app `atlas-volume-a` (`examples/volume-persistence-a.json`).
Atlas only mounts volumes labelled for the deploying app; see
[volumes.md](volumes.md). If you skip this step, the first deploy of
that app creates the volume with these labels for you.

```bash
docker volume create \
  --label atlas.managed=true \
  --label atlas.app=atlas-volume-a \
  atlas-volume-a-data
```

Create a test checkpoint:

```bash
docker run --rm \
  -v atlas-volume-a-data:/data \
  alpine:3.20 \
  sh -c 'echo "Atlas macOS checkpoint" > /data/checkpoint.txt'
```

Verify:

```bash
docker run --rm \
  -v atlas-volume-a-data:/data:ro \
  alpine:3.20 \
  cat /data/checkpoint.txt
```

This creates new test data. It does not restore the original Windows Docker volume.

**Important:** Do not overwrite existing persistent data when reusing this setup procedure.

## 8. Initialize the Nginx Reverse Proxy

Atlas requires an Nginx container named `atlas-proxy`, connected to `atlas-network`.

Create a local runtime configuration directory:

```bash
mkdir -p .atlas-local/nginx
```

Create `.atlas-local/nginx/default.conf`:

```nginx
server {
    listen 80 default_server;
    server_name _;
    return 404;
}
```

Start the proxy:

```bash
docker run -d \
  --name atlas-proxy \
  --network atlas-network \
  -p 127.0.0.1:8080:80 \
  -v "$(pwd)/.atlas-local/nginx/default.conf:/etc/nginx/conf.d/default.conf:ro" \
  nginx:stable-alpine
```

This initialization command is intended for a fresh environment where `atlas-proxy` does not exist.

Verify that the proxy is running:

```bash
docker ps --filter "name=atlas-proxy"
```

Test the default route:

```bash
curl -sS -o /dev/null -w "%{http_code}\n" \
  -H "Host: unknown.localhost" \
  http://127.0.0.1:8080/
```

Expected HTTP status: `404`.

## 9. Automatic Nginx Route Synchronization

Atlas discovers running application containers using Docker metadata.

Relevant requirements include:

- `atlas.managed=true`
- Connection to `atlas-network`
- `atlas.route.hostname`
- `atlas.route.port`

Atlas generates routes only for eligible running applications.

Synchronize the proxy:

```bash
go run ./cmd/proxycheck --sync
```

Verify Nginx syntax:

```bash
docker exec atlas-proxy nginx -t
```

The synchronization process stages a candidate configuration, validates it, and activates it with rollback protection.

The following commands are also available:

```bash
go run ./cmd/proxycheck --stage
go run ./cmd/proxycheck --validate
go run ./cmd/proxycheck --activate
go run ./cmd/proxycheck --apps-only
```

## 10. Start Atlas Controller

From the project directory:

```bash
go run ./cmd/controller
```

The controller listens on:

```text
127.0.0.1:9000
```

Keep the controller process running.

Open another terminal and test:

```bash
curl -i http://127.0.0.1:9000/health
```

Expected HTTP status: `200`.

## 11. Deploy a Test Application

Use the existing deployment specification:

```text
examples/auto-routing-final.json
```

Example configuration:

```json
{
  "name": "atlas-auto-final",
  "image": "nginx:stable-alpine",
  "host_port": 8127,
  "container_port": 80,
  "memory_mb": 256,
  "cpus": 0.5
}
```

Deploy through the Atlas Controller:

```bash
curl -i -X POST \
  http://127.0.0.1:9000/deploy \
  -H "Content-Type: application/json" \
  --data-binary @examples/auto-routing-final.json
```

Verify the container:

```bash
docker ps --filter "name=atlas-auto-final"
```

Verify automatic routing:

```bash
curl -sS -o /dev/null -w "%{http_code}\n" \
  -H "Host: atlas-auto-final.localhost" \
  http://127.0.0.1:8080/
```

Expected HTTP status: `200`.

## 12. Troubleshooting

### Docker SDK cannot connect

**Error:**

```text
dial unix /var/run/docker.sock:
connect: no such file or directory
```

**Resolution:** Ensure Docker Desktop is running and configure `DOCKER_HOST` to use the Docker Desktop socket.

### Docker CLI works but Atlas fails

The Docker CLI may use the active `desktop-linux` context while Atlas attempts to connect through `/var/run/docker.sock`.

Verify:

```bash
docker context ls
echo "$DOCKER_HOST"
```

### Nginx returns HTTP 404

An HTTP `404` is expected when no route matches the requested hostname.

Confirm the container is running, connected to `atlas-network`, and contains the necessary Atlas routing labels.

Then synchronize:

```bash
go run ./cmd/proxycheck --sync
```

### Nginx returns HTTP 502

A `502` generally indicates that Nginx cannot successfully communicate with the configured upstream application.

Inspect the application state:

```bash
docker ps -a
```

Inspect proxy logs:

```bash
docker logs atlas-proxy
```

Check container network membership, upstream hostname, and container port.

### Port already allocated

Check running containers:

```bash
docker ps
```

Verify that ports `8080`, `9000`, and the requested application host port are not already in use.

### Proxy container already exists

Do not run the initialization command again.

Inspect the existing proxy:

```bash
docker ps -a --filter "name=atlas-proxy"
```

If stopped, start it using:

```bash
docker start atlas-proxy
```

## 13. Git Hygiene

The following files and directories should remain excluded from Git:

```gitignore
# Local Atlas runtime configuration
.atlas-local/

# macOS Go build outputs
/atlas
/controller

# Local Nginx configuration backups
/infra/nginx/backup/
```

Never commit credentials, local secrets, Docker volume archives, or generated binaries.

## 14. Migration Verification Summary

The following checks passed during the November 2026 migration:

| Component | Result |
|---|---|
| Git repository clone | PASS |
| Native Go ARM64 build | PASS |
| Go test suite | PASS |
| Docker Engine connectivity | PASS |
| Docker network creation | PASS |
| Test volume creation | PASS |
| Nginx proxy initialization | PASS |
| Default HTTP 404 routing | PASS |
| Automatic proxy synchronization | PASS |
| Controller health endpoint | PASS |
| Application deployment | PASS |
| Automatic HTTP 200 routing | PASS |

The original Windows Docker volume archive was not transferred. A replacement development test volume was created on macOS.

## 15. Future Improvements

Recommended follow-up work:

1. Make Atlas's Docker client respect the active Docker context automatically.
2. Automate Nginx proxy initialization.
3. Add an `atlas init` command for preparing local infrastructure.
4. Improve cross-platform configuration through environment variables or configuration files.
5. Add automated integration tests for Windows and macOS.
6. Introduce persistent volume backup and restore commands.
7. Add a first-run environment validation command.

These improvements would reduce manual infrastructure setup and improve Atlas's portability.

---

**Document status:** Initial macOS migration setup verified.  
**Migration date:** 14 November 2026.