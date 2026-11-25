# ADR-0002: Restart Atlas containers with unless-stopped and resolve Nginx upstreams at request time

- Status: Proposed
- Date: 2026-11-20
- Deciders: repository owner
- Related: milestone M1 "Reboot-safe runtime"; branch `mvp/m1-reboot-safe-runtime`; [ADR-0001](0001-disposable-integration-daemon.md); operator guide [docs/runtime.md](../runtime.md)

## Context

Before M1, Atlas created containers with Docker's default restart
policy (`no`) and default, unbounded `json-file` logs:

- Apps: `DeployFromSpecWithProgress` built a `HostConfig` with ports,
  mounts, network, and resources only (`internal/docker/manager.go`,
  the `hostConfig` literal before `ContainerCreate`).
- Proxy: `createProxyWithOptions` set network, port binding, and the
  read-only config mount only (`internal/docker/proxy_init.go`).

So after a crash, a Docker daemon restart, or a host reboot, every app
and `atlas-proxy` stayed `Exited` until someone ran `atlas init` and
started each app by hand. Logs of a chatty app could fill the disk.

The generated Nginx server blocks used a static upstream,
`proxy_pass http://<name>:<port>;` (`internal/docker/proxy.go`,
`GenerateNginxAppServers`). Nginx resolves static upstream hostnames
once, at startup and on every reload. Consequences:

1. If any routed app was stopped or missing when Nginx started or
   reloaded, Nginx failed with `[emerg] host not found in upstream`.
   On a proxy restart (crash, daemon restart, reboot) the proxy then
   refused to start at all, taking every app offline, not only the
   stopped one. The routes file `/etc/nginx/conf.d/atlas-routes.conf`
   lives in the proxy's writable layer and survives a restart, so this
   drift is the normal state after a reboot in which apps start in an
   arbitrary order.
2. Nginx cached the resolved IP for its lifetime. An app restarted by
   Docker may get a new IP on `atlas-network`, and Nginx would keep
   proxying to the stale address.

Constraints: single Docker host, Docker is the source of truth (no
Atlas database), no new module dependencies, REST/CLI/NDJSON contracts
unchanged, and an intentional `atlas apps stop` must stay meaningful.

## Decision drivers

- After a daemon or host restart, apps and the proxy come back without
  operator action.
- A single stopped or broken app must never take the proxy (and every
  other app) down.
- An intentional stop must survive a daemon restart.
- Logs must not grow without bound.
- Existing installations must converge by re-running `atlas init`
  (idempotent), without recreating running containers.

## Options considered

### Restart policy

| Option | Behavior | Verdict |
|---|---|---|
| `always` | Restarts on any exit; after a daemon restart also restarts containers that were stopped with `docker stop` | Rejected: `atlas apps stop` would be undone by the next daemon restart |
| `on-failure[:N]` | Restarts only on non-zero exit codes; not restarted after a daemon restart if the container exited 0 | Rejected: a clean exit (for example, nginx on SIGTERM exits 0) or a daemon restart leaves the app down |
| `unless-stopped` (chosen) | Restarts on any exit and after daemon restart, except when the container was stopped by the user (`docker stop`, which `StopApp` uses) | Chosen |

### Upstream resolution

| Option | Behavior | Verdict |
|---|---|---|
| A. Keep static upstreams, force a resync/reload after every app state change and on proxy start | Needs a reconciler or watcher that runs before Nginx starts; a stopped app still breaks startup until the resync runs; nothing runs on a bare daemon restart | Rejected for M1: requires the M3 reconciliation loop and still has a startup window in which the proxy is down |
| B. `upstream` blocks with `server ... resolve` | Open-source Nginx supports `resolve` in `upstream` only since 1.27.3 and requires a shared-memory `zone` per upstream; older `nginx:stable-alpine` images already pulled by existing installs would reject the config | Rejected: ties generated config to the proxy image version and adds a zone per app |
| C. Per-request resolution: `resolver 127.0.0.11` plus `set $atlas_upstream http://<name>:<port>; proxy_pass $atlas_upstream;` (chosen) | Works in every Nginx since long-standing versions; Docker's embedded DNS answers container names on user-defined networks such as `atlas-network` | Chosen |

## Decision

1. App containers created by `DeployFromSpecWithProgress` and the
   `atlas-proxy` container created by `createProxyWithOptions` get
   `RestartPolicy{Name: unless-stopped}` and
   `LogConfig{Type: json-file, Config: {max-size: 10m, max-file: 3}}`.
   Both values come from one place, `internal/docker/runtime_policy.go`
   (`runtimeRestartPolicy`, `runtimeLogConfig`).
2. `atlas init` calls `Manager.EnsureAtlasProxyRestartPolicy` after
   `StartAtlasProxy` has validated the proxy (`cmd/atlas/init.go`). It
   inspects `atlas-proxy`, refuses any container not labeled
   `atlas.proxy=true`, does nothing when the policy is already
   `unless-stopped`, and otherwise sends exactly one
   `POST /containers/{id}/update` with only the restart policy. It
   never restarts, recreates, or removes the proxy.
3. Each generated server block contains
   `resolver 127.0.0.11 valid=10s ipv6=off;` and
   `resolver_timeout 5s;`, and its location uses
   `set $atlas_upstream http://<name>:<port>;` with
   `proxy_pass $atlas_upstream;`. The variable has no URI part, so
   Nginx passes the original request URI unchanged, the same as the
   previous static form. One difference: with a variable `proxy_pass`,
   Nginx no longer applies the implicit `proxy_redirect default`
   rewrite of `Location: http://<name>:<port>/...` headers. Apps receive
   the original `Host` header and normally build redirects from it, so
   this rarely matters. Name, hostname, and port validation before
   templating is unchanged (`proxyAppNamePattern`,
   `hostname == name + ".localhost"`, non-zero port).

The main reason: a proxy restart with a stopped app no longer takes
every route down, and Docker brings everything back after a reboot
without a new Atlas component.

## Consequences

- Positive:
  - Apps and the proxy restart automatically after crashes, daemon
    restarts, and host reboots (if the Docker service starts at boot).
  - A stopped or deleted app produces `502 Bad Gateway` for its own
    hostname only; Nginx starts and reloads regardless.
  - Restarted apps are found at their new IP within `valid=10s`.
  - Container logs are capped at about 30 MB per container (3 files of 10 MB).
- Negative / accepted risks:
  - `nginx -t` (staged validation in `ValidateStagedProxyConfig` and the
    activation script in `ActivateStagedProxyConfig`) no longer detects
    unresolvable upstreams. A typo or missing app becomes a per-request
    502 instead of a rejected config. This was partly the goal: a
    missing app is a runtime state, not a config error. Validation of
    names, hostnames, and ports still happens in Go before templating.
  - Per-request DNS lookups go to Docker's embedded DNS, cached for
    10s. The overhead is negligible for a single-host PaaS.
  - A name that Docker's DNS does not know is forwarded to the host's
    upstream resolvers. Atlas names are single-label names validated by
    regex, so in practice this returns NXDOMAIN. If the upstream DNS is
    unreachable, the request waits up to `resolver_timeout 5s` and then
    returns 502.
  - `127.0.0.11` exists only on user-defined networks. The proxy is
    always on `atlas-network` (validated by `validateProxyWithOptions`).
  - `unless-stopped` also restarts an app that keeps crashing, with
    Docker's increasing back-off delay (from 100ms, doubling, up to 1 minute).
    A crash-looping app stays visible as `Restarting` in
    `docker ps` / `atlas apps inspect`.
  - `docker update` can change the restart policy but not the log
    configuration. Containers created before M1 keep their old,
    unbounded log configuration until they are recreated (deleted and
    redeployed for apps).
- Operational impact:
  - Upgrade: re-run `atlas init`; it updates an existing `atlas-proxy`
    restart policy in place without restarting it. Existing app
    containers are not modified automatically in M1; operators may run
    `docker update --restart unless-stopped <app>` (see docs/runtime.md).
  - The next proxy sync after the upgrade (any deploy, start, stop,
    restart, or delete) rewrites `atlas-routes.conf` in the new format.
    Until then, an upgraded proxy keeps static upstreams and the old
    startup failure mode.
  - `StopApp` is unchanged and uses `docker stop`, so stopped apps stay
    stopped across daemon restarts.
- Follow-up debt:
  - A daemon restart brings containers back but does not re-run a proxy
    sync. If the routes file drifted from the actual apps (an app
    deleted outside Atlas, or a sync that failed and was only logged),
    the drift remains until the next Atlas operation. M3 reconciliation
    should resync on controller start and periodically, and may also
    converge restart policies of pre-M1 app containers.
  - The legacy `DeployApp` demo path (`internal/docker/manager.go`) is
    out of M1 scope and still uses the default policy.

## Failure modes

| Failure | Detection | Recovery |
|---|---|---|
| Docker daemon restarts / host reboots | Containers return to `running` (a daemon-restart start may not increment `RestartCount`) | Automatic for apps and proxy with `unless-stopped`; intentionally stopped apps stay stopped |
| App process crashes or exits | `docker inspect` shows `RestartCount` increasing | Automatic restart with back-off; Nginx re-resolves the new IP within 10s |
| Routed app stopped/deleted, proxy restarts | Requests for that hostname return 502; Nginx logs `could not be resolved` | Start the app, or run any Atlas operation to resync routes; other routes unaffected |
| Proxy is not `atlas.proxy=true` during init | `atlas init` fails at "ensure Atlas proxy restart-policy" (after `StartAtlasProxy` validation). Amended by [ADR-0007](0007-app-reachability.md) (f): it now fails earlier, in `StartAtlasProxy` validation, with `ErrUnmanaged`, before any start | Nothing is updated; investigate the conflicting container manually |
| `ContainerUpdate` fails during init | `atlas init` exits non-zero with the Docker error | The proxy keeps running with its old policy; re-run `atlas init` |
| Docker embedded DNS slow/unavailable | 502 after up to 5s per request | Transient; restart Docker if persistent |
| Context canceled during init | Error returned by inspect/update | The update is a single atomic API call; re-running init converges |
| Pre-M1 proxy config still active after upgrade | `atlas-routes.conf` contains `proxy_pass http://` | Trigger a proxy sync (any app lifecycle operation) |

## Verification / acceptance

Unit (hermetic, fake Engine API):

- `TestDeployCreateBodyHasRuntimePolicy`, `TestCreateProxyBodyHasRuntimePolicy`
  (`internal/docker/runtime_policy_test.go`): the create bodies carry
  `unless-stopped` and `json-file` with `max-size=10m`, `max-file=3`.
- `TestEnsureAtlasProxyRestartPolicy`: already converged results in no
  update; `""`/`no`/`always` results in exactly one update with
  `unless-stopped`; missing, unlabeled, or wrongly labeled container
  returns an error with no update; inspect/update errors are reported.
- `TestInitializeInfrastructureScenarios` / `...Failures`
  (`cmd/atlas/init_test.go`): the call order is network, inspect, [create],
  start, restart-policy, validate, readiness; a restart-policy failure
  stops init before validation.
- `TestGenerateNginxAppServersGolden`, `TestGenerateNginxConfig`,
  `TestGenerateNginxConfigRejectsInjection` (`internal/docker/proxy_test.go`).

Integration (shared tier, disposable daemon only, via
`scripts/integration-test.sh all` in CI), in
`internal/docker/runtime_recovery_integration_test.go`:

- `TestRuntimeRestartPolicyIntegration`: real app and `atlas-proxy`
  inspect show the policy and log config; ensure is a no-op.
- `TestRuntimeAppCrashRecoveryIntegration`: `kill -TERM 1` inside the
  app results in `RestartCount >= 1` and running within 30s.
- `TestRuntimeProxyRestartWithStoppedUpstreamIntegration`: with app A
  stopped (no resync), restarting `atlas-proxy` succeeds; B returns 200,
  A returns 502. Before M1 this failed because Nginx refused to start
  (`host not found in upstream`).

## Rollback plan

Revert the M1 commits. Running containers keep `unless-stopped` (it is
stored on each container); to undo it, run `docker update --restart no <container>`
on Atlas-labeled containers only. The next proxy sync after the revert
writes static upstreams again. Make sure every routed app is running
first, otherwise the reload is rejected and the last known-good config
stays active. No volumes, routes, or containers are lost.

## Amendments (2026-11-25, release audit)

- **Hostname.** The route hostname is no longer fixed to
  `name + ".localhost"`. It is `<name>.<base domain>`, with the base
  domain configurable since M6 ([ADR-0007](0007-app-reachability.md)).
  The `.localhost` wording above describes the decision as made in M1.
- **Follow-up debt resolved.** M3 reconciliation runs at controller
  startup (with capped back-off) and every 30 seconds
  (`cmd/controller/reconcile.go`, [ADR-0004](0004-proxy-reconciliation.md)).
  The legacy `DeployApp` path no longer exists. Every Atlas-created app
  and proxy container uses `runtimeRestartPolicy()`
  (`internal/docker/runtime_policy.go`).
