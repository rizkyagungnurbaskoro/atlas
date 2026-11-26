# ADR-0009: Redeploy by recreate-with-rollback, gated on readiness

- Status: Accepted (owner decisions 1-4 recorded 2026-11-21; see the end)
- Date: 2026-11-20
- Deciders: repository owner
- Related: MVP milestone M9; [ADR-0002](0002-reboot-safe-runtime.md)
  (restart policy), [ADR-0003](0003-deployment-identity.md) (deploy
  identity), [ADR-0004](0004-proxy-reconciliation.md) (proxy
  reconciliation), [ADR-0005](0005-graceful-shutdown.md) (shutdown),
  [ADR-0008](0008-readiness.md) (readiness)

## Context

Today the only way to replace an app is `atlas apps delete <name> --yes`
followed by `deploy`. `DeployFromSpecWithProgress` refuses an existing name
with `ErrConflict` (REST 409), so **the old version is destroyed before the
new one is verified**.

Facts the design depends on:

- **Names.** The container name is the app name. App names match
  `^[a-z][a-z0-9-]{0,39}$` and can never contain `_`.
- **Routing.** The Nginx upstream is `http://<container-name>:<port>`, and
  Docker DNS resolves it on every request (cache of up to 10s). Routes are
  discovered from running containers by name. A container that takes the
  same name and port needs no route change.
- **Host ports.** Every app publishes `127.0.0.1:<host_port>`, and port
  bindings cannot change after create. So two versions of one app cannot
  run at the same time.
- **Volumes.** They are mounted read-write with no in-use check. Two
  versions running at once would mean two writers.
- **State.** Labels are immutable. Docker is the only state. There is one
  host and one controller.
- **Readiness.** `Manager.WaitForReady` and `ReadinessResult.Ready()` exist.
  ADR-0008 leaves the policy for `unknown` to M9.
- **Owner rules:**
  - never delete the previous working version before the new one meets the
    success conditions;
  - never delete persistent data;
  - never delete a container only because its name matches;
  - contracts may change additively only.

## Decision drivers

- Keep the old version until the new one succeeds. Never remove volumes.
- Every intermediate state must be derivable from Docker after a crash.
- At most one running container per app, because of the host port and
  read-write volumes.
- No new dependency, package, database or breaking contract.

## Options considered

### A: Recreate with rollback via rename (proposed)

Steps:
1. Rename the old container to `<name>_previous` and stop it.
2. Create and start the candidate as `<name>`.
3. Gate on readiness.
4. On success, remove the previous container (never its volumes).
5. On failure, remove the candidate (only when its nonce matches) and
   restore the old container.

- **Pros:**
  - No change to routes, labels or the host port.
  - The `_previous` name works as a crash marker and as a mutex across
    processes, because a rename onto an existing name fails with 409.
  - Safe for stateful apps: only one writer at a time.
- **Cons:**
  - Brief downtime: stop grace, then boot, then up to 10s of DNS cache.
    On failure, add the readiness timeout and the rollback time.
  - The unverified candidate serves traffic during the readiness gate.

### B: Blue/green keyed on `atlas.app` with an "active" marker

Rejected for M9:
- It is impossible with a fixed `host_port` binding.
- Read-write volumes would be mounted by two containers at once.
- The marker cannot be a label, so it needs external state.
- It would rewrite ADR-0004 discovery and the readiness Host/name coupling.

### C: Do nothing (manual delete, then deploy)

Rejected: the old version is destroyed before verification.

### A′: Keep the old name and start the candidate as `<name>_next`

Rejected: readiness needs the final name, and renaming plus removing the
old container would happen after "success", which adds a failure point
after verification.

## Proposed design (Option A)

### Surface (additive)

- **REST:**
  - `POST /redeploy/stream`: NDJSON; the body is an unchanged `DeploySpec`.
  - `POST /apps/{id}/rollback`: manual recovery.
  - `POST /deploy` keeps returning 409 for an existing name.
- **CLI:**
  - `atlas apps redeploy --file <path>`
  - `atlas apps rollback <name> --yes`
- **NDJSON:**
  - Event types are unchanged.
  - New stages: `redeploy` and `rollback`.
  - New fields: `previous_container_id`, and `rollback` with value
    `restored` or `failed`.
- **Exit codes for redeploy:**
  - 0 for success;
  - 1 when it failed and nothing changed, or the old version was restored;
  - 2 when it failed and the old version was **not** restored, so manual
    action is needed.
- **Concurrency:**
  - A process-local lock per app covers deploy, redeploy, rollback and
    name-addressed lifecycle calls, and answers 409 when busy.
  - *Amendment (M12, 2026-11-25):* lifecycle calls by container ID or ID
    prefix (and hex-only names, which Docker also resolves as an ID
    prefix) take the same lock: the Controller resolves the reference,
    locks the app the container's name belongs to (`<name>` or
    `<name>_previous` lock `<name>`), then acts on the full ID. The
    name-only rule for `<name>_previous` below still applies.
  - Deploy also refuses with 409 while a managed `<name>_previous` exists.

### Success conditions (owner decision 2)

All three must hold:
- **SC1:** the candidate was created with this deploy's nonce and started
  by ID.
- **SC2:** `WaitForReady(candidate)` returns ready. **Any `unknown` counts
  as failure.**
- **SC3:** the request was not canceled before SC2 was observed. Client
  disconnect and Ctrl-C cancel the request and start a rollback (which
  can fail). A controller shutdown cancels every redeploy that has not
  committed as soon as the drain starts, so a gate in progress then rolls
  back instead of committing; a commit already in F8 completes, and new
  redeploys are refused with 503 during the drain (amended 2026-11-26,
  R-1, superseding the 2026-11-25 drain-expiry rule; see ADR-0005).

Proxy sync and removing the previous container are not conditions. A
non-HTTP app therefore needs a Docker HEALTHCHECK to be redeployable.

### Ownership

- `atlas.managed=true`.
- `atlas.app` equals the app, or is absent for pre-M7 containers.
- The exact container name is `<name>` or `<name>_previous`.
- Removing the candidate also requires that its `atlas.deploy.id` matches
  this deploy.
- Every mutation uses the inspected ID, never a name.
- Labels guard against Atlas's own mistakes, not against Docker users.

### States (derivable from Docker)

| State | Docker facts (N = `<name>`, P = `<name>_previous`) | Meaning |
|---|---|---|
| D0 | No N, no P | App absent |
| D1 | N (owned), no P | Stable |
| D2 | P running, no N | Renamed, not yet stopped; or rollback started P and has not renamed it yet |
| D3 | P stopped, no N | Old stopped; candidate not created yet, or already removed |
| D4 | P stopped, N `created` with a different deploy ID | Candidate created, not started |
| D5 | P stopped, N running | Candidate up, not committed |
| D6 | P stopped, N exited or restarting | Candidate failed |
| D7 | P running while N exists, or an ownership anomaly | Changed outside Atlas. Never automated |

### Forward path

| Step | Action | On error | A crash leaves |
|---|---|---|---|
| F1 | Preconditions: N exists and is owned (otherwise 404/403); P must be absent (otherwise 409); no anonymous volumes (otherwise 409) | Abort, nothing changed | D1 |
| F2 | Prepare: image, network, volumes | Abort, nothing changed | D1 |
| F3 | Rename the old container to P (first mutation) | 409 aborts. If the result is uncertain, inspect on a detached context and rename back | D2/D3 |
| F4 | Stop P if it was running | Roll back | D3 |
| F5 | Create N with a new nonce | Clean up in-flight by nonce, then roll back | D4 |
| F6 | Start N | Remove the candidate by ID, then roll back | D5/D6 |
| F7 | Gate on SC2 and SC3 | Roll back | D5/D6 |
| F8 | Commit: inspect P (ID equals the recorded previous ID, owned, not running), then remove it (`Force:false`, no volumes) | Still reported as success, with a warning and a hint to delete P | D5 before, D1 after |
| F9 | Proxy trigger, then the `success` event | Proxy failure is progress only | D1 |

### Rollback path

| Step | Action | On error | A crash leaves |
|---|---|---|---|
| R1 | Remove the candidate: inspect by ID, require it to be managed with a matching nonce, then force-remove. NotFound counts as done | `rollback=failed` | D3 |
| R2 | Start P if it was running before | `rollback=failed` | D2 |
| R3 | Rename P back to N | `rollback=failed` | D1, old version restored |
| R4 | Informational readiness check, proxy trigger, then an `error` event with `rollback=restored` | Report only | D1 |

Rollback and commit run on a detached context with a 60s bound.

### Invariants

- **I1:** at most one container per app is running, outside D7.
  - *Amendment (M12, 2026-11-25):* manual start and restart now uphold
    I1 too. `StartApp` and `RestartApp` refuse `<name>_previous` while a
    container named exactly `<name>` exists, and refuse `<name>` while an
    Atlas-managed `<name>_previous` is running. Both answer 409 with
    `ErrTwoVersions` (also `ErrConflict`) and change nothing; the message
    points at `atlas apps rollback <name> --yes`, the supported way back
    to the previous version. Names are compared exactly, so an ID-prefix
    match is never taken for `<name>`.
- **I2:** no volume is ever removed, and no container DELETE sets `v=1`.
- **I3:** a container is removed only by its inspected ID, after the nonce
  or handle check.
- **I4:** no mutation addresses a container by name.
- **I5:** the previous container is removed only after SC1–SC3 hold.

### Recovery

- Nothing is changed automatically at startup.
- Incomplete redeploys are logged at startup, and `<name>_previous`
  appears in `atlas apps list`.
- `atlas apps rollback <name> --yes` restores the previous version.
- `atlas apps delete <name>_previous --yes` accepts the new version.
  Only in D5 (new version running): in D2, D3, D4 or D6 it discards the
  last working version. Since the release audit the startup hint offers
  it only for D5. The command itself checks only that `<name>_previous`
  is managed and stopped.

### Data

- Volumes are never removed.
- Redeploy is refused when the previous container uses anonymous volumes
  declared by its image. Otherwise the new version would silently start
  with empty data.
- Data in a container's writable layer is not carried over.
- Schema migrations run by the new version are not reversed by a rollback.

## Groundwork in this milestone (not blocked)

- **S0, safety fix.** `StopApp`, `StartApp`, `RestartApp` and `DeleteApp`
  now mutate by the inspected container ID, not by the user's reference.
  Docker resolves a reference by exact ID, then exact name, then ID prefix.
  So an all-hex app name that does not exist could resolve to another
  container. Redeploy would create windows in which `<name>` does not
  exist.
- **S1, refactor.** The deploy path is split into a prepare step and a
  create-and-start step, so redeploy can reuse the same create path,
  including nonce cleanup. Behaviour does not change.

## Consequences

- **Positive:**
  - Replacement is safe and verifiable, with automatic rollback.
  - Every crash state is visible in `atlas apps list` and `docker ps -a`.
- **Negative / accepted risks:**
  - Brief downtime.
  - Non-HTTP apps need a HEALTHCHECK.
  - Candidate logs are lost on rollback.
  - The image policy stays cache-first, so a tag that has moved is not
    pulled.
  - A crash can leave a state that needs one manual command.
  - The lock is per process.
- **Follow-up:**
  - JSON `POST /redeploy`.
  - Optional automatic restore.
  - Keeping one previous version after success.
  - Blue/green once `host_port` is optional.

## Verification / acceptance

- **Unit:** a stateful fake Engine covering every transition, with failure
  and crash injection, checking I1–I5 against the request log.
- **Controller and CLI tests.**
- **CI integration on the disposable daemon:**
  - DNS behaviour on rename.
  - An nginx redeploy succeeds and its volume and marker file are kept.
  - A redeploy to a crashing image rolls back, the old version serves
    again, and its volume is kept.

## Rollback plan

Revert M9. No labels or volumes change. A leftover `<name>_previous` is an
ordinary stopped managed container: delete it or rename it back.

## Implementation notes (refinements of the design above)

1. **Precondition order.** `<name>_previous` is checked before `<name>`
   exists, so the states D2 and D3 return 409 ("previous version exists")
   rather than 404.
2. **Manual rollback** (`atlas apps rollback <name> --yes`) always starts
   the previous version. After a crash, whether it was running before is
   no longer known.
3. **Commit** (F8) also requires that the previous container's
   `atlas.deploy.id` equals the ID recorded at the start of the redeploy.
4. **CLI exit code 2** is also used when the stream ends without a result,
   or with an unrecognized `rollback` value or a success event that has no
   valid container ID. In all of these cases the outcome is unknown and
   needs manual inspection.
5. **Rollback error event.** It carries the restored version's
   `container_id`, `readiness` and `readiness_reason`. The candidate's
   readiness appears in an earlier `readiness` progress event.
6. **Deploy refuses an app with a leftover redeploy.** `POST /deploy`
   returns 409 while a managed `<name>_previous` exists. This costs one
   extra inspect per deploy.
7. **Shutdown during a rollback.** The rollback has a 60s detached
   budget. Since 2026-11-26 (R-1, ADR-0005) a shutdown cancels an
   uncommitted redeploy at drain start, so its rollback starts with the
   whole shutdown budget (about 85s) ahead of it instead of the 25s left
   after a forced close. A D-state can still remain when Docker hangs for
   more than about 60s during R1–R3, when an F4 stop still runs for more
   than about 25s after the shutdown starts, or after a second signal,
   `SIGKILL` or an init-system kill. The startup hint and the manual
   rollback recover it; the ADR-0005 budgets are unchanged.

## Owner decisions

Recorded on 2026-11-21. The owner chose the recommended option for each of
the four questions asked:

- **(1) Strategy:** recreate-with-rollback. Approved.
- **(2) Success conditions:** strict. Readiness `unknown` counts as failure
  and triggers a rollback. Approved.
- **(3) Retention:** the previous container is removed after success, and
  there is no manual rollback after success in M9. Approved.
- **(4) Data safety:** redeploy is refused with 409 when the previous
  container keeps data in image-declared anonymous volumes. Approved.

Items 5 and 6 were not asked separately. They are implemented as proposed,
because they follow from (1)-(4):
- the manual rollback requires `--yes` and removes only a candidate whose
  ownership and nonce have been checked;
- the new surface is additive.

They are listed in the PR for confirmation.

### Implementation notes (M9 review)

Behaviour refined during the M9 review; the design above is unchanged:

- **F3 and F4 run on a detached context** (60s bound), so a canceled
  request can never abandon a rename or stop whose outcome is then
  unknown. Cancellation is checked after each and leads to a rollback.
  If an F4 stop failed, R2 waits (up to 15s) for a stop that may still
  be in progress before deciding whether to start the previous version.
- **`<name>_previous` is managed only by its exact name.** Stop, start,
  restart and delete refuse (409) a reference that resolves to a
  `<name>_previous` container by ID or ID prefix, because only the name
  is covered by the per-app lock (I5).
- **Precondition order:** an existing `<name>_previous` is reported (409)
  before a missing `<name>`; an unmanaged `<name>_previous` gets its own
  409 message.
- **Manual rollback** always leaves the restored version running, reports
  each refusal rule with its own fixed 409 message, and the controller
  reconciles the proxy after a partial change even when it fails.
- **Exit code 2** also covers a stream that ends without a final result.

### Original decision list

1. **Strategy.** Recreate-with-rollback (brief downtime) instead of the
   side-by-side blue/green wording in the original roadmap.
2. **Success conditions.** SC1–SC3, with readiness `unknown` treated as
   failure.
3. **Retention.** The previous container is removed after success, with
   no manual rollback afterwards in M9; or keep one stopped previous
   version.
4. **Data safety.** Refuse redeploy for images with anonymous volumes.
   Accept that writable-layer data is not carried over and that
   migrations are not reversed.
5. **Manual `atlas apps rollback <name> --yes`.** It removes the
   unverified candidate container.
6. **New surface.** The reserved `_previous` suffix, exit code 2, 409 when
   busy on existing routes, rollback on Ctrl-C, and no automatic mutation
   at startup.
