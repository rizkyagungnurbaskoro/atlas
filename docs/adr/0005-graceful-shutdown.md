# ADR-0005: Drain the controller on SIGTERM for a bounded time, then force-close

- Status: Proposed
- Date: 2026-11-20
- Deciders: repository owner
- Related: MVP milestone M4; [ADR-0003](0003-deployment-identity.md)
  (M7 in-flight container cleanup); [ADR-0004](0004-proxy-reconciliation.md)
  (proxy syncer); operator guide [runtime.md](../runtime.md#stopping-the-controller)

## Context

Before M4 the controller did not handle signals. `SIGINT` or `SIGTERM`
(Ctrl-C, `systemctl stop`, `docker stop` of a supervisor) killed the
process at once:

1. **In-flight requests were cut off.** A deploy in progress could leave a
   created but unstarted container. The detached cleanup that removes it
   (ADR-0003 in-flight removal, start-failure removal) never ran, because
   the process was gone.
2. **Clients got no answer.** A stop or delete could have completed in
   Docker while the CLI saw a reset connection.
3. **The proxy syncer was killed mid-attempt.** The activation script
   rolls back on its own, but a lifecycle-triggered sync was lost.
4. **Deferred cleanup never ran.** `main` used `log.Fatal`, which exits
   without running `defer manager.Close()`.

The server had `ReadHeaderTimeout` only; idle keep-alive connections
were never closed. It cannot have a `WriteTimeout`, because
`POST /deploy/stream` streams for up to 5 minutes.

## Options considered

| Option | Verdict |
|---|---|
| A. Exit immediately (status quo) | Rejected: orphans containers and loses the result of finished operations |
| B. `http.Server.Shutdown` with no deadline | Rejected: a 5-minute deploy (or a hung Docker call) blocks shutdown until the init system sends `SIGKILL`, and then nothing is cleaned up |
| C. Bounded drain, then `Close`, then bounded waits for handlers and the syncer | **Chosen.** Short requests finish normally; long deploys are canceled while the process is still alive to clean up |

## Decision

`main` calls `run`, which returns errors instead of calling `log.Fatal`,
so deferred cleanup always runs; `main` logs the error and exits 1. The
first `SIGINT` or `SIGTERM` (`signal.NotifyContext`) starts the shutdown.
`runServer` (`cmd/controller/shutdown.go`) then:

1. Logs `shutting down` and calls `server.Shutdown` with a
   `shutdownDrainTimeout` (60s) deadline. The listener closes at once, so
   new connections are refused; idle keep-alive connections close; active
   requests may finish.
2. If the drain times out, calls `server.Close`. Closing the connections
   cancels the remaining request contexts. In-flight deploys abort and
   run their existing detached cleanup on their own bounded contexts
   (10s). `runServer` waits up to `handlerExitTimeout` (15s) for those
   handlers to return; a handler counter wrapped around the served
   handler makes this possible, because `Close` does not wait.
3. After the HTTP server has stopped, cancels the proxy syncer's base
   context and waits up to `syncerStopTimeout` (10s) for `syncer.Run` to
   return. The syncer stops last, so a sync triggered by a request that
   finishes during the drain still runs. Triggers after this point
   report `deferred`; the startup reconcile of the next process catches
   up.
4. Returns; `run`'s deferred `manager.Close` closes the Docker client.

The worst case is 60 + 15 + 10 = 85s. A signal-initiated shutdown exits
0. A serve failure (for example the listener failing) skips the drain,
closes the server, waits for handlers and the syncer the same way, and
exits 1. A listen failure (port in use) exits 1 before the syncer starts.

After the first signal the default handling is restored, so a **second
`SIGINT` or `SIGTERM` terminates the process immediately**, without
cleanup. This is the escape hatch for an operator who does not want to
wait.

The server also gets `IdleTimeout: 120s`. `ReadHeaderTimeout` stays 5s,
there is still no `WriteTimeout`, and the listen address stays pinned to
`127.0.0.1:9000`.

## Consequences

- **Positive:**
  - Requests shorter than 60s finish normally during a stop, including
    their proxy sync.
  - Deploys canceled by the stop remove the container they created.
  - `defer` cleanup runs on every exit path except a second signal.
- **Negative / accepted risks:**
  - Deploys running longer than the drain are canceled. What remains is
    exactly what a client disconnect at the same step leaves: the M7
    cleanup (ADR-0003) removes a container created by the canceled
    request, and a start failure removes its container. M4 adds no new
    cleanup of its own.
  - A streaming client sees the connection close without a final event.
    The CLI reports `deployment stream ended without a final result`; the
    operator should check `atlas apps list` after the restart.
  - A non-streaming client of a canceled request sees a reset connection,
    not a JSON error.
  - Stopping takes up to about 85s. The init system's stop timeout must
    be longer: for systemd set `TimeoutStopSec=90` or more (the default
    90s is just enough; do not lower it). Under Docker use
    `docker stop -t 90`, since its default grace period is 10s. Otherwise
    `SIGKILL` arrives before cleanup finishes.
  - A handler that ignores cancellation for more than 15s is abandoned
    when the process exits.

## Failure modes

| Failure | Behavior |
|---|---|
| Requests finish within 60s | Responses delivered; exit 0 |
| Deploy still running at 60s | Connection closed, deploy context canceled, detached cleanup runs; exit 0 |
| Handler ignores cancellation | Abandoned after 15s; exit 0 |
| Proxy sync hung at shutdown | Its context is canceled, both for background attempts and for attempts a handler started via `Trigger`; runServer waits up to 10s for the syncer and those handlers, then abandons them; the next start reconciles |
| Second signal | Process terminates at once; no cleanup |
| Init system kills before the budget | Same as before M4 (orphans possible); raise the stop timeout |
| Port already in use | `listen on 127.0.0.1:9000` error, exit 1; nothing started |
| Serve fails while running | Server closed, handlers and syncer awaited, exit 1 |

## Verification

Unit tests in `cmd/controller/shutdown_test.go` (real loopback
listeners on `127.0.0.1:0`, fake managers, no Docker; run with
`-race -count=20`):

- `TestRunServerDrainsInFlightRequest`: a blocked stop completes with 200
  after shutdown starts; `runServer` returns nil.
- `TestRunServerRefusesNewConnectionsDuringDrain`: new connections are
  refused once the drain starts.
- `TestRunServerDrainTimeoutCancelsRequests`: with a 100ms drain the
  manager sees `context.Canceled`, and `runServer` waits for the handler's
  cleanup before returning.
- `TestRunServerHandlerExitWaitIsBounded`, `TestRunServerSyncerStopIsBounded`:
  shutdown returns even if a handler or the syncer never does.
- `TestRunServerForcedCloseCancelsStreamingDeploy`: the NDJSON deploy is
  canceled and the stream ends without `success`.
- `TestRunServerStopsSyncerAfterServer`: a sync triggered during the drain
  runs; afterwards the syncer is canceled and `Trigger` reports
  `deferred`.
- `TestRunServerWaitsForSyncer`, `TestRunServerServeErrorStopsSyncer`:
  `syncer.Run` has returned when `runServer` does, including after a
  serve error (which is returned).
- `TestNewServerTimeouts`, `TestDefaultShutdownTimeouts`: the server
  timeouts, the loopback address, and the 85s budget.

Not covered by automated tests: `run` itself (signal wiring,
`NewManager`, listen) and the real Docker cleanup during a forced close.
Manual check: start the controller, begin a deploy, send `SIGTERM`, and
confirm the log shows `shutting down` and `HTTP server stopped` and that
no half-created container remains.

## Rollback plan

Revert the M4 change. The controller again exits immediately on a signal.
No API, CLI, or on-disk format changes.

## Amendments (2026-11-25, release audit)

- **Listen address.** Since M5b the address is configurable with
  `ATLAS_CONTROLLER_ADDR`, loopback only
  ([ADR-0006](0006-configuration.md)). It is no longer pinned to
  `127.0.0.1:9000`.
- **Redeploy rollback window (superseded 2026-11-26, R-1).** Previously
  a redeploy still in its readiness gate when the 60s drain expired was
  canceled only by the forced close and could be cut off about 25s later
  (`handlerExitTimeout` 15s, then the handlers again inside the 10s
  `syncerStopTimeout`), leaving D2–D6. That paragraph is replaced by the
  next one.
- **Shutdown cancels uncommitted redeploys at drain start (2026-11-26,
  R-1).** `newServer` registers a shutdown hook with
  `http.Server.RegisterOnShutdown`, which the standard library runs when
  `Shutdown` starts (the drain), not at the forced `Close`. It cancels a
  `stopping` context. `POST /redeploy/stream` derives its context from
  the request and from `stopping` (cause `errControllerShutdown`):
  - a redeploy in its readiness gate (or anywhere before F8) is canceled
    at once and rolls back (R1–R4) on its detached 60s budget while the
    drain still waits for it; the stream shows `Controller is shutting
    down; rolling back` and ends with `rollback: restored` (or `failed`);
  - one canceled before it changed anything ends with `Redeploy
    canceled: the controller is shutting down; nothing changed`;
  - a redeploy that arrives during the drain is refused with `503
    Controller is shutting down; retry after it restarts`, before the app
    lock is taken;
  - a commit already in F8 completes (it runs on the detached request
    context), as before.

  Unchanged: `POST /deploy` and `POST /deploy/stream` drain as before and
  are canceled only at drain expiry; a manual `POST /apps/{id}/rollback`
  is not canceled by `stopping`; every timeout constant (drain 60s,
  handler exit 15s, syncer stop 10s, worst case about 85s, so
  `TimeoutStopSec=90` still suffices); `internal/docker` and its rollback
  order (R1 removes the candidate, nonce-checked, before R2 starts the
  previous version, so two versions never run; no volume removal; labels
  and nonces untouched).

  Remaining manual-recovery cases (the next startup reports the state and
  `atlas apps rollback <name> --yes` completes it): a Docker daemon that
  hangs for more than about 60s during R1–R3 (the rollback exhausts its
  own budget and reports `rollback: failed`); a shutdown that arrives
  while F4 is stopping the old version and that stop still runs for more
  than about 25s (F4 and the rollback together can then outlast the 85s
  budget); and a second signal, `SIGKILL` or an init-system kill, which
  end the process without cleanup.

  Outcome unknown to the client although Docker was restored: when the
  rollback uses most of its 60s, the informational readiness check of
  the restored version (10s plus 5s slack) and the proxy sync that
  follow it can run past the drain expiry. The forced `Close` then drops
  the stream before its final event, and the CLI exits 2 ("ended
  without a final result") even though the previous version runs.
  `atlas apps list` shows it; there is no `<name>_previous` to roll
  back.

  A shutdown that starts between the handler's `stopping` check and the
  derivation of the redeploy context, and cancels a precondition check
  before anything was streamed, is also answered 503 with the same
  message. Closes backlog item A-P2-3 in
  [architecture-audit.md](../architecture-audit.md) for the normal case.
  Tests: `TestRunServerShutdownCancelsRedeployGateAtDrainStart`,
  `TestRedeployRefusedWhileShuttingDown`,
  `TestRedeployShutdownBeforeStreamAnswers503`,
  `TestRedeployGateReadyAfterShutdownRollsBack`,
  `TestRedeployShutdownDuringPrepareReportsNothingChanged`,
  `TestRunServerShutdownDoesNotCancelManualRollback`,
  `TestNewServerShutdownSignalsRedeploys`
  (`cmd/controller/redeploy_shutdown_test.go`), and the e2e phase
  "SIGTERM atlas-controller during a redeploy" with a 120s gate.
