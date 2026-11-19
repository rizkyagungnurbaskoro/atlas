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

## Testing

Tests run in three tiers. CI (`.github/workflows/ci.yml`) runs only the
unit tier, with `DOCKER_HOST` pointed at a nonexistent socket.

| Tier | Needs | Files |
|---|---|---|
| Unit | nothing (no Docker) | `*_test.go` |
| Isolated integration | reachable Docker; creates only uniquely named test resources | `*_integration_test.go` using `requireIntegration` |
| Shared Atlas | reachable Docker with `atlas init` done; uses the real `atlas-proxy`, `atlas-network`, host port 8080 and `atlas.managed` containers | `*_integration_test.go` using `requireSharedAtlasEnv` |

```bash
# Unit (default, hermetic)
go test ./...
go test -race ./...

# Isolated integration
ATLAS_INTEGRATION_TEST=1 go test -count=1 -v -run 'Integration$' ./internal/docker/... ./cmd/atlas/...

# Shared Atlas (disposable Docker daemon only)
ATLAS_INTEGRATION_TEST=1 ATLAS_INTEGRATION_SHARED=1 \
ATLAS_PROXY_CONFIG=$PWD/infra/nginx/default.conf \
go test -count=1 -v -run 'Integration$' ./internal/docker/... ./cmd/atlas/...
```

| Variable | Effect |
|---|---|
| `ATLAS_INTEGRATION_TEST=1` | enables integration tests; Docker must then be reachable or they fail |
| `ATLAS_INTEGRATION_SHARED=1` | additionally enables shared-tier tests |
| `ATLAS_PROXY_CONFIG` | absolute path to the Nginx config; required by shared proxy tests |

Once enabled, missing prerequisites (unreachable Docker, uncached
`nginx:stable-alpine`, missing `atlas-proxy`, unset `ATLAS_PROXY_CONFIG`)
fail the test instead of skipping it.

> **Warning:** shared-tier tests deploy containers onto `atlas-network`
> and act on `atlas-proxy`. Run them only against a disposable Docker
> daemon, never one hosting real Atlas apps. Set these variables per
> command; do not export them in your shell profile.

## Documentation

Detailed planning and engineering notes are available in the `docs/` directory.

- [Project Overview](docs/00-project-overview.md)
- [Requirements](docs/01-requirements.md)
- [Architecture](docs/02-architecture.md)
- [Development Log](docs/03-development-log.md)
- [Technical Decisions](docs/04-technical-decisions.md)
- [Roadmap](docs/05-roadmap.md)

*Documentation links will become active as the corresponding files are created.*

## Project Goals

Atlas is intended as a practical learning project in backend engineering, cloud infrastructure, DevOps, and platform engineering.

The emphasis is on understanding system internals, implementing reliable functionality, and documenting engineering decisions throughout development.

## License

To be determined.