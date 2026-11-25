# ADR-0003: Give every deploy a recorded identity and clean up only what it owns

- Status: Proposed
- Date: 2026-11-20
- Deciders: repository owner
- Related: milestone M7 "Deployment identity and concurrency"; branch `mvp/m7-deployment-identity`; [ADR-0002](0002-reboot-safe-runtime.md); volume ownership labels (M2, `internal/docker/volume.go`)

## Context

Before M7, app containers created by `DeployFromSpecWithProgress`
(`internal/docker/manager.go`) carried three labels: `atlas.managed=true`,
`atlas.route.hostname`, and `atlas.route.port`. Nothing on the container
said which app it belonged to (other than its name) or which deploy call
created it. That caused three problems:

1. **Create-in-flight cancellation leaked containers.** If
   `ContainerCreate` returned an error, the code returned at once. When
   the deploy context was canceled while the daemon was still handling
   the create (client disconnect, 5-minute controller timeout), the
   daemon could still finish creating the container. Nobody removed it,
   and the next deploy of that name failed with `409 already exists`.
   Removing "the container named `<app>`" is not safe either: between
   our failed create and the cleanup, a different deploy (another
   controller process or a direct Docker user) can own that name.
2. **The first deploys raced on network creation.** `ensureAtlasNetwork`
   (`internal/docker/network.go`) inspected `atlas-network` and created
   it on NotFound. When two first deploys ran at the same time, both saw
   NotFound, one create won, and the loser got `409 Conflict`. It failed
   with `create Atlas network: ... Conflict` even though a valid network
   now existed.
3. **A legacy `Manager.DeployApp` was still in the API.** It deployed a
   hard-coded `atlas-web` (`nginx:alpine` on host port 8081), no route
   used it, and on a non-cancel create error it fell through and started
   an empty container ID. It sat on the controller's `AppManager`
   interface only because of history.

Constraints: single Docker host, Docker labels are the only persistent
app state (no Atlas database), the controller's proxy-sync lock serializes work only within
one controller process, and existing REST/CLI/NDJSON contracts must not
change.

## Decision drivers

- A failed or canceled deploy must not leave a container behind.
- Cleanup must never remove a container this deploy did not create,
  even if it has the same name.
- Concurrent first deploys must both succeed.
- Labels are a persisted contract, so changes need a version and readers
  must cope with older containers.
- Smallest change. No new dependency, package, or interface.

## Options considered

### Option A: Per-deploy nonce label and an ownership-checked cleanup (chosen)
- Pros: Ownership can be proven with one inspect. The rule matches the
  `atlas.managed` checks that already exist. Everything stays in
  `internal/docker`, with no new state.
- Cons: Adds one inspect round trip on the create-failure path. Older
  containers lack the new labels.
- Contract impact: New labels only. Existing labels, routes, JSON, and
  NDJSON are unchanged.
- Failure behavior: Described in "Failure modes" below.

### Option B: Remove by name after a failed create
- Pros: Simplest code.
- Cons: Can delete another deploy's or another user's container, which
  breaks the ownership invariant. Rejected.

### Option C: A deploy lock or registry (file lock or database)
- Pros: Would serialize deploys across processes.
- Cons: Adds persistent state and a coordination point outside Docker.
  It still would not tell us whether the daemon created the container
  for a canceled request. It is out of proportion for a single host.
  Rejected for now.

## Decision

Adopt Option A. Recording a random per-deploy identity on the container
is the only way, using Docker alone, to tell "the container my canceled
request created" apart from "a container that happens to have this name".

### Label schema v1 (app containers)

Defined once as constants in `internal/docker/deploy_identity.go` and set
by `appContainerLabels`:

| Key | Value | Meaning |
|---|---|---|
| `atlas.managed` | `true` | Atlas owns this container. Mutations require it (unchanged). |
| `atlas.route.hostname` | `<name>.localhost` | Nginx route hostname (unchanged). |
| `atlas.route.port` | container port | Nginx upstream port (unchanged). |
| `atlas.schema` | `1` | Version of this label schema. |
| `atlas.app` | `spec.Name` | Logical application name, independent of the container name. |
| `atlas.deploy.id` | 32 lowercase hex chars | 128-bit `crypto/rand` nonce, generated once per deploy call. |

Versioning rule: bump `atlas.schema` on any breaking label change
(renaming, removing, or changing the meaning of a key). Adding a new
optional key does not need a bump. Readers must tolerate missing labels:
containers created before M7 carry only `atlas.managed` and the route
labels, and are treated as schema 0. Volume labels (M2) and proxy labels
(`atlas.proxy`) are not part of this schema and are unchanged.

### Ownership-aware create cleanup

When `ContainerCreate` fails with any error other than Conflict, the
deploy calls `removeInFlightContainer`. That function uses a detached,
bounded context (`context.WithoutCancel(ctx)` plus a 10s timeout) and
inspects `spec.Name`:

- NotFound: nothing was created, so nothing is removed.
- Found, `atlas.managed == "true"`, and `atlas.deploy.id` equals this
  deploy's nonce: force-remove it by its **inspected ID**, never by name.
- Anything else (different nonce, missing labels, unmanaged): leave it
  untouched.

The original create error is always returned, wrapped (`create container:
%w`, so `errors.Is(err, context.Canceled)` still works). The message adds
`(orphaned container <id> removed)` or `; cleanup check failed: ...` as
appropriate. A Conflict (409) on create still maps to `ErrConflict` and
runs no cleanup, because the existing container belongs to someone else.

### Network create conflict

If `NetworkCreate` returns Conflict, a concurrent creator won the race.
`ensureAtlasNetwork` re-inspects once and applies the same check as the
existing-network path (`bridge` driver). It returns nil if the network is
valid and an error otherwise. If the re-inspect itself fails (including
NotFound), that is an error. Non-conflict create errors behave as before.
`atlas init` (`EnsureAtlasNetwork`) uses the same path and gets the same
behavior.

### Legacy removal

`Manager.DeployApp`, its `AppManager` interface entry
(`cmd/controller/main.go`), and the two test mock methods are removed.
No route, CLI command, or other package called it. This changes
internal API only.

## Consequences

- Positive:
  - A canceled or failed create no longer leaves an orphaned container
    that blocks the next deploy of that name.
  - Cleanup cannot delete a foreign container, even one with the same
    name.
  - Concurrent first deploys both succeed, and exactly one network is
    created.
  - `atlas.app` and `atlas.deploy.id` give later milestones stable keys.
    Reconciliation (M3) and redeploy/rollback (M9) should key on
    `atlas.app` and `atlas.deploy.id` rather than on container names.
- Negative / accepted risks:
  - Containers created before M7 have no `atlas.schema`, `atlas.app`, or
    `atlas.deploy.id`. They are still fully manageable by name or ID
    through `atlas.managed` (list, inspect, logs, stop, start, restart,
    delete, proxy routes). No relabeling or migration happens, because
    Docker cannot change labels on an existing container. They get the
    new labels when they are next recreated.
  - If the detached cleanup cannot reach the daemon within 10s, the
    orphan stays, and the error says `cleanup check failed`. The operator
    then removes it after confirming its `atlas.deploy.id`. M3
    reconciliation can automate this.
  - The pre-create existence check and the create itself are still not
    atomic. The daemon's name uniqueness (409 → `ErrConflict`) remains
    the arbiter. Two deploys of the *same* name get one success and one
    `ErrConflict`, as before.
  - The nonce protects against accidental collisions, not against a
    malicious party who can already read labels through the Docker API.
    Anyone with Docker socket access can do anything anyway.
- Operational impact: None at init, upgrade, or rollback. New labels
  appear only on newly created containers. `docker inspect` shows the
  deploy identity, which helps diagnosis.
- Follow-up debt: Other files (`inspect.go`, `logs.go`, `proxy.go`,
  `volume.go`) still spell out label keys as literals. They could move to
  the constants in a later, separate change.

## Failure modes

| Failure | Detection | Recovery |
|---|---|---|
| Deploy ctx canceled while create is in flight; daemon created the container | Create returns `context.Canceled` | Detached inspect matches the nonce, and the container is force-removed by ID. Error wraps `context.Canceled` |
| Same, but daemon did not create it | Inspect returns NotFound | Nothing removed. Original error returned |
| Daemon finishes the create *after* the cleanup inspect (accepted risk) | Inspect returned NotFound (or an error) because the container was not registered yet; it appears moments later carrying our `atlas.deploy.id` | Best-effort only: the orphan stays in `created` state and blocks the next deploy of that name with 409 until removed (`atlas apps delete <name> --yes` works). M3 reconciliation should sweep `created`-state containers that carry `atlas.deploy.id` and no running deploy. A bounded retry was considered and deferred |
| Name now held by another deploy or user | Nonce mismatch or no `atlas.managed` | Left untouched. Original error returned |
| Cleanup inspect or remove fails | Error text `cleanup check failed` | Accepted risk. Manual removal after checking `atlas.deploy.id`, or a future M3 reconcile A NotFound from the forced remove means the container is already gone and is treated as nothing removed, not as a cleanup failure |
| Create returns 409 | `errdefs.IsConflict` | `ErrConflict` (REST 409). No cleanup |
| Concurrent first deploys race on `atlas-network` | NetworkCreate returns 409 | Re-inspect. Accept a bridge network, reject anything else |
| Concurrent creator made a non-bridge `atlas-network` | Driver check | Deploy fails before container create. Operator fixes the network |
| Controller restarts mid-deploy | — | Unchanged from today. The orphan (if any) carries the nonce and can be identified later |
| Pre-M7 container | Missing labels | Readers treat missing keys as schema 0 and rely on `atlas.managed` |

## Verification / acceptance

- Unit (hermetic, fake Engine, `-race`): `internal/docker/deploy_identity_test.go`
  - `TestDeployCreateBodyHasIdentityLabels`: full v1 label set, and two
    deploys get distinct nonces.
  - `TestNewDeployIDFormat`: 32 lowercase hex characters, unique.
  - `TestDeployCreateFailureCleanup`: matching nonce means exactly one
    forced DELETE by inspected ID. Foreign nonce, NotFound, or unmanaged
    means no DELETE. A 409 means `ErrConflict` and no cleanup inspect.
    There is never a start.
  - `TestDeployNetworkCreateConflict`: 409 then bridge proceeds. 409 then
    non-bridge, or 409 then NotFound, is an error with no container
    create. A non-conflict error is returned without a re-inspect.
  - `TestDeployConcurrentFirstDeploysShareNetwork`: both deploys succeed,
    and one network is created.
- Integration (shared tier, CI only): `TestDeployIdentityLabelsIntegration`
  asserts the labels on a real container.
- Commands: `go test -race -count=1 ./...` and
  `go test -race -count=20 -run 'Identity|CreateFailureCleanup|NetworkCreateConflict|ShareNetwork' ./internal/docker`.

## Rollback plan

Revert the M7 change. Containers that already carry the extra labels
keep working with older code, because unknown labels are ignored and
`atlas.managed` plus the route labels are unchanged. No routes, volumes,
or containers are lost.

## Amendments (2026-11-25, release audit)

- **Hostname label.** `atlas.route.hostname` is `<name>.<base domain>`
  since M6 ([ADR-0007](0007-app-reachability.md)), not always
  `<name>.localhost`.
- **Keys used by M9.** Redeploy and rollback key on the container names
  `<name>` and `<name>_previous`, and check ownership with `atlas.app`
  and `atlas.deploy.id`. This was a deliberate M9 decision
  ([ADR-0009](0009-redeploy-rollback.md)), not the label-only keying
  suggested above.
- **Still open.** No sweep exists for `created`-state orphans that carry
  a nonce after a late daemon create. They block the next deploy of that
  name with 409 until `atlas apps delete <name> --yes`.
