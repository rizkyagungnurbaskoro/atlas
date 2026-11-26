# Atlas

**A lightweight, self-hosted Platform as a Service built with Go, Docker
Engine and Nginx.**

Atlas deploys containerized applications on a single host from a small
JSON spec. The `atlas` CLI talks to a REST Controller on loopback, the
Controller manages containers through the Docker Engine API, and an
Nginx reverse proxy (`atlas-proxy`) routes `http://<name>.localhost:8080`
to each app. Atlas keeps no database: Docker labels are its source of
truth.

```text
atlas CLI  ->  Controller (REST, 127.0.0.1:9000)  ->  Docker Engine
                                                          |
browser    ->  atlas-proxy (Nginx, 127.0.0.1:8080)  ->  app containers
```

> **Status: MVP, unreleased.** There are no official binaries or
> releases; build from source. The CLI, REST API and spec format may
> still change. Atlas is a portfolio and learning project, not yet
> hardened for production.

## Features

- **Infrastructure setup:** `atlas init` creates the `atlas-network`
  bridge network and the `atlas-proxy` Nginx container, idempotently.
- **App lifecycle:** deploy, list, inspect, logs, stop, start, restart and
  delete, from the CLI or the REST API.
- **Deploy specs:** validated JSON with image, ports, memory and CPU
  limits, environment and named volumes; missing images are pulled.
  Deploy progress is streamed as NDJSON.
- **Hostname routing:** each app is routed at `<name>.<base domain>`. The
  base domain and the proxy address are configurable, loopback only.
- **Proxy reconciliation:** routes follow the running apps at startup,
  every 30 seconds and after every change. Each new configuration is
  checked with `nginx -t` and the previous one is restored on failure.
  `GET /proxy/status` reports the result.
- **Reboot-safe runtime:** `unless-stopped` restart policy, rotated logs,
  and Nginx upstreams resolved at request time.
- **Readiness:** after deploy, start and restart, a bounded, read-only
  check reports whether the app actually serves HTTP.
- **Redeploy with automatic rollback:** the previous container is kept
  (stopped) until the new one passes its readiness check, and is
  restored if it does not. Expect a short downtime while the old version
  is stopped and the new one starts. If a redeploy is interrupted (for
  example the controller is killed), `atlas apps rollback <name> --yes`
  restores the previous container by hand. Rollback restores containers,
  not volume data.
- **Safety:** per-app operation lock, deploy identity so cleanup only
  touches what Atlas created, volume ownership by app, graceful
  Controller shutdown.
- **Security:** loopback-only Controller and proxy, protection against
  browser CSRF and DNS rebinding, required API token.
- **Packaging:** reproducible cross-build script with checksums, and
  `atlas version`.

## Quick start

Follow [docs/quickstart.md](docs/quickstart.md) to build Atlas, create
an API token, run `atlas init`, start the Controller and deploy,
redeploy, roll back and delete an app on one machine, all on loopback.

## Documentation

The [documentation index](docs/README.md) lists everything. Most used:

- [Quick start](docs/quickstart.md) and [Installing Atlas](docs/install.md)
  (build, checksums, install, upgrade, uninstall;
  [ADR-0010](docs/adr/0010-packaging.md))
- [CLI reference](docs/cli.md), [REST API reference](docs/api.md),
  [Deploy spec reference](docs/spec.md)
- [Runtime behavior after restarts](docs/runtime.md) (restart policy, log
  rotation, upgrade steps; [ADR-0002](docs/adr/0002-reboot-safe-runtime.md))
- [Application readiness](docs/runtime.md#application-readiness)
  ([ADR-0008](docs/adr/0008-readiness.md)) and
  [Redeploying and rolling back](docs/runtime.md#redeploying-and-rolling-back)
  ([ADR-0009](docs/adr/0009-redeploy-rollback.md))
- [Proxy reconciliation](docs/reconciliation.md)
  ([ADR-0004](docs/adr/0004-proxy-reconciliation.md))
- [Volume ownership](docs/volumes.md) and [Security](docs/security.md)
- [Web dashboard](docs/dashboard.md) ([ADR-0012](docs/adr/0012-web-dashboard.md))
- [Project overview](docs/00-project-overview.md) (original planning
  document, partly out of date)

## Install

There are no official published binaries yet. Build from source with
`scripts/build.sh` (reproducible cross-build into `dist/` with
`SHA256SUMS`) or `go build`. Then follow
[docs/install.md](docs/install.md) for installing, first run, upgrade
and uninstall. Check which build you run with:

```bash
atlas version
atlas-controller --version
```

## CLI commands

```text
atlas init                          Initialize Atlas infrastructure
atlas apps list                     List applications
atlas apps inspect <name>           Inspect an application
atlas apps logs <name>              View application logs
atlas apps deploy --file <path>     Deploy an application
atlas apps redeploy --file <path>   Replace an application, rolling back unless it becomes ready
atlas apps rollback <name> --yes    Restore the previous version after an incomplete redeploy
atlas apps stop <name>              Stop an application
atlas apps start <name>             Start an application
atlas apps restart <name>           Restart an application
atlas apps delete <name> --yes      Delete a stopped application
atlas version                       Print the Atlas version (also: atlas --version)
```

`atlas apps redeploy` exits 0 on success, 1 when it failed and nothing
changed or the previous version was restored, and 2 when the previous
version was not restored or the outcome is unknown. Every other command
exits 0 or 1. See [docs/cli.md](docs/cli.md).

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

## Security

The Controller listens on loopback only (`127.0.0.1:9000` by default), and `atlas-proxy` publishes apps on loopback only (`127.0.0.1:8080` by default). Neither can be bound to a LAN or public address. The Controller rejects requests with non-local `Host` headers, browser `Origin`/`Sec-Fetch-Site` headers, or non-JSON request bodies to block CSRF and DNS rebinding.
These checks are not authentication. To serve apps to other machines, run your own TLS-terminating reverse proxy on the host in front of `127.0.0.1:8080` and open only ports 80 and 443 ([Serving apps to other machines](docs/runtime.md#serving-apps-to-other-machines-first-release)).

API authentication is required: set the same `ATLAS_API_TOKEN` (32-512 characters, for example `openssl rand -hex 32`) for the Controller and the `atlas` CLI. Every request must send `Authorization: Bearer <token>`, otherwise the Controller answers `401`. Without a token the Controller refuses to start, unless `ATLAS_API_AUTH=disabled` is set explicitly; it then runs without authentication and logs a warning at startup. Never use that opt-out on a machine with other users or untrusted containers. Access to the Docker socket is equivalent to root; never expose it. See [docs/security.md](docs/security.md) for the threat model and residual risks.

Apps can only mount named volumes they own (labels `atlas.managed=true` and `atlas.app=<app>`). Volumes from other apps, or created before M2 without these labels, are rejected with `409`. See [docs/volumes.md](docs/volumes.md) for the ownership model and the manual migration steps.

## Testing

Tests run in three tiers. CI runs the unit tier in `.github/workflows/ci.yml`,
with `DOCKER_HOST` pointed at a nonexistent socket. It runs both
integration tiers in `.github/workflows/integration.yml`, on the
runner's throwaway daemon.

| Tier | Needs | Files |
|---|---|---|
| Unit | nothing (no Docker) | `*_test.go` |
| Isolated integration | disposable, marked daemon; creates only uniquely named test resources | `*_integration_test.go` using `requireIntegration` |
| Shared Atlas | disposable, marked daemon after `atlas init`; uses `atlas-proxy`, `atlas-network`, host port 8080 and `atlas.managed` containers | `*_integration_test.go` using `requireSharedAtlasEnv` |

```bash
# Unit (default, hermetic)
go test ./...
go test -race ./...

# Integration (isolated, shared, or all): disposable daemon only
ATLAS_TEST_DOCKER_HOST=unix:///path/to/disposable/docker.sock \
scripts/integration-test.sh all
```

Integration tests run only against a daemon reached through
`ATLAS_TEST_DOCKER_HOST` (a `unix://` socket). That daemon must carry the
engine label `atlas.test.disposable=true`. Docker Desktop is always
refused. Run the tests through `scripts/integration-test.sh`. It
verifies the daemon, requires a clean namespace, runs `atlas init` for
the shared tier, sets the variables below, and checks for vacuous runs
and leaked resources. See
[docs/testing-integration.md](docs/testing-integration.md) for local
VM/Colima setup and troubleshooting.

| Variable | Effect |
|---|---|
| `ATLAS_TEST_DOCKER_HOST` | required `unix://` socket of the disposable daemon |
| `ATLAS_INTEGRATION_TEST=1` | enables integration tests (set by the script) |
| `ATLAS_INTEGRATION_SHARED=1` | additionally enables shared-tier tests (set by the script) |
| `ATLAS_PROXY_CONFIG` | the config `atlas init` bind-mounts into `atlas-proxy`: `$ATLAS_HOME/.atlas-local/nginx/default.conf` (not `infra/nginx/default.conf`) |
| `ATLAS_TEST_DAEMON_ID` | daemon ID pinned by the script for the shared tier |
| `ATLAS_TEST_TMP_ROOT` | optional existing directory, shared with the daemon, for the run's temp files (default `$TMPDIR`) |

Once enabled, a refused daemon or a missing prerequisite fails the
test; it does not skip. Never export these variables in your shell
profile.

## License

To be determined by the owner. Until a licence is chosen, no rights are
granted beyond viewing. The options under consideration are in
[docs/proposals/license-and-distribution.md](docs/proposals/license-and-distribution.md).
