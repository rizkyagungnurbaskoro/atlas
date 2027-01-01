# Atlas

**A small, self-hosted Platform as a Service for one machine, built with
Go, Docker Engine and Nginx.**

Website: https://atlas-selfhosted-paas.netlify.app

Atlas deploys containerized applications from a short JSON spec, routes
each one at its own hostname, checks that it actually serves HTTP, and
rolls a failed redeploy back to the previous version. You drive it from
the `atlas` CLI or from a web dashboard. Everything is managed on
loopback, and Atlas keeps no database: Docker labels are its source of
truth.

![Atlas dashboard overview](docs/images/overview.png)

> **Status: early release (v0.2.x).** Atlas is a single-host project
> built for learning, demos and small self-hosted setups. The CLI, REST
> API and spec format may still change. Read
> [Known limitations](#known-limitations) before you rely on it.

## Why Atlas

Running a few containers on one server usually means a pile of
`docker run` commands, a hand-edited reverse proxy and no answer to "did
the new version actually come up?". Atlas wraps that in one workflow:

- describe the app once (image, ports, limits, environment, volumes);
- deploy it and watch each step stream in;
- reach it at `http://<name>.localhost:8080` without editing Nginx;
- redeploy, and get the previous version back automatically if the new
  one never becomes ready.

## Capabilities

- **Infrastructure setup:** `atlas init` creates the `atlas-network`
  bridge network and the `atlas-proxy` Nginx container, idempotently.
- **App lifecycle:** deploy, list, inspect, logs, stop, start, restart
  and delete, from the CLI, the REST API or the dashboard.
- **Deploy specs:** validated JSON with image, ports, memory and CPU
  limits, environment and named volumes; missing images are pulled.
  Progress streams live (NDJSON).
- **Hostname routing:** each app is routed at `<name>.<base domain>`
  through the proxy. Routes follow the running apps at startup, every
  30 seconds and after every change; each Nginx config is validated with
  `nginx -t` and the previous one is restored on failure.
- **Readiness:** after deploy, start, restart and redeploy, a bounded
  check reports whether the app serves HTTP.
- **Redeploy with automatic rollback:** the previous container is kept,
  stopped, until the new one passes its readiness check, and is
  restored if it does not. There is a short downtime while the old
  version stops and the new one starts. An interrupted redeploy can be
  rolled back by hand.
- **Web dashboard:** overview, app list and detail, live deploy and
  redeploy progress, logs, lifecycle actions and rollback, behind a
  password login.
- **Safety:** per-app operation lock, cleanup that only touches what
  Atlas created, volumes owned by one app, graceful shutdown.

| Applications | Deploy |
|---|---|
| ![Application list](docs/images/apps.png) | ![Deploy form](docs/images/deploy-form.png) |
| **Deploy progress** | **Application detail and logs** |
| ![Deploy progress](docs/images/deploy-progress.png) | ![Application detail with logs](docs/images/app-detail.png) |

A redeploy whose new version never became ready, rolled back
automatically:

![Redeploy rolled back](docs/images/redeploy-rollback.png)

The screenshots come from the real dashboard, running against the test
controller used by the browser tests, with sample data.

## Architecture

```text
                        everything below listens on loopback only

  atlas CLI ───── HTTP + Bearer token ──────────┐
                                                ▼
  Browser ── password ──▶ Dashboard ── token ──▶ Controller ── Docker API ──▶ Docker Engine
  (Chrome, Firefox)       Next.js, [::1]:3000    Go REST API,                   │ creates and
         │                                       127.0.0.1:9000                 │ labels
         │                                             │ writes routes          ▼
         │                                             ▼               ┌─────────────────────┐
         └─── http://<app>.localhost:8080 ──────▶ atlas-proxy ────────▶│ app containers       │
                                                  Nginx, 127.0.0.1:8080│ on atlas-network     │
                                                                       └─────────────────────┘
```

- The **Controller** manages app containers through the Docker API,
  writes the proxy configuration and reloads Nginx. The CLI talks to
  Docker directly only in `atlas init`, to create the network and the
  proxy.
- The **CLI** and the **dashboard** are both clients of the Controller's
  REST API. The browser never talks to the Controller or Docker; the
  dashboard holds the API token on the server side.
- **atlas-proxy** publishes apps on `127.0.0.1:8080` only.

## Supported platforms

| | Status |
|---|---|
| Linux amd64 (Ubuntu 24.04, Docker Engine 28.0.4 and 29.10.1, cgroup v2) | Tested in CI, including install, reboot and recovery in a VM |
| Linux arm64 | Binaries built; runtime not tested in CI |
| macOS amd64 / arm64 with Docker Desktop or Colima | Binaries built; used for development |
| Dashboard browsers | Chromium (Chrome, Edge, Brave) and Firefox. Safari is not supported over plain HTTP |

## Requirements

- Docker Engine 28.0 or newer on the same host. Access to the Docker
  socket is equivalent to root.
- Go at the version in `go.mod` to build from source.
- Node.js 24 LTS to build and run the dashboard (optional).
- `openssl` (or any tool) to create a random API token.

## Installation

Build from source:

```bash
git clone https://github.com/rizkyagungnurbaskoro/atlas.git
cd atlas
mkdir -p ~/.atlas/bin
go build -o ~/.atlas/bin/atlas ./cmd/atlas
go build -o ~/.atlas/bin/atlas-controller ./cmd/controller
```

`scripts/build.sh` instead cross-builds versioned binaries for Linux and
macOS (amd64 and arm64) into `dist/` with a `SHA256SUMS` file. See
[Installing Atlas](docs/install.md) for checksums, system service
setup, upgrades and uninstalling.

## Initial setup and authentication

The Controller refuses to start without an API token. Create one in a
file only you can read, and load it in every terminal you use:

```bash
mkdir -p ~/.config/atlas
(umask 077 && printf 'ATLAS_API_TOKEN=%s\n' "$(openssl rand -hex 32)" > ~/.config/atlas/controller.env)

set -a; . ~/.config/atlas/controller.env; set +a
export ATLAS_HOME="$HOME/.atlas"
export PATH="$HOME/.atlas/bin:$PATH"
```

Create the network and proxy, then start the Controller:

```bash
atlas init
atlas-controller      # leave it running; it listens on 127.0.0.1:9000
```

## Deploy your first application

```bash
cat > hello.json <<'EOF'
{
  "name": "hello",
  "image": "nginx:stable-alpine",
  "host_port": 8081,
  "container_port": 80,
  "memory_mb": 128,
  "cpus": 0.5
}
EOF
atlas apps deploy --file hello.json
```

The command streams each step and ends with
`URL: http://hello.localhost:8080`. Open it in a browser, or check it
with:

```bash
curl -s -o /dev/null -w '%{http_code}\n' -H 'Host: hello.localhost' http://127.0.0.1:8080/
```

The full walkthrough, including volumes, is in the
[quick start](docs/quickstart.md).

## Application lifecycle

```text
atlas apps list                     List applications
atlas apps inspect <name>           Inspect an application
atlas apps logs <name>              View application logs
atlas apps stop|start|restart <name>
atlas apps delete <name> --yes      Delete a stopped application
```

See the [CLI reference](docs/cli.md), the
[REST API reference](docs/api.md) and the
[deploy spec reference](docs/spec.md).

## Redeploy and rollback

```bash
atlas apps redeploy --file hello.json   # rolls back unless the new version becomes ready
atlas apps rollback hello --yes         # after an interrupted redeploy
```

A redeploy stops the current version, starts the new one and waits for
readiness. If the new version is not ready in time, Atlas removes it and
starts the previous container again. Rollback restores containers, not
volume data. Details:
[Redeploying and rolling back](docs/runtime.md#redeploying-and-rolling-back).

## Dashboard access

The dashboard is optional. Build it and create a password hash:

```bash
cd dashboard
npm ci && npm run build
npm run hash-password        # prompts for the password, prints a hash
```

Start it with the launcher, which only accepts a loopback address:

```bash
ATLAS_API_TOKEN=… ATLAS_DASHBOARD_PASSWORD_HASH='…' node scripts/start.mjs
```

Then open **`http://[::1]:3000`** in Chrome or Firefox, using the
brackets exactly as written. `localhost:3000` is refused on purpose. To
reach it from another computer, use an SSH tunnel. Configuration,
packaging and running it as a service are in the
[dashboard guide](docs/dashboard.md).

## Configuration

Both the Controller and the CLI read their configuration from environment variables. Leaving them unset keeps the defaults below. A set but invalid value is an error, never a silent fallback ([ADR-0006](docs/adr/0006-configuration.md)).

| Variable | Used by | Default | Notes |
|---|---|---|---|
| `ATLAS_API_TOKEN` | Controller, CLI | required by the Controller (the CLI sends no header when unset) | 32-512 characters; same value on both sides. Load it from a `0600` file, never commit it |
| `ATLAS_API_AUTH` | Controller | unset | Only `disabled`: run the Controller without authentication (not recommended); refused together with a token |
| `ATLAS_CONTROLLER_ADDR` | Controller | `127.0.0.1:9000` | Listen address; host must be `127.0.0.1`, `[::1]` or `localhost` |
| `ATLAS_CONTROLLER_URL` | CLI | `http://127.0.0.1:9000` | `http://host:port` on `127.0.0.1`, `[::1]` or `localhost`; no path, query or credentials |
| `ATLAS_BASE_DOMAIN` | Controller, CLI (deploy and redeploy URL) | `localhost` | Apps are routed at `<name>.<base>`; lowercase DNS name, not an IP, not `.invalid`. Same value on both sides; changing it needs a redeploy ([runtime.md](docs/runtime.md#application-reachability)) |
| `ATLAS_PROXY_ADDR` | CLI (`atlas init`, deploy and redeploy URL) | `127.0.0.1:8080` | Proxy host address; host must be `127.0.0.1`, `[::1]` or `localhost`. Init never moves an existing proxy ([Changing the proxy address](docs/runtime.md#changing-the-proxy-address)) |
| `ATLAS_HOME` | CLI (`atlas init`) | current directory | Holds `.atlas-local/nginx/default.conf`, which `atlas-proxy` bind-mounts; set it to a fixed directory |
| `DOCKER_HOST`, `DOCKER_CONTEXT` | Controller, CLI (`atlas init`) | the active Docker CLI context | Standard Docker client settings; a non-empty `DOCKER_CONTEXT` takes precedence over `DOCKER_HOST` |

Remote management is not supported over the network; use an SSH tunnel to the loopback-bound Controller (see [Remote management via SSH tunnel](docs/security.md#remote-management-via-ssh-tunnel)). For running the Controller under systemd, see [docs/runtime.md](docs/runtime.md#running-under-systemd).

## Security model

- **Loopback only.** The Controller, the dashboard and the app proxy
  bind to loopback and cannot be bound to a LAN or public address.
  Remote management goes through an SSH tunnel.
- **Required API token.** Every Controller request needs
  `Authorization: Bearer <token>`. The Controller also rejects browser
  requests and foreign `Host` headers, blocking CSRF and DNS rebinding.
- **Dashboard sessions.** Password login (scrypt), a host-only
  `__Host-` session cookie on `[::1]`, idle and absolute timeouts,
  same-origin checks and a CSRF token on every signed-in change. The
  API token never reaches the browser.
- **Cookie isolation.** Apps are published on `127.0.0.1` while the
  dashboard lives on `[::1]`, so apps never receive the session cookie.
- **Docker access is root.** Anyone who can run the Controller, or who
  holds the API token, can do everything the API allows.

To serve apps to other machines, put your own TLS-terminating reverse
proxy in front of `127.0.0.1:8080`
([how](docs/runtime.md#serving-apps-to-other-machines-first-release)).
The threat model and residual risks are in [security.md](docs/security.md).

## Known limitations

- **One host.** No clustering or multi-server scheduling.
- **No built-in HTTPS.** Atlas serves plain HTTP on loopback; bring
  your own TLS proxy to publish apps.
- **No isolation between apps** beyond Docker defaults: apps share one
  bridge network, and there are no disk quotas.
- **Redeploys have a short downtime**, and rollback does not restore
  volume data. There are no automatic volume backups.
- **One operator.** One dashboard password, no user accounts or roles;
  sessions are kept in memory and end on restart.
- **Safari is not supported** for the dashboard over plain HTTP.
- No WebSockets through the proxy, and `X-Forwarded-Proto` is always
  `http`.
- Runtime is tested in CI on Linux amd64 only.

The full list is in
[release readiness](docs/release-readiness.md#open-findings-release-blocker-backlog).

## Troubleshooting

| Symptom | What to check |
|---|---|
| `401` from the CLI | The CLI and the Controller must load the same `ATLAS_API_TOKEN`. |
| The Controller refuses to start | Read its last log line: a missing token or an invalid `ATLAS_*` value is reported by name. |
| An app URL answers `404` | The route is not synced yet, or the app is stopped. Run `atlas apps inspect <name>` and check `GET /proxy/status`. |
| The dashboard shows `421` | Open `http://[::1]:3000`, not `localhost:3000`. |
| The dashboard keeps returning to the login page | Safari does not keep the session over plain HTTP; use Chrome or Firefox. |
| `atlas init` refuses an existing proxy | See [Replacing an unlabeled proxy](docs/runtime.md). |

More: [runtime](docs/runtime.md), [dashboard troubleshooting](docs/dashboard.md#troubleshooting).

## Documentation

The [documentation index](docs/README.md) lists everything, including
the architecture decision records in [docs/adr](docs/adr).
The [promo page](https://atlas-selfhosted-paas.netlify.app) is static; its source is in [`website/`](website/index.html).

## Contributing

Contributions are welcome. Read [CONTRIBUTING.md](CONTRIBUTING.md)
first. Report security problems privately as described in
[SECURITY.md](SECURITY.md), never in a public issue.

```bash
go test ./...                 # unit tests, no Docker needed
cd dashboard && npm test      # dashboard unit tests
```

Integration tests run only against a disposable, marked Docker daemon;
see [docs/testing-integration.md](docs/testing-integration.md).

## License

Atlas is licensed under the [Apache License 2.0](LICENSE).
