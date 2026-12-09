# Atlas documentation

Atlas is an unreleased MVP. These documents describe the code on this
branch; where a document and the code disagree, the code is right and
the document is a bug.

## Getting started

- [Quick start](quickstart.md): build, `atlas init`, start the
  Controller, deploy, redeploy, roll back and delete an app on one
  machine, loopback only.
- [Installing Atlas](install.md): build from source, checksums, install,
  first run as a service user, upgrade and uninstall.

## Reference

- [CLI](cli.md): every `atlas` command, its environment, output, exit
  codes and timeouts, plus the `atlas-controller` binary.
- [REST API](api.md): request checks, routes, JSON shapes, error
  messages and the NDJSON deploy and redeploy streams.
- [Deploy spec](spec.md): every field, its validation rules and limits,
  volumes and readiness.

## Operations

- [Runtime behavior](runtime.md): restart policy, log rotation, routing
  when an app is down, base domain and proxy address, readiness,
  redeploy and rollback, upgrading, stopping the Controller, systemd.
- [Proxy reconciliation](reconciliation.md): how routes follow running
  apps, `GET /proxy/status`, skipped containers.
- [Volume ownership](volumes.md): which volumes an app may mount, their
  lifecycle and manual migration.
- [Security](security.md): threat model, request checks, API token,
  loopback-only addresses, SSH tunnels, residual risks.
- [Dashboard](dashboard.md): build, password hash, configuration,
  systemd unit, SSH tunnel, browser support and troubleshooting.

## Development

- [Engineering standards](engineering.md): principles, workflow, checks,
  Go conventions and test tiers. New ADRs start from
  [`adr/TEMPLATE.md`](adr/TEMPLATE.md).
- [Integration testing](testing-integration.md): the disposable Docker
  daemon contract and `scripts/integration-test.sh`.
- [macOS development setup](02-macos-development-setup.md): historical,
  see the note below.
- [MVP progress](mvp-progress.md): milestone tracker.

## Decisions

Architecture decision records in [`adr/`](adr):

| ADR | Decision | Status |
|---|---|---|
| [0001](adr/0001-disposable-integration-daemon.md) | Run integration tests only against a marked, disposable Docker daemon | Proposed |
| [0002](adr/0002-reboot-safe-runtime.md) | Restart Atlas containers with `unless-stopped` and resolve Nginx upstreams at request time | Proposed |
| [0003](adr/0003-deployment-identity.md) | Give every deploy a recorded identity and clean up only what it owns | Proposed |
| [0004](adr/0004-proxy-reconciliation.md) | Reconcile Nginx routes from Docker labels at startup, periodically and after lifecycle changes | Proposed |
| [0005](adr/0005-graceful-shutdown.md) | Drain the Controller on `SIGTERM` for a bounded time, then force-close | Proposed |
| [0006](adr/0006-configuration.md) | Configure the Controller address and CLI URL by environment, loopback-only | Proposed |
| [0007](adr/0007-app-reachability.md) | Configure the application base domain and proxy address, loopback-only | Proposed |
| [0008](adr/0008-readiness.md) | Report bounded, read-only application readiness after start | Proposed |
| [0009](adr/0009-redeploy-rollback.md) | Redeploy by recreate-with-rollback, gated on readiness | Accepted |
| [0010](adr/0010-packaging.md) | Version metadata, a reproducible build script and build-only CI artifacts | Proposed |
| [0011](adr/0011-single-controller-lock.md) | One controller per host, enforced with a flock(2) lock file | Proposed |
| [0012](adr/0012-web-dashboard.md) | Web dashboard as a server-side backend (BFF) for the loopback Controller | Proposed |
| [0013](adr/0013-proxy-upload-limit.md) | Fixed 12 MiB request body limit for application server blocks | Accepted |

The status is the one recorded in each ADR. "Proposed" ADRs are
implemented on this branch but still await the owner's acceptance.

## Older documents

These predate the MVP milestones and are kept for history. Do not follow
them for a current install:

- [00-project-overview.md](00-project-overview.md): the original
  planning document. Its status ("Planning"), Python plans and roadmap
  are out of date.
- [01_Atlas_Development_Documentation.md](01_Atlas_Development_Documentation.md):
  an implementation journal for phases 3-8 on Windows. Its API and CLI
  sections lack everything added since (request checks, API token,
  streaming, redeploy, rollback, proxy status, readiness); use
  [api.md](api.md) and [cli.md](cli.md).
- [02-macos-development-setup.md](02-macos-development-setup.md): it
  creates `atlas-network` and `atlas-proxy` by hand. A proxy created
  that way lacks the `atlas.proxy=true` label, so `atlas init` and the
  Controller refuse to use it. Use `atlas init` as in the
  [quick start](quickstart.md).
