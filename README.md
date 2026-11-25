# Atlas

**A lightweight, self-hosted Platform as a Service built with Go.**

Atlas is a personal infrastructure engineering project focused on exploring how developer platforms deploy, operate, and manage containerized applications.

Inspired by Heroku, Railway, and Render, the project aims to create a simplified deployment platform using Go, Python, Docker, and modern infrastructure tooling.

> **Status:** Planning — initial development has not started.

## Why Atlas?

Most of my previous software projects focused on building applications. Atlas explores the infrastructure behind them.

The objective is to understand how deployment platforms work internally, while creating a reusable tool for hosting and managing future personal projects.

## Planned Features

- Go-based deployment CLI.
- Docker container lifecycle management.
- Application deployment and status inspection.
- Container log retrieval.
- Python application deployment examples.
- Automated integration testing.
- Health checks and deployment recovery in later releases.
- Infrastructure monitoring and CI/CD integration in later releases.

## Proposed Tech Stack

**Core:** Go, Python, Docker, REST APIs  
**Development Environment:** Windows, WSL2, macOS  
**Tooling:** Git, GitHub Actions  
**Future Exploration:** Tailscale, Prometheus, Grafana, Infrastructure as Code

## Proposed Workflow

```text
Developer
    |
    v
Atlas CLI (Go)
    |
    v
Deployment Controller (Go)
    |
    v
Docker Engine
    |
    v
Containerized Application
```

## Project Roadmap

- [ ] Phase 1 — Go CLI and Docker integration
- [ ] Phase 2 — Application deployment and lifecycle management
- [ ] Phase 3 — Python integration tests and failure handling
- [ ] Phase 4 — Health checks and deployment reliability
- [ ] Phase 5 — CI/CD and observability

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

## Security

The Controller listens on loopback only (`127.0.0.1:9000` by default). It rejects requests with non-local `Host` headers, browser `Origin`/`Sec-Fetch-Site` headers, or non-JSON request bodies to block CSRF and DNS rebinding.
These checks are not authentication.

To require authentication, set the same `ATLAS_API_TOKEN` (32-512 characters, for example `openssl rand -hex 32`) for the Controller and the `atlas` CLI. Every request must then send `Authorization: Bearer <token>`, otherwise the Controller answers `401`. If `ATLAS_API_TOKEN` is unset, authentication is disabled and the Controller logs a warning at startup. See [docs/security.md](docs/security.md) for the threat model and residual risks.

### Configuration

Both the Controller and the CLI read their configuration from environment variables. Leaving them unset keeps the defaults below. A set but invalid value is an error, never a silent fallback ([ADR-0006](docs/adr/0006-configuration.md)).

| Variable | Used by | Default | Notes |
|---|---|---|---|
| `ATLAS_API_TOKEN` | Controller, CLI | unset (authentication disabled, warning logged) | 32-512 characters; same value on both sides. Load it from a `0600` file, never commit it |
| `ATLAS_CONTROLLER_ADDR` | Controller | `127.0.0.1:9000` | Listen address; host must be `127.0.0.1`, `[::1]` or `localhost` |
| `ATLAS_CONTROLLER_URL` | CLI | `http://127.0.0.1:9000` | `http://host:port` on `127.0.0.1`, `[::1]` or `localhost`; no path, query or credentials |
| `ATLAS_BASE_DOMAIN` | Controller, CLI | `localhost` | Apps are routed at `<name>.<base>`; lowercase DNS name, not an IP, not `.invalid`. Same value on both sides; changing it needs a redeploy ([runtime.md](docs/runtime.md#application-reachability)) |
| `ATLAS_PROXY_ADDR` | CLI (`atlas init`, deploy URL) | `127.0.0.1:8080` | Proxy host address; host must be `127.0.0.1`, `[::1]` or `localhost`. Init never moves an existing proxy ([Changing the proxy address](docs/runtime.md#changing-the-proxy-address)) |
| `ATLAS_HOME` | CLI (`atlas init`) | current directory | Holds `.atlas-local/nginx/default.conf`, which `atlas-proxy` bind-mounts; set it to a fixed directory |
| `DOCKER_HOST` | Controller, CLI (`atlas init`) | Docker's default socket | Standard Docker client setting; an explicit `DOCKER_CONTEXT` takes precedence |

Remote management is not supported over the network; use an SSH tunnel to the loopback-bound Controller (see [Remote management via SSH tunnel](docs/security.md#remote-management-via-ssh-tunnel)). For running the Controller under systemd, see [docs/runtime.md](docs/runtime.md#running-under-systemd).

Apps can only mount named volumes they own (labels `atlas.managed=true` and `atlas.app=<app>`). Volumes from other apps, or created before M2 without these labels, are rejected with `409`. See [docs/volumes.md](docs/volumes.md) for the ownership model and the manual migration steps.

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
version was not restored. Every other command exits 0 or 1.

## Documentation

Detailed planning and engineering notes are available in the `docs/` directory.

- [Project Overview](docs/00-project-overview.md)
- [Requirements](docs/01-requirements.md)
- [Architecture](docs/02-architecture.md)
- [Development Log](docs/03-development-log.md)
- [Technical Decisions](docs/04-technical-decisions.md)
- [Roadmap](docs/05-roadmap.md)
- [Runtime behavior after restarts](docs/runtime.md) (restart policy, log rotation, upgrade steps; [ADR-0002](docs/adr/0002-reboot-safe-runtime.md))
- [Proxy reconciliation](docs/reconciliation.md) (desired vs observed routes, `GET /proxy/status`, skipped containers; [ADR-0004](docs/adr/0004-proxy-reconciliation.md))
- [Application readiness](docs/runtime.md#application-readiness) (`readiness` spec field, statuses and reasons; [ADR-0008](docs/adr/0008-readiness.md))
- [Installing Atlas](docs/install.md) (build, checksums, install, upgrade, uninstall; [ADR-0010](docs/adr/0010-packaging.md))
- [Redeploying and rolling back](docs/runtime.md#redeploying-and-rolling-back) (`atlas apps redeploy`, `atlas apps rollback`, success conditions, data rules, recovery; [ADR-0009](docs/adr/0009-redeploy-rollback.md))

*Documentation links will become active as the corresponding files are created.*

## Project Goals

Atlas is intended as a practical learning project in backend engineering, cloud infrastructure, DevOps, and platform engineering.

The emphasis is on understanding system internals, implementing reliable functionality, and documenting engineering decisions throughout development.

## License

To be determined.