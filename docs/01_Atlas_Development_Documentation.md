# 01 — Atlas Development Documentation
## Implementation Journal: Phases 3–8

> **Historical journal.** It records phases 3-8 and predates the MVP
> milestones. Its API and CLI sections are incomplete and partly out of
> date; use [api.md](api.md), [cli.md](cli.md) and the
> [documentation index](README.md).

**Project:** Atlas — Lightweight Self-Hosted PaaS  
**Repository:** `github.com/rizkyagungnurbaskoro/atlas`  
**Development directory:** `D:\Atlas`  
**Document date:** 12 November 2026  
**Primary environment:** Windows, Docker Desktop with WSL2, Go 1.27.3  
**Status:** Phases 3–8 functionally verified; Phase 8 Git commit not yet confirmed in this conversation  
**Companion document:** `00 Project Overview.md` (maintained separately)

> **Purpose:** Record what was actually implemented, tested, debugged, and learned during this development session. This is an engineering implementation log, not a replacement for the project's overall vision or architecture overview.

---

## 1. Executive Summary

Atlas progressed from a Go controller capable of listing Docker containers to a functional **single-host application management platform** with a REST API and CLI. During this session, Atlas gained:

- A first end-to-end application deployment through Docker SDK.
- Application lifecycle operations: **deploy, list, stop, start, restart, delete**.
- Ownership checks using Docker container labels.
- Structured error handling and automated, mock-based HTTP tests.
- Dynamic deployment from user-provided JSON specifications, with validation and resource limits.
- Duplicate-name protection and cleanup after failed container startup.
- Application log retrieval and inspection through REST and CLI.
- CLI commands for deploying applications from files and managing their lifecycle.

The current architecture remains deliberately small:

```mermaid
flowchart TD
    A[Atlas CLI / HTTP Client] -->|HTTP REST| B[Go Controller :9000]
    B --> C[AppManager interface]
    C --> D[Docker Manager]
    D -->|Moby Docker SDK| E[Docker Engine]
    E --> F[Atlas-managed containers]
```

**Scope boundary:** This is a development-stage, local-only, single-host PaaS. It is **not** yet a secure multi-user or production-hosting platform.

---

## 2. Starting Point and Technical Baseline

Phases 1–2 had already established the following before the work documented here:

| Component | Baseline |
|---|---|
| Operating system | Windows with Docker Desktop / WSL2 |
| Repository | `D:\Atlas`, Git branch `main` |
| Go module | `github.com/rizkyagungnurbaskoro/atlas` |
| Controller | Go `net/http`, bound to `127.0.0.1:9000` |
| Health endpoint | `GET /health` |
| Docker integration | Moby SDK client in `internal/docker/manager.go` |
| Application discovery | `GET /apps` filters `atlas.managed=true` |
| Initial CLI | `go run ./cmd/atlas apps list` |
| Diagnostic command | `go run ./cmd/dockercheck` |

The first repository commit mentioned in the project history was `49c5ad5`.

---

## 3. Phase-by-Phase Implementation Record

### Phase 3 — First Application Deployment

**Objective:** Deploy an Nginx container through Atlas rather than issuing a direct `docker run` command.

**Implemented:**

1. `Manager.DeployApp(ctx)` in `internal/docker/manager.go`.
2. `POST /deploy` in `cmd/controller/main.go`.
3. Docker configuration for a predefined application:

| Setting | Value |
|---|---|
| Name | `atlas-web` |
| Image | `nginx:alpine` |
| Host binding | `127.0.0.1:8081` |
| Container port | TCP `80` |
| Memory limit | 256 MiB |
| CPU limit | 0.5 CPU / `500000000` NanoCPUs |
| Ownership labels | `atlas.managed=true`, `atlas.app=atlas-web` |

**Verification:** `POST /deploy` returned a container ID; Docker listed the container; HTTP on port 8081 returned **200 OK**.

**Issues resolved:**

- Mixed `nat.PortMap` and `network.PortMap` types caused compilation errors; the installed Moby SDK expected the `network` types.
- Extra closing braces around `hostConfig` caused `expected ';', found ':='`.
- `container.HostConfig.Resources` needed to contain memory and CPU limits.
- A `404` on `/deploy` was resolved by registering the route in `newRouter()` and restarting the controller.
- An existing health test needed `newRouter(nil)` once `newRouter` accepted a Docker Manager argument.

**Outcome:** First verified deployment through **CLI/PowerShell → REST Controller → Docker SDK → Docker Engine → Nginx**.

### Phase 4 — Application Lifecycle Management

**Objective:** Manage an application after deployment.

**Methods introduced in Docker Manager:**

- `StopApp(ctx, id)`
- `StartApp(ctx, id)`
- `RestartApp(ctx, id)`
- `DeleteApp(ctx, id)`

**Endpoints:**

- `POST /apps/{id}/stop`
- `POST /apps/{id}/start`
- `POST /apps/{id}/restart`
- `DELETE /apps/{id}`

**Safety behavior:** Lifecycle methods inspect a container and verify `Config.Labels["atlas.managed"] == "true"` before acting. Deletion refuses running containers; callers must stop them first, and container removal uses `Force: false` in the user-facing deletion path.

**Verification:** Nginx could be stopped, started, and restarted without recreating the container; removal of a stopped `atlas-web` succeeded and the name disappeared from `docker ps -a`.

**Issues resolved:**

- `Close()` on the Docker SDK client is not the same as `StopApp()`; closing a client does not stop containers.
- The stop route was accidentally registered *inside* the deploy handler, leading to `404`; routes were reorganized as siblings inside `newRouter()`.
- `StartApp()` was accidentally pasted inside the HTTP handler; the manager method was moved back to `internal/docker/manager.go`.

**Outcome:** Full foundational container lifecycle through Atlas REST API.

### Phase 5 — Reliability and Testing

**Objective:** Reduce coupling, improve error semantics, and recover from failed deployments.

**5.1–5.3: Testability**

- Introduced an `AppManager` interface in the controller to decouple HTTP handlers from concrete Docker operations.
- Added `mockAppManager` to controller tests.
- Used table-driven tests to verify routing, JSON responses, operation selection, and container IDs for stop/start/restart/delete.
- Verified health and deployment handlers without creating real containers during unit tests.

**5.4: Error model**

- Added sentinel errors in `internal/docker/errors.go`:
  - `ErrNotFound`
  - `ErrUnmanaged`
  - `ErrConflict`
- Added `writeAppError` to translate manager errors into HTTP results:
  - `404` for missing applications;
  - `403` for unmanaged containers;
  - `409` for state/name conflicts;
  - `500` for unexpected failures.
- Used containerd `errdefs.IsNotFound()` to translate actual Docker inspection errors to `ErrNotFound`.
- Tested a nonexistent application against the real Docker Engine and confirmed **HTTP 404**.

**5.5: Safer deployment**

- Added a pre-deployment container-name check to prevent duplicates; second `POST /deploy` returned **409 Conflict**.
- Added cleanup after `ContainerCreate` succeeds but `ContainerStart` fails; cleanup targets the newly created container ID with its own bounded background context.
- Reproduced a real port conflict by temporarily occupying `127.0.0.1:8081` with an Nginx test container.
- An initially observed leftover `Created` container was caused by a running controller that had not loaded the newer code. After restarting the controller, its log reported **`(created container removed)`**, and `docker ps -a` showed no leftover `atlas-web`.

**Caveats:** Cleanup is best-effort if Docker becomes unavailable. The existence check is not atomic; Docker name uniqueness still handles concurrent name collisions. Ownership labels are a useful guard, **not authentication**.

### Phase 6 — Dynamic Multi-Application Deployment

**Objective:** Replace the one fixed Nginx specification with JSON-defined applications.

**Introduced files:**

- `internal/docker/spec.go` — `DeploySpec` request struct.
- `internal/docker/validation.go` — `DeploySpec.Validate()`.
- `internal/docker/validation_test.go` — 11 table-driven validation scenarios.

**Deployment specification:**

```json
{
  "name": "atlas-demo2",
  "image": "nginx:alpine",
  "host_port": 8082,
  "container_port": 80,
  "memory_mb": 256,
  "cpus": 0.5
}
```

**Validation policy:**

| Field | Rule |
|---|---|
| `name` | 1–40 characters; lowercase letters, digits, hyphens; must start with a letter |
| `image` | Non-empty with no whitespace (not yet complete OCI image-reference validation) |
| `host_port` | Nonzero `uint16` (1–65535) |
| `container_port` | Nonzero `uint16` (1–65535) |
| `memory_mb` | 64–4096 MiB |
| `cpus` | 0.1–4.0 |

**Docker Manager:** Added `DeployFromSpec(ctx, spec)` to preserve compatibility while transitioning away from the original `DeployApp()` method. It validates, checks existing names, builds port bindings and resource limits, creates the container, starts it, and cleans it up when startup fails.

**Controller:** Updated `POST /deploy` to decode a JSON object (1 MiB request-body limit), reject unknown fields and trailing JSON, validate the spec, then invoke `DeployFromSpec()`.

**Verification:**

- A prior test failed with HTTP `400` because it still posted an empty body; it was updated to send valid JSON.
- Dynamic deployment of `atlas-demo2` succeeded on port 8082, returning HTTP **200** at the application endpoint.
- `docker inspect` reported `268435456` memory bytes and `500000000` NanoCPUs for the 256 MiB / 0.5 CPU spec.
- Six invalid-request test scenarios passed: empty body, malformed JSON, missing name, invalid host port, unknown field, multiple JSON values.
- Deployed `atlas-demo3` on port 8083, separately stopped and started it, and verified `atlas-demo2` remained running and accessible.

**Outcome:** Multiple independently manageable applications with separate names, ports, and resource limits on one Docker host.

### Phase 7 — Application Observability

**Objective:** Inspect applications and retrieve logs without using `docker logs` or `docker inspect` directly.

**Docker package:**

- `internal/docker/logs.go` — `GetAppLogs(ctx, id)`; ownership check; last 100 lines with timestamps; capped raw input; Docker multiplexed stdout/stderr decoding using `stdcopy.StdCopy()` for non-TTY containers.
- `internal/docker/inspect.go` — `InspectApp(ctx, id)` returning `AppDetail` (`id`, `name`, `image`, `state`, `running`), with ownership checks.

**REST API:**

- `GET /apps/{id}/logs` returns `{"app":"...","logs":"..."}`.
- `GET /apps/{id}` returns application details.

**CLI:** Extended `cmd/atlas/main.go` with `apps inspect` and `apps logs` and a reusable `getJSON` HTTP helper.

**Verification:**

- Retrieved timestamped Nginx startup logs from `atlas-demo2` through both REST and CLI.
- Inspected `atlas-demo2` via REST and CLI; the result reported `nginx:alpine`, `running`, and `running: true`.
- Earlier Moby type error in inspection (`container.ContainerState` vs `string`) fixed with `string(c.State.Status)`.

**Important log limitation:** The current 1 MiB *raw stream* limit can cut a multiplexed Docker log frame, causing a decode error. This should be addressed when hardening log output handling.

### Phase 8 — CLI Deployment and Lifecycle Management

**Objective:** Manage applications from Atlas CLI without manually invoking PowerShell HTTP requests.

**New/updated files:**

- `cmd/atlas/deploy.go` — Reads a deployment JSON file (max 1 MiB), sends it to `POST /deploy`, prints the result.
- `cmd/atlas/lifecycle.go` — Shared REST helper for stop, start, restart, delete.
- `cmd/atlas/lifecycle_test.go` — Mock HTTP server tests for lifecycle methods and conflict behavior.
- `cmd/atlas/main.go` — Command dispatch and usage text.
- `examples/demo-app.json` — Example app definition.

**CLI operations verified:**

- `apps deploy --file examples/demo-app.json` deployed `atlas-demo4` on port 8084; HTTP **200**.
- `apps stop atlas-demo4` moved it to `exited`, without affecting other apps.
- `apps start atlas-demo4` restored HTTP **200**.
- `apps restart atlas-demo4` returned success; HTTP **200** afterward.
- `apps delete atlas-demo4 --yes` returned HTTP **409** while running; after a stop, deletion succeeded and `atlas-demo4` disappeared from the app list.
- Unit tests verified correct REST method/path for stop, start, restart, delete and reporting of HTTP 409.

**Status:** Functional and automated CLI lifecycle verification completed. **The Phase 8 Git commit was recommended but not confirmed by a subsequent screenshot in this conversation.**

---

## 4. Repository Structure (Relevant Files)

```text
D:\Atlas\
├── cmd\
│   ├── atlas\
│   │   ├── main.go              # CLI parsing, list, inspect, logs
│   │   ├── deploy.go            # CLI deployment from JSON file
│   │   ├── lifecycle.go         # CLI stop/start/restart/delete REST calls
│   │   └── lifecycle_test.go    # Mock HTTP lifecycle tests
│   ├── controller\
│   │   ├── main.go              # REST router, AppManager interface, handlers
│   │   └── main_test.go         # Mock Manager controller tests
│   └── dockercheck\
│       └── main.go              # Diagnostic Docker SDK connectivity tool
├── internal\
│   └── docker\
│       ├── manager.go           # Client setup, deployment, lifecycle, listing
│       ├── errors.go            # Domain sentinel errors
│       ├── spec.go              # DeploySpec type
│       ├── validation.go        # Deployment policy validation
│       ├── validation_test.go   # Spec validation tests
│       ├── logs.go              # Log retrieval and stream decoding
│       └── inspect.go           # Application inspection
└── examples\
    └── demo-app.json           # JSON deployment example
```

All files under `internal/docker` share the same Go package; no separate module or service was introduced.

---

## 5. REST API Reference

**Base URL (development):** `http://127.0.0.1:9000`

| Method | Path | Purpose | Success response |
|---|---|---|---|
| `GET` | `/health` | Controller health | `200`, `{ "status":"ok", "service":"atlas-controller" }` |
| `GET` | `/apps` | List Atlas-managed containers | `200`, array of apps |
| `POST` | `/deploy` | Deploy from JSON `DeploySpec` | `201`, app and container ID |
| `GET` | `/apps/{id}` | Inspect one managed app | `200`, `AppDetail` |
| `GET` | `/apps/{id}/logs` | Read recent application logs | `200`, app and logs |
| `POST` | `/apps/{id}/stop` | Stop a managed app | `200`, status `stopped` |
| `POST` | `/apps/{id}/start` | Start a managed app | `200`, status `running` |
| `POST` | `/apps/{id}/restart` | Restart a managed app | `200`, status `restarted` |
| `DELETE` | `/apps/{id}` | Delete a stopped managed app | `200`, status `deleted` |

`{id}` accepts a Docker container ID or name for the current implementation.

**Common error responses:**

| HTTP code | Typical cause |
|---|---|
| `400 Bad Request` | Malformed or invalid deployment JSON |
| `403 Forbidden` | Container lacks Atlas ownership label |
| `404 Not Found` | Docker reports container does not exist |
| `409 Conflict` | Existing name or invalid application state (e.g., delete while running) |
| `500 Internal Server Error` | Other Docker or internal failures |
| `503 Service Unavailable` | Manager unavailable in applicable controller handlers |

Example deployment from PowerShell:

```powershell
$body = @{
    name           = "atlas-demo5"
    image          = "nginx:alpine"
    host_port      = 8085
    container_port = 80
    memory_mb      = 256
    cpus           = 0.5
} | ConvertTo-Json

Invoke-RestMethod -Method POST `
    -Uri "http://127.0.0.1:9000/deploy" `
    -ContentType "application/json" `
    -Body $body
```

---

## 6. CLI Command Reference

Run from the repository root during development using `go run`:

```powershell
# List managed apps
go run ./cmd/atlas apps list

# Deploy configuration from a local JSON file
go run ./cmd/atlas apps deploy --file examples/demo-app.json

# Inspect and read logs
go run ./cmd/atlas apps inspect atlas-demo2
go run ./cmd/atlas apps logs atlas-demo2

# Manage lifecycle
go run ./cmd/atlas apps stop atlas-demo2
go run ./cmd/atlas apps start atlas-demo2
go run ./cmd/atlas apps restart atlas-demo2

# Remove only after stopping; --yes is mandatory in current CLI
go run ./cmd/atlas apps stop atlas-demo2
go run ./cmd/atlas apps delete atlas-demo2 --yes
```

**Notes:**

- CLI connects to the Controller over HTTP; it does not directly connect to Docker Engine.
- The development controller URL is currently hardcoded as `http://127.0.0.1:9000`.
- `--yes` is a CLI guard, not a server-side authorization mechanism.
- Name/ID is sent as a URL path component; errors from Controller are surfaced to CLI users.

---

## 7. Running Atlas Locally

From `D:\Atlas`:

**Terminal A — Controller**

```powershell
cd D:\Atlas
go run ./cmd/controller
```

Expected startup log:

```text
Atlas Controller listening on 127.0.0.1:9000
```

**Terminal B — Test and operate**

```powershell
Invoke-RestMethod http://127.0.0.1:9000/health
go run ./cmd/atlas apps list
go test ./...
```

**Docker connectivity diagnostic:**

```powershell
go run ./cmd/dockercheck
```

**Inspect Docker directly for troubleshooting:**

```powershell
docker ps -a --filter "label=atlas.managed=true"
docker inspect atlas-demo2 --format '{{.HostConfig.Memory}} {{.HostConfig.NanoCpus}}'
```

For a 256 MiB, 0.5 CPU app, expected resource settings are `268435456 500000000`.

**Process reminder:** Changes to Go source do **not** hot-reload the running Controller. Stop the old process with `Ctrl+C` and rerun `go run ./cmd/controller` after modifying server-side code.

---

## 8. Testing Strategy and Evidence

**Unit tests:**

- `cmd/controller/main_test.go` uses a mock satisfying `AppManager` to verify handler behavior without Docker.
- `internal/docker/validation_test.go` verifies valid/invalid `DeploySpec` scenarios.
- `cmd/atlas/lifecycle_test.go` uses `httptest.NewServer` to assert HTTP methods, paths, and error reporting.

**Commands used:**

```powershell
go test ./...
go test -v ./cmd/controller
go test -v ./internal/docker
go test -v ./cmd/atlas
```

**Integration/manual tests performed:**

- Docker container created and Nginx responded HTTP 200.
- Duplicate deployment returned 409.
- A nonexistent container's stop request returned 404.
- Port conflict triggered startup failure and, after restarting the updated Controller, cleanup removed the failed created container.
- Multi-app coexistence verified with ports 8081, 8082, 8083, and 8084 at different stages.
- Stopping one app did not stop another.
- CLI lifecycle operations completed, and deletion was refused while an app was running.
- Log retrieval and app inspection worked through REST and CLI.

**Important distinction:** Passing `go test ./...` proves the existing test suite passes; it does not prove all Docker failure paths are covered. Several behaviors were manually verified against the Engine, but automated Docker integration tests remain a future enhancement.

---

## 9. Debugging Lessons and Engineering Decisions

| Incident | Root cause / lesson | Fix / action |
|---|---|---|
| `nat.PortMap` cannot be used as `network.PortMap` | Moby SDK types and older examples were mixed | Use the SDK's matching `network` types |
| `expected ';', found ':='` | Misplaced braces / extra closing tokens | Repaired `HostConfig` syntax |
| `newRouter()` argument mismatch | Signature changed to accept Manager | Updated health test to `newRouter(nil)` |
| `POST /deploy` returned 404 | Route missing or Controller not restarted | Register route, restart Controller |
| Stop endpoint returned 404 | Route accidentally nested inside deploy handler | Register sibling routes in `newRouter()` |
| `StartApp()` produced syntax errors | Docker method pasted inside HTTP handler | Separate manager-layer and transport-layer code |
| `container.ContainerState` not assignable to `string` | Go named-type distinction | Explicit `string(...)` conversion |
| Dynamic deploy test returned 400 | Test posted no JSON body after API change | Use a valid `DeploySpec` JSON fixture |
| Request for demo2 attempted `atlas-web` | Old `DeployApp()` still called by handler | Add `DeployFromSpec()` to interface and call it |
| Failed deployment left `Created` container | Earlier Controller process still running old code | Restart Controller; re-test cleanup |
| `cmd/dockercheck/main.go` modified unexpectedly | Diagnostic file had Controller code pasted into it | Inspected Git diff; restored original utility |
| Logs initially appeared truncated in PowerShell | Object display shortened a long field | Display `$response.logs` directly |
| Docker log frames include binary headers | Non-TTY stdout/stderr multiplexing | Decode with `stdcopy.StdCopy()` |

**Architectural lessons:**

1. Keep **transport concerns** in the REST controller, **container operations** in the Docker package, and **user commands** in the CLI.
2. Use a small interface for controller testability; a mock Manager prevents destructive tests.
3. Convert infrastructure errors to **domain errors**, then map those to HTTP statuses.
4. Validate requests before Docker operations and preserve Docker's own conflict safeguards.
5. Treat cleanup, resource limits, and ownership verification as important safety measures, but not as replacements for authentication, isolation, or data persistence.
6. Commit known-good milestones and inspect uncommitted changes before discarding them.

---

## 10. Known Limitations and Technical Debt

These are explicitly **not** yet solved:

- **No authentication or authorization:** Controller is designed for localhost only. Never expose port 9000 to an untrusted network as-is.
- **Docker daemon privilege:** A process with Docker Engine access has powerful host capabilities. Label checking is an application-level convention, not a security boundary against an adversary with Docker access.
- **Local port binding:** App ports are bound to `127.0.0.1` and are not remotely accessible by default.
- **Images must already be local:** No automatic image pulling or registry authentication yet.
- **Image validation is basic:** Whitespace validation does not guarantee a valid/trusted image reference.
- **No persistent storage contract:** Deleting a container removes its writable filesystem. App data should not be treated as durable yet.
- **No scheduler/multi-host support:** Workloads run on the single local Docker Engine.
- **No reverse proxy, HTTPS, or host-based routing.**
- **No environment-variable/secret management** for deployments.
- **No health-based readiness policy** or automated application recovery.
- **No fully consistent error taxonomy for all Docker create/start/log failures.**
- **Log-output cap can truncate framed streams**, potentially causing decode errors.
- **Duplicate deployment protection is not an atomic distributed lock.**
- **CLI Controller URL remains hardcoded**, and deploy-file path tests have not yet been added.
- **Legacy `DeployApp()` still exists** alongside `DeployFromSpec()` pending eventual cleanup.
- **`atlas-demo` appeared exited with code 255** during verification; cause was not investigated. Do not assume a root cause from the exit code alone.

---

## 11. Git Checkpoints and Session Handoff

Known commit references observed in this conversation:

| Commit | Description |
|---|---|
| `49c5ad5` | Initial repository milestone (prior session) |
| `401a809` | `test: add lifecycle tests and structured API error handling` |
| `dd73b78` | `fix: prevent duplicate deployments and clean up failed containers` |
| `cdea3a9` | `feat: support dynamic multi-application deployments` |
| `8a530ba` | `feat: add application observability and CLI commands` |

**Phase 8:** `feat: add CLI deployment and lifecycle management` was recommended, but **commit confirmation was not shown** before this documentation request. Confirm with:

```powershell
git status
git log --oneline -5
```

If Phase 8 is still uncommitted, review and stage the relevant changes:

```powershell
git add cmd/atlas/main.go cmd/atlas/deploy.go cmd/atlas/lifecycle.go cmd/atlas/lifecycle_test.go examples/demo-app.json
git diff --cached --stat
git commit -m "feat: add CLI deployment and lifecycle management"
```

Do not create a duplicate commit if the changes are already committed.

---

## 12. Next Phase — Automatic Image Pulling (Planned)

**Phase 9: Image Availability and Registry Pulling** is the proposed next milestone, not yet implemented.

Suggested incremental plan:

1. Add a method to check whether an image is present locally.
2. Decide a controlled pull policy (e.g., only pull when missing; which registries/repositories are allowed).
3. Add a Docker SDK pull operation with error handling, bounded timeouts, and clear progress/error reporting.
4. Integrate image availability into `DeployFromSpec()` before container creation.
5. Add unit tests for local-image present, missing-image pull success, and pull failure.
6. Run an end-to-end test with an image not previously downloaded.

**Recommendation:** Before remote use, prioritize authentication and secure network transport as separate prerequisites. Automatic image pulling broadens the supply-chain surface and should not be treated as a substitute for image trust policy.

---

## 13. Quick Handoff for a New Chat

> Continue building **Atlas — Lightweight Self-Hosted PaaS** from this documentation and the existing `00 Project Overview.md`. The repository is at `D:\Atlas` with Go, Docker Desktop/WSL2, Moby Docker SDK, a Go REST Controller on `127.0.0.1:9000`, and a Go CLI. Phases 3–8 have been functionally implemented and verified: Docker deployment, lifecycle management, error handling, dynamic JSON deployments, logs/inspect, and CLI deployment/lifecycle commands. `go test ./...` passed at the end of Phase 8. Phase 7's last confirmed commit was `8a530ba`; verify whether Phase 8 was committed. Next planned milestone is **Phase 9 — automatic Docker image availability checking/pulling**. Guide development incrementally, preserve existing code, explain concepts, and avoid unnecessary technology.

---

**Documentation accuracy note:** This journal records evidence from commands, screenshots, and code exchanged in the conversation. It does not assert that the repository was independently inspected or that unshown steps/commits occurred.
