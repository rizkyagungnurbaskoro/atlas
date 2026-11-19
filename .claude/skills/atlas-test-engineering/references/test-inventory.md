# Atlas test inventory (verified 2026-11-19 — refresh with the commands below)

```bash
grep -rn "^func Test\|^func Benchmark" cmd internal
grep -rLn "ATLAS_INTEGRATION_TEST" $(grep -rl "NewManager()" --include='*_test.go' cmd internal)
```

## Reusable fakes

| Fake | File | Implements | Knobs |
|---|---|---|---|
| `mockAppManager` | `cmd/controller/main_test.go` | `AppManager` | `apps`, `deployedID`, `err`, `logs`, `appDetail`; records `lastOperation`, `lastID`, `lastSpec` |
| `streamingTestManager`, `failingStreamingTestManager`, `disconnectTestManager` | `cmd/controller/stream_test.go` | `AppManager` + `ProgressAppManager` | scripted events / error / `canceled` chan |
| `proxySyncTestManager`, `proxyLifecycleTestManager` | `cmd/controller/proxy_sync_test.go`, `proxy_lifecycle_test.go` | + `ProxySyncManager` | records sync calls |
| `deadlineProbeManager`, `cancellationProbeManager` | `cmd/controller/deploy_timeout_test.go` | `AppManager` | records `ctx.Deadline()` / waits on `ctx.Done()` |
| `mockInitializationManager` | `cmd/atlas/init_test.go` | `initializationManager` | `status`, `errors[op]`; records `calls` |
| `httptest.NewServer` controllers | `cmd/atlas/lifecycle_test.go`, `readiness_unit_test.go` | HTTP | handler func per test |

None of these mocks is goroutine-safe.

## Docker-touching tests

| Test | File | Gate | Extra requirement |
|---|---|---|---|
| `TestDeployCanceledAfterCreate` and 2 others | `internal/docker/manager_integration_test.go` | `ATLAS_INTEGRATION_TEST=1` | cached `nginx:stable-alpine`; host ports ~81xx |
| `TestCreateProxyWithOptionsIntegration` | `proxy_create_integration_test.go` | env gate | isolated names |
| `TestStartProxyWithOptionsIntegration` | `proxy_start_integration_test.go` | env gate | refuses if test resources exist |
| `TestCreateAtlasProxyRejectsExisting` | `proxy_create_test.go` | env gate | `ATLAS_PROXY_CONFIG`; skips unless `atlas-proxy` running |
| `TestStartAtlasProxyAlreadyRunning` | `proxy_start_test.go` | env gate | same |
| `TestValidateAtlasProxyIntegration` | `proxy_validate_test.go` | env gate | `ATLAS_PROXY_CONFIG` |
| `TestValidateRunningProxyIntegration` | `proxy_health_test.go` | env gate | running `atlas-proxy` |
| readiness integration | `cmd/atlas/readiness_test.go` | env gate | — |
| `TestInspectAtlasProxyIntegration` | `proxy_init_test.go` | **none** — skips only if Docker client fails | read-only inspect; runs during plain `go test ./...` when a daemon is reachable |

Note: several Docker tests use plain `*_test.go` names rather than
`*_integration_test.go`. Name new ones `*_integration_test.go`.

## Known gaps worth covering

- No benchmarks anywhere.
- No concurrency/race-focused tests for `proxySyncMu` or simultaneous lifecycle requests.
- Client disconnect is covered (`TestDeployStreamClientDisconnect`), but not an encoder/`Write` failure inside `emit` (the `streamFailed` → `cancel()` path).
- CLI deploy-file path handling (`cmd/atlas/deploy.go`) noted as untested in `docs/01_*.md` §10 — verify.
- `internal/docker` has no SDK seam; Docker error classification paths are integration-only.
