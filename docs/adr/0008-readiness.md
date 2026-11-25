# ADR-0008: Report bounded, read-only application readiness after start

- Status: Proposed
- Date: 2026-11-20
- Deciders: repository owner
- Related: MVP milestone M8; [ADR-0002](0002-reboot-safe-runtime.md)
  (restart policy), [ADR-0003](0003-deployment-identity.md) (label
  schema), [ADR-0004](0004-proxy-reconciliation.md) (route selection,
  `requireAtlasProxy`), [ADR-0007](0007-app-reachability.md) (hostnames,
  proxy address); follow-up M9 (readiness gate); operator guide
  [runtime.md](../runtime.md#application-readiness)

## Context

Before M8, "deployed" meant "the Engine accepted `ContainerStart`":

1. **Start returns success.** `DeployFromSpecWithProgress`
   (`internal/docker/manager.go`) emits `Container started` and returns
   the ID as soon as `ContainerStart` succeeds. A process that exits a
   second later, never binds its port, or crash-loops under the
   `unless-stopped` policy (ADR-0002) is still reported as deployed.
2. **Nothing inspects afterwards.** Neither the controller nor the CLI
   looks at the container again after start/restart. `AppDetail`
   (`internal/docker/inspect.go`) exposed only `state` and `running`,
   so even `atlas apps inspect` could not show a restart loop.
3. **The controller does not know the proxy's host port.** The host
   address the proxy publishes is a CLI-side setting (ADR-0007); the
   controller cannot reliably probe `http://<name>.<base>:<port>` from
   the host, and an HTTP request through the proxy would require a
   route sync first.
4. **Contracts are additive only.** NDJSON event types are fixed to
   `progress`/`error`/`success`; the CLI rejects unknown event types but
   ignores unknown fields. Lifecycle responses are flat JSON maps whose
   existing keys must keep their values.
5. **M9 needs a gate.** A future `--require-ready` (or rollback) needs a
   trustworthy, fixed-vocabulary readiness result to decide on.

## Decision drivers

- Never claim more than the evidence supports: "not ready" only with
  positive evidence; otherwise "unknown".
- Strictly read-only: readiness never stops, removes, recreates or
  updates a container.
- Bounded: a default 30s wait, never unbounded; cancellation reaches it.
- No new trust in labels: re-validate route metadata exactly like proxy
  routing; no shell interpolation.
- Works unchanged under a remote `DOCKER_HOST` and with any base domain.
- No contract break; no new dependencies.

## Options considered

### Option A — State only (running/RestartCount/StartedAt)
- Pros: trivial; no exec; catches crash loops.
- Cons: a process that runs but never listens (wrong port, stuck
  startup) is reported ready.
- Contract impact: additive fields only.
- Failure behavior: false "ready" for non-listening apps.

### Option B — Layered: state + Docker health + HTTP probe from atlas-proxy to the container's atlas-network IP (chosen)
- Pros: catches crashes, restart loops, OOM, unhealthy health checks
  and apps that do not answer HTTP; the probe travels the same network
  the proxy uses; no host port or route sync needed; works with any
  `DOCKER_HOST` because the probe runs inside the daemon's network.
- Cons: relies on busybox `nc` in the proxy image (unpinned
  `nginx:stable-alpine` at the time; pinned since M12, see Amendment); adds an exec per poll until the first HTTP answer.
- Contract impact: additive fields and a new `readiness` progress stage.
- Failure behavior: when the probe cannot run, the state layer still
  decides crashes; everything else degrades to `unknown`.

### Option C — HTTP through the proxy from the host
- Pros: tests the real user path.
- Cons: the controller does not know the published proxy port
  (ADR-0007); requires a route sync before the check, which reorders
  deploy and couples readiness to proxy health.
- Contract impact: would change event ordering semantics.
- Failure behavior: a proxy problem looks like an app problem.

### Option D — Probe the published `127.0.0.1:<host_port>`
- Pros: no exec.
- Cons: wrong host under a remote `DOCKER_HOST` (the controller's
  loopback is not the daemon's); Docker's userland port forwarder
  (docker-proxy) can accept a TCP connection with no listener behind
  it, producing false positives.
- Contract impact: none.
- Failure behavior: misleading results in exactly the setups that
  matter.

### Option E — Treat not-ready as a deploy error
- Pros: strongest signal.
- Cons: a contract change (error event / non-201) without a rollback
  story — the container would be left running while the client is told
  the deploy failed.
- Contract impact: breaking.
- Failure behavior: retries collide with the existing container (409).

## Decision

Option B. `Manager.WaitForReady` (`internal/docker/readiness.go`)
inspects the container by ID, then polls every second (the first poll
immediately). Each poll re-inspects by the resolved ID and applies, in
order: the **state layer** (OOM kill while not running or while
restarting → `oom_killed`;
restarting, RestartCount or StartedAt changed → `restarting`; not
running → `exited` with ExitCode — all terminal; a paused container is
never ready and keeps being polled), the **health layer**
(`unhealthy` → terminal `not_ready`; `healthy` counts as a probe
success), and the **probe layer**: an `nc -w 2 <ip> <port>` exec (no
shell) in the inspected `atlas-proxy` ID — which must be attached to
`atlas-network`, otherwise `unknown` `proxy_unavailable` without an
exec — fed `GET <path> HTTP/1.0` with `Host: <name>.<base>` on stdin.
Each probe is bounded by 4s (nc's 2s plus 2s slack). Only the first
response line is read (the stream is closed once it is captured, so
large or streaming bodies are never read) and a valid status line is
used however the stream ended; redirects are never followed. The result is
`ready` once a probe succeeded (any 100-599 status without a path,
2xx-3xx with `readiness.path`) and at least 3s passed since the first
inspection with no restart. The controller reports the result as a
`readiness` progress stage and as `readiness`/`readiness_reason` fields;
a not-ready deploy is still a `success` (201 / exit 0). Option B is
chosen because it is the only option that detects a process that runs
but never serves, without host-network assumptions.

### Owner decisions

- A `not_ready` result stays a successful deploy in M8 (`success`
  event, HTTP 201, CLI exit 0, plus a warning line).
- The M9 policy for `unknown` (block, warn or ignore under a gate) is
  pending.
- Spec field `readiness: {path, timeout_seconds}`; default timeout 30s,
  maximum 120s; `path` must start with `/`, at most 256 characters of
  `[A-Za-z0-9._~!$&'()*+,;=:@%/?-]` (no space, CR, LF or `#`).
- Start and restart wait up to 10s (at least the 3s stability window)
  with the default probe on the validated route port; the CLI
  `lifecycleTimeout` is raised to 4 minutes.
- The probe relies on busybox `nc` in the proxy image (unpinned
  `nginx:stable-alpine` at the time; pinned since M12, see Amendment). CI integration tests verify it on every run; if `nc` is
  missing (exit 126/127) the result degrades to `unknown`
  (`probe_unavailable`), never to a failure.
- `requireAtlasProxy` returns the inspected proxy ID so the probe execs
  into exactly the container that passed the ownership check;
  reconcile behaviour is unchanged.
- `--require-ready` (failing a deploy on not-ready) is deferred to M9.

## Consequences

- Positive: crashes, restart loops, OOM kills, unhealthy health checks
  and apps that never answer HTTP are reported at deploy/start/restart
  time with a fixed reason; `atlas apps inspect` shows restarts and
  health.
- Negative / accepted risks:
  - Every deploy, start and restart takes at least about 3s longer (the
    stability window), up to the timeout for a not-ready app.
  - The proxy sync for a not-ready app is delayed by up to the timeout,
    because readiness runs before the sync. Its route still converges
    via the periodic reconcile (ADR-0004).
  - Reliance on busybox `nc` in the proxy image (see Owner decisions;
    the image is pinned since M12).
  - The probe addresses the container's atlas-network IP, while Nginx
    resolves `<name>` through Docker DNS. A hostile container with a
    network alias equal to an app name could make the two differ; that
    risk pre-exists (ADR-0004) and readiness does not widen it.
  - Stability is measured on the controller's clock from the first
    inspection (not the daemon's `StartedAt`), so daemon clock skew
    cannot shorten or lengthen the window.
- Operational impact: none at init or upgrade; nothing is persisted.
  Older CLIs ignore the new fields; newer CLIs print nothing when an
  older controller omits them.
- Follow-up debt: M9 gate and `unknown` policy; vendoring the probe tool
  if a future pinned proxy image drops `nc` (the pin bump PR would fail
  the CI readiness tests first).

## Failure modes

| Failure | Detection | Result | Recovery |
|---|---|---|---|
| App exits / crash-loops | State: not running, RestartCount/StartedAt changed | `not_ready` `exited` (code) / `restarting` | `atlas apps logs <app>`; fix and redeploy |
| OOM kill | `State.OOMKilled` while not running or restarting | `not_ready` `oom_killed` | Raise `memory_mb` |
| Docker health check unhealthy | `State.Health.Status` | `not_ready` `unhealthy` | Inspect the health check output |
| Port not listening / no HTTP | Probe never gets a status line | `not_ready` `timeout` | Check `container_port` and the app's bind address |
| Path answers 4xx/5xx | Probe status line | `not_ready` `http_status` (code) | Fix the endpoint or `readiness.path` |
| Proxy missing, unlabeled, stopped, or not on `atlas-network` | Proxy inspection (`requireAtlasProxy` checks plus network) | `unknown` `proxy_unavailable`; state layer still runs | `atlas init` |
| `nc` missing in the proxy image | exec exit 126/127 | `unknown` `probe_unavailable` | Use an image with busybox `nc` |
| Invalid route labels / port not exposed / unmanaged | Label re-validation | `unknown` `invalid_route_metadata`, no exec | Redeploy the app |
| No valid atlas-network IP | Address checks | `unknown` `not_on_network`, no exec | Reconnect or redeploy |
| Engine errors | Inspect errors | `unknown` `docker_unavailable` | Check the daemon |
| Client disconnects / container removed mid-check | ctx canceled / NotFound | `unknown` `canceled` | None needed |
| Manager without a checker (tests) | Type assertion | `unknown` `checker_unavailable` | — |

## Verification / acceptance

- Unit (fake Engine, fake clock): every reason, exact `nc` argv and
  request bytes, read-only request log, output caps, heartbeat spacing,
  timeout default and minimum, cancellation within one poll
  (`internal/docker/readiness_test.go`); path/timeout validation
  (`validation_test.go`); inspect fields and JSON keys
  (`inspect_test.go`).
- Handler: every status/reason message, event order
  accepted → deploy progress → readiness → proxy → success, not-ready
  still 201/success, start/restart fields, stop/delete unchanged,
  disconnect cancels readiness, no error text leaks, race-safe
  (`cmd/controller/readiness_test.go`).
- CLI: `Readiness:` line, warnings, older-controller output unchanged,
  hostile values not printed, unknown event types still rejected
  (`cmd/atlas/readiness_output_test.go`).
- Integration (shared tier, CI disposable daemon,
  `internal/docker/readiness_integration_test.go`): nginx app → ready
  within 15s and a missing path → `http_status` 404; a container that
  exits 1 → `not_ready` (`exited` or `restarting`) and still exists;
  nothing listening on 8081 → `not_ready` `timeout` after 8s.

## Rollback plan

Revert the M8 change. Nothing is persisted: no labels, files, or proxy
configuration are written by readiness, so containers, routes and
volumes are unaffected. Clients that read the new fields see them
disappear; the CLI already treats their absence as "not reported".

## Amendment (M12, 2026-11): pinned proxy image and hardened proxy

- The proxy image is pinned by tag and digest
  (`nginx:1.30-alpine@sha256:8eb2b554…`, `atlasProxyImage`); the probe's
  busybox `nc` therefore no longer changes underneath Atlas. Proxies
  created before the pin keep `nginx:stable-alpine` until recreated
  ([ADR-0010 amendment](0010-packaging.md#amendment-m12-2026-11-pinned-proxy-image)).
- A newly created proxy runs with all capabilities dropped except
  `CHOWN SETGID SETUID NET_BIND_SERVICE KILL`, `no-new-privileges`, a
  512-task limit and 256 MiB without swap. The `nc` exec inherits these
  restrictions and needs none of the dropped capabilities;
  `TestProxyHardeningIntegration` verifies the probe on every CI run.
