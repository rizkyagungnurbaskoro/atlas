---
name: atlas-test-engineering
description: Atlas test workflow — choose the right test tier, write table-driven Go tests with the existing mocks and httptest patterns, gate Docker/Nginx integration tests safely, inject failures (errors, cancellation, client disconnect, invalid Nginx config), run race detection, and define acceptance criteria with tiered verification commands. Use when adding or fixing tests, writing a regression test for an Atlas bug, testing Docker or Nginx behavior, verifying a change before review, or asked "how should we test X" in Atlas.
argument-hint: "[change, bug, or package to test]"
---

# Atlas test engineering

Target: $ARGUMENTS

See `references/test-inventory.md` for what exists today, which tests
touch Docker, and the fakes available to reuse.

## 1. Pick the tier

| Tier | Use for | Docker? | Location / naming |
|---|---|---|---|
| Pure unit | validation, Nginx generation, mount checks, arg parsing | No | `internal/docker/*_test.go`, `cmd/atlas/*_test.go` |
| Handler unit | routes, status codes, JSON, NDJSON events, proxy-sync triggers | No (mock `AppManager`) | `cmd/controller/*_test.go` |
| CLI unit | HTTP method/path, error output | No (`httptest.NewServer`) | `cmd/atlas/lifecycle_test.go` pattern |
| Workflow unit | `atlas init` ordering and failure handling | No (`mockInitializationManager`) | `cmd/atlas/init_test.go` |
| Integration (isolated) | real Engine behavior on test-owned resources | Yes, `requireIntegration` | `*_integration_test.go` |
| Integration (shared) | real `atlas-proxy`/`atlas-network`/port 8080/managed apps | Yes, `requireSharedAtlasEnv` | `*_integration_test.go` |

Default to the lowest tier that can observe the behavior. Docker-only
behavior (labels on real containers, cleanup after create, network
attach, `nginx -t` in `atlas-proxy`) needs integration.

## 2. Table-driven unit tests

Follow `validation_test.go` / `proxy_validate_unit_test.go`:

```go
tests := []struct {
    name    string
    modify  func(*DeploySpec) // mutate a known-valid base
    wantErr string            // substring; "" means success
}{
    {name: "valid"},
    {name: "uppercase name", modify: func(s *DeploySpec) { s.Name = "Bad" }, wantErr: "name"},
}
for _, tt := range tests {
    t.Run(tt.name, func(t *testing.T) {
        spec := validSpec
        if tt.modify != nil { tt.modify(&spec) }
        err := spec.Validate()
        // assert wantErr / nil
    })
}
```

Rules: start from a valid base and change one thing per case; assert
error *class* (`errors.Is`) or a stable substring, not full messages;
use `t.TempDir()` for files and `t.Setenv` for `ATLAS_HOME`/`DOCKER_*`
(not with `t.Parallel`); name cases by behavior.

For handlers: `newRouter(&mockAppManager{err: atlasdocker.ErrConflict})`,
`httptest.NewRequest` + `NewRecorder`, then assert status, JSON body,
`mock.lastOperation`/`lastID`, and whether proxy sync ran.

## 3. Failure injection catalog

| Failure | How to inject (no Docker) | Assert |
|---|---|---|
| Domain errors (NotFound/Unmanaged/Conflict/Image*) | `mockAppManager.err` | status 404/403/409/422/502; NDJSON `type:"error"` message |
| Wrapped errors | `fmt.Errorf("x: %w", ErrConflict)` | mapping still works (`errors.Is`) |
| Step N of init fails | `mockInitializationManager.errors["create"]` | later steps not called (`calls` slice); error surfaced |
| Proxy sync fails after deploy | mock implementing `ProxySyncManager` returning error | deploy still reports success; warning path taken |
| Deadline applied | probe mock records `ctx.Deadline()` (`deadlineProbeManager`) | handler bounds the request ctx |
| Request cancel | probe mock waits on `<-ctx.Done()` (`cancellationProbeManager`) | cancellation reaches the manager |
| Timeout error message | mock returns `context.DeadlineExceeded` | NDJSON error "Deployment timed out" |
| Client disconnect mid-stream | cancel the client ctx (`TestDeployStreamClientDisconnect`) | manager sees cancel; handler exits |
| Stream write failure | `ResponseWriter`+`Flusher` whose `Write` fails after N bytes | `emit` stops, ctx canceled, no panic |
| Bad request body | oversize (>1 MiB), unknown field, two JSON objects | 400 before manager is called |
| Hostile names/hostnames | `../x`, `a;b`, uppercase, 41+ chars | rejected by `Validate` / generator; never reaches Nginx text |
| Controller down / 5xx | `httptest.NewServer` returning 500 or closed server | CLI returns error, non-zero exit path |
| Readiness never ready | stub `checkReady` returning false/error | bounded wait, clear error |

Integration-level injection (gated): port conflict on start → created
container removed; cancel via reporter after "Container created"
(`TestDeployCanceledAfterCreateIntegration`); invalid candidate config →
`ValidateStagedProxyConfig` fails and active config unchanged.

## 4. Docker and Nginx integration tests — safety rules

Helpers: `internal/docker/integration_helpers_test.go`,
`cmd/atlas/integration_helpers_test.go`; the daemon guard is
`internal/testenv` (`ATLAS_TEST_DOCKER_HOST` unix socket, engine label
`atlas.test.disposable=true`, Docker Desktop always refused,
`ATLAS_TEST_DAEMON_ID` pin; refusals say `refusing`). Run integration
tests only via `scripts/integration-test.sh` (contract, exit codes and
local setup: `docs/testing-integration.md`). Every integration test must:

- [ ] Live in `*_integration_test.go`, be named `Test…Integration` (so `-run 'Integration$'` selects it), and call exactly one gate as its **first statement**:
  - `requireIntegration(t)` — `ATLAS_INTEGRATION_TEST=1`; only for tests that touch nothing but their own uniquely named resources
  - `requireSharedAtlasEnv(t)` — also `ATLAS_INTEGRATION_SHARED=1`; anything reading/acting on `atlas-proxy`, `atlas-network`, port 8080, or `atlas.managed` containers (disposable daemon only)
- [ ] Get the manager via `requireDocker(t)` (pings; **fails**, never skips, if Docker is unreachable; registers `Close` first so it runs after other cleanups)
- [ ] Fail, not skip, on missing prerequisites: `requireEnv(t, envProxyConfig)`, `requireCachedImage(t, m, ref)`, missing `atlas-proxy` → `t.Fatal("… (run: atlas init)")`
- [ ] Use per-run unique names for every resource (`uniqueName(t, base)` in new tests; the manager tests use equivalent `UnixNano` suffixes). Isolated-tier tests also **refuse to run** if a name already exists, and treat a non-NotFound inspect error as fatal
- [ ] Never target production names `atlas-proxy`/`atlas-network` for mutation in the isolated tier; use `proxyOptions` overrides
- [ ] Register cleanup with `t.Cleanup` using a fresh `context.WithTimeout(context.Background(), …)`, removing only by ID or generated unique name — never shared names or label filters
- [ ] Bind host ports on `127.0.0.1`; use `freeHostPort(t)` (or `HostPort: "0"` for proxy options), never fixed ports
- [ ] Bound the whole test with a context timeout
- [ ] Not call `t.Parallel()` (the guard uses `t.Setenv`); create files to bind-mount under `t.TempDir()` (the script points `TMPDIR` at a daemon-visible path)
- [ ] Leave nothing behind: the script fails (exit 4) on any new container/network/volume except the IDs `atlas init` created, and fails (exit 1) on unexpected SKIP or zero PASS

CI runs a gating audit, a grep heuristic, not proof: (1) no test file
outside `*_integration_test.go` may call `NewManager(`, `NewClient(`
or `requireDocker(`; (2) every `*_integration_test.go` must call a gate.
It cannot see indirect Docker access (for example a unit test reaching
`initAtlas()` or `exec.Command("docker", …)`). The real backstop is CI's
`DOCKER_HOST` pointing at a nonexistent socket: a test that needs Docker
fails loudly there instead of passing.

Nginx: test generation as pure unit tests (route sorting, empty routes,
invalid route rejection); test `nginx -t` acceptance only through the
gated proxy validate/apply path.

## 5. Concurrency testing

- Run `go test -race` on any package where goroutines, `proxySyncer`,
  streaming, or shared mocks are involved.
- Existing mocks are **not** goroutine-safe; add a `sync.Mutex` to a copy
  or the mock before calling the router from multiple goroutines.
- Concurrent-request test shape: N goroutines + `sync.WaitGroup` hitting
  the router; assert final state and that sync calls were serialized
  (track max in-flight with an atomic counter).
- Repeat flaky-prone tests: `go test -race -count=20 -run TestX ./pkg`.
- Never use `time.Sleep` for synchronization; use channels or `ctx`.

## 6. Regression tests for bugs

1. Write the failing test first, named for the behavior
   (`TestDeleteRefusesUnmanagedContainer`), at the lowest tier that reproduces it.
2. Run it and capture the failure output.
3. Fix; run it again and show it passing.
4. Add a one-line comment linking the bug/issue if one exists.

## 7. Verification tiers

| Tier | Commands | When |
|---|---|---|
| Fast | `gofmt -l ./cmd ./internal` (empty) · `go vet ./...` · `go test ./...` · `go build ./...` | every change |
| Race | `go test -race ./...` | concurrency, streaming, mocks, handlers |
| Targeted | `go test -count=1 -run 'TestName' -v ./pkg` | while iterating; `-count=1` bypasses cache |
| Hermetic proof | `DOCKER_HOST=unix:///tmp/atlas-nope.sock go test -count=1 ./...` | as CI does; unit tier must not need Docker |
| Integration (isolated) | `ATLAS_TEST_DOCKER_HOST=unix://… scripts/integration-test.sh isolated` | Docker/Nginx behavior changed; **marked disposable daemon only**; shared tests SKIP |
| Integration (shared + isolated) | `ATLAS_TEST_DOCKER_HOST=unix://… scripts/integration-test.sh all` | script runs `atlas init` and sets `ATLAS_INTEGRATION_SHARED=1`, `ATLAS_PROXY_CONFIG=$ATLAS_HOME/.atlas-local/nginx/default.conf`, `ATLAS_TEST_DAEMON_ID`; CI runs this in `.github/workflows/integration.yml` |
| Coverage (optional) | `go test -coverprofile=cover.out ./... && go tool cover -func=cover.out` | assessing gaps; keep `cover.out` out of Git |

Report each command with its real result. A skipped integration test is
"not run", not "passed" — check `-v` output for `SKIP`.

## 8. Acceptance criteria template

```
Given <state, e.g. running managed app "demo">
When  <action, e.g. DELETE /apps/demo while running>
Then  <observable: status 409, body {"error": …}, container still exists,
       proxy sync not triggered>
Verified by: <test name> at tier <unit|integration>
```

Done when: every criterion maps to a named test, all fast-tier commands
pass, race tier passes if applicable, integration tier was run or is
explicitly listed as not run with reason.
