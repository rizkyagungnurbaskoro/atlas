# ADR-0001: Run integration tests only against a marked, disposable Docker daemon

- Status: Proposed
- Date: 2026-11-19
- Deciders: repository owner
- Related: branch `test/isolated-integration-env`; `docs/testing-integration.md`

## Context

Gated integration tests (`*_integration_test.go`) use whatever daemon
`DOCKER_HOST` or the current Docker context resolves to. The
shared-tier tests depend on fixed names and a fixed port:

- the proxy is `atlas-proxy`, bound to `127.0.0.1:8080`
  (`internal/docker/proxy_options.go:18-26`);
- the network is `atlas-network`;
- the config path is `$ATLAS_HOME/.atlas-local/nginx/default.conf`
  (`cmd/atlas/paths.go:42-53`).

They also deploy `atlas.managed` containers. On the owner's Docker
Desktop, these are the live development installation. The only
protection was an environment variable and the README warning, and the
README gave the wrong `ATLAS_PROXY_CONFIG`
(`infra/nginx/default.conf`, while `validateProxyMount` requires the
init-mounted path, `internal/docker/proxy_validate.go:145`). CI never
ran integration tests, so they could rot silently.

## Decision drivers

- A test run must never mutate a daemon that hosts real apps.
- Integration tests must actually run in CI, and a run must not be
  vacuous: all SKIP would count as a pass.
- Cleanup must not remove anything the run did not create.
- No privileged containers or socket exposure on the dev machine.

## Options considered

### A — Marker label + Go guard + runner script, CI on the runner's daemon (chosen)
- Pros: explicit opt-in per daemon; the guard lives in the tests, so a
  bare `go test` cannot bypass it; the GitHub runner VM is genuinely
  disposable.
- Cons: local runs need a VM or Colima profile; the fixed port 8080
  collides with a dev proxy that Colima forwards.
- Contract impact: none on the REST, CLI, or NDJSON contracts. Test
  invocation changes (new required `ATLAS_TEST_DOCKER_HOST`).
- Failure behavior: refusal before any mutation; leaks fail the run.

### B — Allow Docker Desktop with per-test unique names only
- Cons: shared-tier tests need the fixed names and port. This needs
  code changes to make them configurable, and a bug still lands on real
  state.

### C — docker:dind on the dev daemon
- Cons: needs `--privileged`; path and netns constraints; cleanup is
  destructive on the dev daemon. Documented only as owner-approved.

## Decision

Option A. A daemon is eligible only if its owner deliberately labels it
`atlas.test.disposable=true`, and Docker Desktop is refused outright.
This turns "which daemon am I on?" from an assumption into a check.

## Consequences

- Positive: integration tests run in CI on every PR; accidental runs
  against Desktop fail with `refusing` before any mutation.
- Negative / accepted risks: the marker is a convention, so anyone can
  mark a non-disposable daemon; mitigated by the Desktop denylist,
  namespace preflight, and docs. Docker Hub pull limits can make CI
  flaky (exit 2, retried 3 times).
- Operational: leftovers are never auto-removed; recover by recreating
  the disposable daemon.
- Follow-up: `atlas-proxy` carries `atlas.proxy=true` but not
  `atlas.managed=true` (`internal/docker/proxy_init.go:189`). The
  script's cleanup checks `atlas.proxy` on the container ID it
  recorded. Consider labeling the proxy `atlas.managed=true` as well.

## Failure modes

| Failure | Detection | Recovery |
|---|---|---|
| Wrong or unmarked daemon | `docker info` marker or denylist check (script, guard) | exit 3; point at the disposable daemon |
| Daemon unreachable / hangs | bounded `docker info` (60s) | exit 3 |
| Dirty namespace | preflight lists names and labels | exit 4; recreate daemon |
| Port 8080 busy | TCP probe before any test | exit 2; free the port |
| Daemon cannot see host paths | bind-mount probe | exit 2; set `ATLAS_TEST_TMP_ROOT` |
| Temp root missing / unwritable | `mktemp` result checked; run dir must match `*/atlas-it.*` | exit 2; nothing created elsewhere |
| `atlas init` fails or is interrupted partway | `INIT_STARTED`; IDs recorded after init returns or in the EXIT trap (only IDs absent from the snapshot) | trap removes the recorded IDs only |
| Test leaks a resource | ID snapshot diff, on every exit after the snapshot | exit 4 (takes precedence), listed, not removed |
| All tests skipped / non-gate skip | `-list` vs PASS/SKIP sets; isolated SKIPs must cite `ATLAS_INTEGRATION_SHARED=1` | exit 1 with diff |
| Daemon swapped mid-run | trap re-checks ID and marker | cleanup refused, IDs printed |
| Cancellation (Ctrl-C, CI cancel) | separate INT/TERM traps → EXIT trap | child tree TERMed (KILL after 10s), same cleanup; exit 130/143 (4 if leaks) |

## Verification / acceptance

- CI self-test: on the unmarked runner daemon, the script exits 3 and
  `go test` fails, both printing `refusing`.
- CI: `scripts/integration-test.sh all` exits 0 on the marked runner.
- Local, without risk: negative cases exit 2 or 3 with no docker calls
  (or only `docker info`), and Desktop is refused under a read-only
  docker shim with unchanged resource snapshots.

## Rollback plan

Partial rollback (drop CI integration runs, keep the guard): delete
`.github/workflows/integration.yml` and the script. Integration tests
then still require `ATLAS_TEST_DOCKER_HOST` and a marked daemon, which
is the intended safe default.

Full rollback: additionally revert the gate helpers
(`internal/docker/integration_helpers_test.go`,
`cmd/atlas/integration_helpers_test.go`, the `DockerCmd` calls in
`manager_integration_test.go`), remove `internal/testenv`, and drop its
CI audit. Either way, no runtime code, routes, containers, or volumes
are affected.
