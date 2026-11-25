# Atlas test inventory (verified 2026-11-20 — refresh with the commands below)

```bash
grep -rn "^func Test\|^func Benchmark" cmd internal
grep -rn "requireIntegration(t)\|requireSharedAtlasEnv(t)" --include='*_integration_test.go' cmd internal
find cmd internal -name '*_test.go' ! -name '*_integration_test.go' ! -name 'integration_helpers_test.go' -exec grep -lE 'NewManager\(|NewClient\(|requireDocker\(' {} +  # must print nothing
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
| `fakeEngine` (fake Docker Engine API) | `internal/docker/deploy_cleanup_test.go` | Engine HTTP API for a real `client.Client` (`WithHost` tcp + `WithAPIVersion(client.MaxAPIVersion)`, no `FromEnv`) → `&Manager{client: cli}` | `engineScript` statuses per endpoint; records ordered requests; unknown routes fail the test. Use it for unit-tier Docker call ordering and cleanup assertions without a daemon |
| `newProxyStateManager` | `internal/docker/app_reachability_test.go` | `fakeEngine` answering `atlas-proxy` inspect with a full body (`proxyInspectBody`: labels, 80/tcp bindings, mount, network, state) | assert with `assertOnlyInspects` that validation never mutates |
| `readinessEngine` + `fakeReadinessClock` | `internal/docker/readiness_test.go` | `fakeEngine` handler for app/`atlas-proxy` inspect and the probe exec (create, hijacked start that reads stdin, inspect) → `newReadinessManager` sets `Manager.readinessTiming` | `app(n)` inspect script (nil = 404), `appStatus`, `proxyLabels`/`proxyStopped`/`proxyStatus`/`proxyNetworks`, `probe(n)` reply (`stdout`, `exitCode`, `hang` = keep the stream open after stdout), `onAppInspect`; records execs (argv, attach flags, stdin bytes); fake clock advances only on sleep; `assertReadOnly` checks the request log |
| `readinessFake` | `cmd/controller/readiness_test.go` | `AppManager` + `ProgressAppManager` + `ReadinessChecker` + `ProxyReconciler` | scripted `ReadinessResult`, heartbeat `reports`, `block` (waits on ctx, closes `started`/`canceled`); records call order, last ID/options and ctx deadline; mutex-protected |
| `proxyPolicyEngine` | `internal/docker/runtime_policy_test.go` | Engine API for `atlas-proxy` inspect/update | scripted inspect body and update status; records requests and bodies |
| `redeployEngine` + `newRedeployFixture` | `internal/docker/redeploy_engine_test.go`, `redeploy_test.go` | stateful container endpoints for `fakeEngine.handle` (inspect with Docker's ID/name/ID-prefix resolution, list, create, start, stop, rename, remove; 409 on taken names and non-forced removal of running containers; 500 on a host-port clash) | `fail["op"]` / `fail["op#n"]` status injection, `crashAfter` (every request fails after the k-th mutation, `uncrash()`), `afterStart` hook, I1 violation log; `assertRedeployInvariants` checks I1-I5 on the request log (no volume DELETE, no `v=1`, mutations by full ID only, previous removed only after a commit) |
| `redeployControllerFake` | `cmd/controller/redeploy_test.go` | `AppManager` + `RedeployAppManager` + `ReadinessChecker` + `ProxyReconciler` + `ProgressAppManager` | scripted begin events/error, readiness per container ID, `blockCandidate` (gate waits on ctx), `beginBlock` (hold a redeploy to test the app lock), commit/rollback errors; records call order and the rollback ctx; mutex-protected |

None of these mocks is goroutine-safe, except `fakeEngine` (mutex-protected request log), `readinessEngine`, `readinessFake`, `redeployEngine` and `redeployControllerFake`.

## Docker-touching tests

All live in `*_integration_test.go`; gates and helpers are in
`integration_helpers_test.go` per package, backed by the daemon guard in
`internal/testenv`. Run them with `scripts/integration-test.sh`
(`docs/testing-integration.md`); CI: `.github/workflows/integration.yml`. "isolated" = `requireIntegration`,
"shared" = `requireSharedAtlasEnv` (also needs `ATLAS_INTEGRATION_SHARED=1`,
disposable daemon). Unreachable Docker or missing prerequisites fail.

| Test | File | Tier | Extra requirement |
|---|---|---|---|
| `TestDeployCanceledAfterCreateIntegration`, `TestDeployEnvironmentVariablesIntegration`, `TestVolumePersistsAcrossRecreationIntegration` | `internal/docker/manager_integration_test.go` | shared (deploys onto `atlas-network` with `atlas.managed`) | cached pinned `atlasProxyImage`; `freeHostPort(t)`; volume test shells out to `docker exec` |
| `TestVolumeOwnershipRejectedIntegration` | `internal/docker/volume_ownership_integration_test.go` | shared (deploys onto `atlas-network` with `atlas.managed`) | cached pinned `atlasProxyImage`; `freeHostPort(t)`; creates its own uniquely named volumes and refuses to run if a name exists |
| `TestRuntimeRestartPolicyIntegration`, `TestRuntimeAppCrashRecoveryIntegration`, `TestRuntimeProxyRestartWithStoppedUpstreamIntegration` | `internal/docker/runtime_recovery_integration_test.go` | shared (deploys onto `atlas-network`; the proxy test restarts the shared `atlas-proxy` and resyncs it) | cached pinned `atlasProxyImage`; `freeHostPort(t)`; crash test shells out to `docker exec` via `DockerCmd`; bounded 30s polling |
| `TestProxyReconcileRepairsDriftIntegration`, `TestProxyReconcileSkipsInvalidRouteIntegration` | `internal/docker/proxy_reconcile_integration_test.go` | shared (rewrites routes in the shared `atlas-proxy`; final reconcile leaves it clean) | cached pinned `atlasProxyImage`; `freeHostPort(t)`; drift test deletes the routes file via `DockerCmd` |
| `TestProxyBaseDomainRoutingIntegration` | `internal/docker/proxy_base_domain_integration_test.go` | shared (deploys a default-base and a custom-base app, reconciles with both managers; final default reconcile leaves it clean) | cached pinned `atlasProxyImage`; `freeHostPort(t)`; removes only the created container IDs |
| `TestReadinessReadyIntegration`, `TestReadinessCrashingAppIntegration`, `TestReadinessNoListenerIntegration` | `internal/docker/readiness_integration_test.go` | shared (deploys onto `atlas-network`; execs busybox `nc` in the shared `atlas-proxy`, read-only; never stops or reconfigures it) | cached pinned `atlasProxyImage`; running `atlas-proxy`; `freeHostPort(t)`; crash test creates a managed container with `sh -c "exit 1"` directly; removes only created container IDs |
| `TestDeployIdentityLabelsIntegration` | `internal/docker/deploy_identity_integration_test.go` | shared | cached pinned `atlasProxyImage`; `freeHostPort(t)` |
| `TestRedeployRenameDNSIntegration`, `TestRedeployReplacesAppIntegration`, `TestRedeployRollbackOnFailedReadinessIntegration`, `TestRedeployManualRollbackIntegration` | `internal/docker/redeploy_integration_test.go` | shared (deploys onto `atlas-network`, execs busybox `wget`/`nc` in the shared `atlas-proxy`, routes through 127.0.0.1:8080; final default reconcile) | cached pinned `atlasProxyImage`; running `atlas-proxy`; `freeHostPort(t)`; writes a marker into a generated named volume via `DockerCmd exec`; removes created container IDs and the generated volume |
| `TestAppContainerHardeningIntegration`, `TestAppHardeningCompatibilityIntegration`, `TestProxyHardeningIntegration` | `internal/docker/runtime_hardening_integration_test.go` | shared (deploys onto `atlas-network`; the proxy test syncs routes through the init-created hardened `atlas-proxy`; final reconcile leaves it clean) | cached pinned `atlasProxyImage` and `redis:7.4-alpine` (`COMPAT_IMAGE` in the script); running `atlas-proxy`; `freeHostPort(t)`; reads `/proc/1/status`, `pids.max` and `ps` via `DockerCmd exec`; removes created containers and the generated volume |
| `TestCreateProxyWithOptionsIntegration` | `proxy_create_integration_test.go` | isolated | cached pinned `atlasProxyImage`; unique names; asserts the inspected HostConfig has no hardening gaps |
| `TestStartProxyWithOptionsIntegration` | `proxy_start_integration_test.go` | isolated | same |
| `TestCreateAtlasProxyRejectsExistingIntegration` | `proxy_create_existing_integration_test.go` | shared | `ATLAS_PROXY_CONFIG` (= `$ATLAS_HOME/.atlas-local/nginx/default.conf`, set by the script); running `atlas-proxy` |
| `TestStartAtlasProxyAlreadyRunningIntegration` | `proxy_start_existing_integration_test.go` | shared | same |
| `TestValidateAtlasProxyIntegration` | `proxy_validate_integration_test.go` | shared | same |
| `TestValidateRunningProxyIntegration` | `proxy_health_integration_test.go` | shared | running `atlas-proxy` |
| `TestInspectAtlasProxyIntegration` | `proxy_init_integration_test.go` | shared | existing `atlas-proxy` (read-only) |
| `TestWaitForProxyReadyIntegration` | `cmd/atlas/readiness_integration_test.go` | shared | Docker ping + running `atlas-proxy` checked before GET `127.0.0.1:8080` |

`context_test.go` runs read-only `docker context` CLI commands and skips
if the CLI is absent; it is not gated.

## Known gaps worth covering

- No benchmarks anywhere.
- `proxySyncer` concurrency (deferred, dirty follow-up) is covered with fakes in `cmd/controller/reconcile_test.go`; simultaneous real lifecycle requests are not.
- Client disconnect is covered (`TestDeployStreamClientDisconnect`), but not an encoder/`Write` failure inside `emit` (the `streamFailed` → `cancel()` path).
- CLI deploy-file path handling (`cmd/atlas/deploy.go`) noted as untested in `docs/01_*.md` §10 — verify.
- `internal/docker` has no SDK seam; Docker error classification paths are integration-only.
