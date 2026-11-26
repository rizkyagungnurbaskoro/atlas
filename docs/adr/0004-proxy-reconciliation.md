# ADR-0004: Reconcile Nginx routes from Docker labels at startup, periodically, and after lifecycle changes

- Status: Proposed
- Date: 2026-11-20
- Deciders: repository owner
- Related: MVP milestone M3; [ADR-0002](0002-reboot-safe-runtime.md);
  [ADR-0003](0003-deployment-identity.md); operator guide
  [reconciliation.md](../reconciliation.md)

## Context

Before M3, the controller rewrote the Nginx routes only after a
successful deploy, start, stop, restart, or delete. Each sync discovered
routes, staged a candidate, ran `nginx -t`, and activated it with backup
and rollback. This had five failure modes:

1. **Sync failures were only logged.** The client was told the
   operation succeeded and could not see that the routes were stale.
2. **Drift was never repaired.** The routes file
   `/etc/nginx/conf.d/atlas-routes.conf` lives in the proxy's writable
   layer. Recreating the proxy loses it. A failed sync, or an app removed
   outside Atlas, left stale routes until the next lifecycle call.
   Nothing synced at controller start or after a daemon restart
   (ADR-0002 follow-up debt).
3. **One bad container blocked every route.** Discovery returned an
   error for incomplete labels, a bad port, or a name/hostname mismatch,
   and generation failed on a duplicate hostname.
4. **Reload churn.** Every sync reloaded Nginx, even when nothing had
   changed.
5. **Lock waits had no limit.** A package-global mutex serialized syncs.
   A request waited behind every sync in progress (each allowed up to
   60s).

The activation script also still contained a development-only failure
hook.

Constraints: a single Docker host; Docker labels are the only persistent
state (no database); no new dependencies; REST, CLI and NDJSON contracts
may only gain fields. The CLI rejects unknown NDJSON event types.

## Options considered

| Option | Verdict |
|---|---|
| A. Lifecycle-only (status quo) | Rejected: does not fix drift, stuck failures, or visibility |
| B. Event-driven (Docker `events` stream) | Rejected for the MVP. It needs a long-lived stream with reconnect and replay logic. Events are missed while the controller is down, so a full reconcile is needed anyway. It could later be added as a trigger on top of C |
| C. Periodic full reconcile plus startup and lifecycle triggers | **Chosen.** Simple and self-healing. Changes made outside Atlas apply within about 30s, not instantly |

## Decision

### Desired and observed state

- **Desired state**: routes generated from *running* containers with
  `atlas.managed=true`, attached to `atlas-network`, and carrying valid
  `atlas.route.hostname` and `atlas.route.port` labels. The output is
  deterministic (sorted by hostname).
- **Observed state**: the contents of
  `/etc/nginx/conf.d/atlas-routes.conf` inside `atlas-proxy`. A missing
  file counts as empty.

### `internal/docker`: `Manager.ReconcileProxyConfig`

Signature: `ReconcileProxyConfig(ctx) (ProxyReconcileResult{Changed, Routes, Skipped []SkippedRoute{Container, Reason}}, error)`.

1. **Check proxy ownership first.** Inspect `atlas-proxy` and require
   `atlas.proxy=true` and a running state before doing anything else.
   - If it is missing, the error wraps a Docker NotFound.
   - If it is unlabeled, the error wraps `ErrUnmanaged`.
   - If it is stopped, the error wraps `ErrProxyNotRunning`.
   - Atlas never execs into, or copies into, a container it does not own.
2. **List containers.** A failed list fails the reconcile. It is never
   treated as "zero routes", which would wipe every route.
3. **Discover routes leniently.** An invalid container is skipped with a
   fixed reason: `incomplete route labels`, `invalid route port`,
   `invalid app name`, `hostname mismatch`, or `duplicate hostname`.
   - Every container that collides on a hostname is skipped, not just
     the later one.
   - `Skipped.Container` is the 12-character container ID. The name is
     not used, because an invalid name is itself untrusted input.
   - Reasons never contain label values.
   - Legacy containers with neither route label are ignored, not
     reported.
4. **Read the observed file** with a non-TTY exec. A TTY would turn LF
   into CRLF and make every comparison report drift. A dedicated exit
   code means the file is absent.
5. **Compare.** If observed equals desired, return with `Changed=false`:
   no write and no reload. A missing file with no routes also counts as
   converged.
6. **Apply.** Otherwise, stage exactly the compared bytes, run
   `nginx -t`, and activate with the existing backup and rollback. Then
   return with `Changed=true`.

The development-only failure hook is removed from the production
activation script.

Reconcile never creates, starts, stops, or removes containers, and it
never creates the proxy (that is `atlas init`). `SyncProxyConfig` (used
by `cmd/proxycheck`) still always activates. It gains the same lenient
discovery.

### `cmd/controller`: `proxySyncer`

- **One lock.** A one-slot channel semaphore is the only sync lock. It
  replaces the global mutex.
- **Startup.** One reconcile runs in the background at startup, retried
  with exponential backoff from 1s, capped at 30s, until it succeeds. The
  controller serves immediately.
- **Periodic.** After that, a reconcile runs every 30s. Periodic attempts
  wait for the lock.
- **Per-attempt timeout.** Each attempt has a 60s timeout. Its context is
  detached from the request (`context.WithoutCancel`) but tied to the
  syncer's base context, which M4 shutdown cancels.
- **Lifecycle trigger.** After a successful deploy, start, stop, restart,
  or delete, the controller waits up to 10s for the lock.
  (Amended by [ADR-0009](0009-redeploy-rollback.md): redeploy and rollback
  also trigger a sync.)
  - If it can't get the lock, it marks the syncer *dirty* and reports
    `deferred`.
  - Whoever holds the lock runs exactly one follow-up attempt if a change
    was deferred during its attempt. This closes the "deferred, but the
    current attempt listed containers before the change" gap.
- **Outcomes.** `synced`, `unchanged`, `failed`, `deferred`,
  `unavailable`.
- **Status** is kept in memory and served at `GET /proxy/status`, behind
  the M0 and M5a middleware:
  - `syncing`, `last_trigger`;
  - `last_attempt` and `last_success`, as RFC3339 UTC or null;
  - `consecutive_failures`;
  - `last_error_class`: `docker_unavailable`, `proxy_missing`,
    `proxy_unmanaged`, `proxy_unavailable`, `timeout`, or `sync_failed`;
  - `routes`, `skipped`, `skipped_routes`.

  Raw error text is logged server-side only.
- **Lifecycle responses.** Success responses gain an additive
  `"proxy_sync": "<outcome>"` field.
- **Deploy stream.** `POST /deploy/stream` emits one
  `{"type":"progress","stage":"proxy"}` event before `success`. A proxy
  failure is still a `progress` event, never `error`, because the deploy
  itself succeeded.
- **CLI timeout.** Lifecycle CLI calls now wait up to 3 minutes. That
  covers the operation, the lock wait, and up to two sync attempts.
  (Amended by [ADR-0008](0008-readiness.md): raised to 4 minutes to cover
  the readiness check.)

### Out of scope

- `created`-state orphans carrying `atlas.deploy.id` (the ADR-0003
  accepted risk) are not removed automatically, because they may belong
  to a deploy that is still in progress. This is follow-up work.
- Routes are still keyed on the container name, not on `atlas.app`.
- Only one controller process is supported. The lock is per-process, and
  the temporary file paths inside the proxy are fixed. (Amended by
  [ADR-0011](0011-single-controller-lock.md): a second controller on the
  same host is now refused at startup.)

## Consequences

- **Positive:**
  - Routes recover within one period after a proxy recreation, a daemon
    restart, a removal outside Atlas, or a failed sync.
  - Pre-M1 static-upstream route files are rewritten on the first
    reconcile.
  - Nginx reloads only when the routes change.
  - Sync results are visible in responses, in the stream, and on the
    status endpoint.
- **Negative / accepted risks:**
  - Changes made outside Atlas apply only after a delay.
  - Each period costs one container list and one exec into the proxy.
  - A skipped container returns the default `404`.
  - Status resets when the controller restarts.
  - Equal file content is treated as converged, even though it does not
    prove the running Nginx loaded that file.
  - The compare and the activate are not atomic. A concurrent manual edit
    to the routes file is overwritten, which is intended.

## Failure modes

| Failure | Detection | Recovery |
|---|---|---|
| Docker daemon unreachable | `docker_unavailable`; failures increase | Existing routes untouched; retried every period |
| `atlas-proxy` missing | `proxy_missing` | Run `atlas init`; the next reconcile writes the routes |
| `atlas-proxy` stopped | `proxy_unavailable` | Start or re-init the proxy; then reconcile |
| A container named `atlas-proxy` that Atlas does not own | `proxy_unmanaged` | Nothing is written. Operator investigates |
| Proxy recreated (routes file lost) | Observed state is empty, desired is not | Rewritten on the next reconcile |
| One container has invalid route labels | Listed in `skipped_routes` | Other routes are applied; redeploy that app |
| Candidate fails `nginx -t` | `sync_failed` | Live config never touched |
| Failure after install | `sync_failed` | Existing rollback restores the backup and reloads |
| Lock busy longer than 10s | `deferred` | The dirty follow-up, or the next periodic run |
| Attempt exceeds 60s (including a hung `nginx -t` or reload) | `timeout`; the exec stream is closed so the attempt returns and the sync slot is freed | Next period. Closing the stream does not stop the script inside the proxy: a cancelled activation may still finish its rollback and reload, and can briefly overlap the next attempt. Each run validates and rolls back on its own, and the next reconcile corrects any drift (accepted risk) |
| Controller restarts mid-reconcile | None needed | Stateless; the startup reconcile recomputes |

## Verification

- **Unit (fake Engine, `-race`):**
  - Proxy ownership, missing, unlabeled, and stopped cases.
  - A list failure fails the reconcile and writes nothing.
  - Converged state means read only, with no staging.
  - Drift or a missing file means stage, validate, and activate.
  - Every skip reason; all colliding duplicates are skipped; no label
    values appear in output.
  - The read exec uses no TTY.
  - The hook string is gone from the activation script.
- **Controller (fake reconciler, `-race -count=20`):**
  - Every outcome and status field, including error classification.
  - `deferred` when the lock is held, and exactly one dirty follow-up.
  - Startup backoff until success, then the periodic ticker; prompt exit
    on cancel.
  - The status endpoint is behind M0 and M5a.
  - Lifecycle responses keep their existing fields and add
    `proxy_sync`.
  - The stream sends the `proxy` progress event before `success`.
- **Integration (disposable daemon, ADR-0001):**
  - `TestProxyReconcileRepairsDriftIntegration`: the first reconcile
    changes the file. A second reconcile is a no-op. After deleting the
    routes file inside the proxy, the next reconcile restores it and the
    app returns 200 again.
  - `TestProxyReconcileSkipsInvalidRouteIntegration`: a container with
    incomplete route labels is skipped while a valid app still routes.

## Rollback plan

Revert the M3 commits. The routes files M3 writes use the same format,
so older code keeps working. Lifecycle syncs then return to strict
discovery, a reload on every sync, and log-only failure reporting. No
containers, volumes, or data are touched.
