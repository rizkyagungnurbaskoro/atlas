# ADR-0011: One controller per host, enforced with a flock(2) lock file

- Status: Proposed
- Date: 2026-11-26
- Deciders: repository owner
- Related: release-readiness R-6; architecture-audit A-P2-2;
  [ADR-0004](0004-proxy-reconciliation.md) (proxy reconciliation, "Only
  one controller process is supported"),
  [ADR-0009](0009-redeploy-rollback.md) (per-app busy lock);
  [runtime.md](../runtime.md#one-controller-per-host)

## Context

Atlas assumes one controller per host, but nothing enforced it.

- The per-app busy lock (`appLocker` in `cmd/controller/redeploy.go`,
  taken by deploy, redeploy, rollback and the lifecycle endpoints) lives
  in process memory. Two controllers on different ports
  (`ATLAS_CONTROLLER_ADDR`) each have their own, so the same app can be
  redeployed or rolled back by both at once.
- Proxy activation (ADR-0004) uses fixed temporary paths inside
  `atlas-proxy` and serialises only within one process, so two
  controllers' syncs can interleave.
- Deploys stay safe (Docker name uniqueness), but the redeploy state
  machine (ADR-0009) is not designed for two writers.

A second controller is easy to start by mistake: a manual
`atlas-controller` while the systemd service runs, or two shells during
development. Operational-readiness responsibility 3 only documented the
rule.

## Decision drivers

- Refuse a second controller before it contacts Docker or listens.
- No stale-lock recovery: a crashed or `SIGKILL`ed controller must never
  block the next start, and no operator cleanup step.
- No new dependency; standard library and `syscall` only.
- Works under the systemd unit's sandbox (`ProtectSystem=strict`,
  `ProtectHome=yes`, `PrivateTmp=yes`) and for ad-hoc runs without root.
- `atlas init` while the controller runs (the documented upgrade flow)
  keeps working.

## Options considered

### Option A: `flock(2)` on a lock file (chosen)

`syscall.Flock(fd, LOCK_EX|LOCK_NB)` on a file held open for the process
lifetime. The lock belongs to the open file description: the kernel
drops it when the process exits for any reason (crash, `SIGKILL`, OOM),
so a stale lock is impossible and the file content never decides
anything. Two opens conflict even within one process, which also makes
it unit-testable in-process.

### Option B: `fcntl` (POSIX record) locks (rejected)

They never conflict within one process (no in-process test, and a second
`run()` in the same process would succeed), and they are dropped when
*any* descriptor of the file in the process is closed, which is easy to
trigger by accident.

### Option C: PID file with liveness check (rejected)

Needs stale detection (`kill(pid, 0)`), is racy between check and write,
and is fooled by pid reuse.

### Option D: rely on the listen port (rejected)

Two controllers on different ports (the actual hazard) both bind. The
port is configurable by design.

### Option E: a lease on the Docker side (label or container) (rejected)

Needs Docker before the refusal, a lease renewal loop and expiry, and
still needs stale-lease handling after a crash. Much more machinery for
the trust model below.

## Decision

The controller acquires an exclusive non-blocking `flock` in `run()`,
after loading and logging its configuration and before creating the
Docker manager (`cmd/controller/instancelock*.go`). It logs
`controller lock: holding <path>`, keeps the descriptor open and
releases it last (closing only; the file is **never unlinked**, because
unlinking lets two processes lock different inodes of the same path).
On refusal `run()` returns the error and `main` exits 1 with
`Atlas Controller: another Atlas controller is running: lock <path> is
held (pid <n> according to the lock file); stop it before starting
another controller`. The pid is informational (written after the lock
is taken, read best-effort, omitted if unparsable).

Lock path, first rule that applies; an error at the chosen path is
fatal (no silent fallback to another path):

1. `RUNTIME_DIRECTORY` (systemd `RuntimeDirectory=atlas`, so
   `/run/atlas`): first `:`-separated element, must be absolute;
   `controller.lock` is created if absent.
2. `/run/atlas/controller.lock` exists as a regular file (the service
   has started since boot): open it **without** `O_CREAT`. A manual run
   then locks the same file as the service; a user who cannot open it
   gets `cannot open controller lock /run/atlas/controller.lock:
   permission denied; it belongs to the Atlas service user; run the
   controller as that user, or as root after systemctl stop
   atlas-controller; other users cannot run a controller on this host
   until reboot while the service's lock file exists`. Never creating it avoids a root-owned file
   the service could not open.
3. `XDG_RUNTIME_DIR` absolute: `$XDG_RUNTIME_DIR/atlas/controller.lock`.
4. `<os.TempDir()>/atlas-<euid>/controller.lock`.

For 3 and 4 the directory is created 0700 and must be a real directory
(not a symlink) owned by the effective uid with no group or other
access. The file is opened `O_RDWR|O_CLOEXEC|O_NOFOLLOW`, mode 0600, and
must be a regular file.

The unit gains `RuntimeDirectory=atlas`, `RuntimeDirectoryMode=0755`
(0755 so another user's manual run can see the file and take rule 2;
the file itself stays 0600) and `RuntimeDirectoryPreserve=yes`. Without
the last one systemd removes `/run/atlas` whenever the unit stops,
including between automatic restarts: a manual controller that had
locked the service's file would keep a lock on the removed inode, the
next service start would create and lock a new file, and both would
run. That is exactly the unlinking this design forbids. With
`Preserve=yes`, systemd never removes `/run/atlas` or the lock file
while the host is up; `/run` is a tmpfs cleared at reboot, when no
process can still hold the old inode. `atlas init` does not take the
lock.

Platforms without `flock` (anything but Linux and macOS) build a no-op
that logs `controller lock: not supported on <GOOS>; run only one
controller`. The controller is supported on Linux only.

## Consequences

- **Positive:**
  - A second controller is refused before Docker contact, with an
    actionable message. Under `Restart=on-failure` a refused service
    start is retried every 5 seconds until the other controller stops,
    which is the intended behaviour.
  - Crash and `SIGKILL` need no recovery step; the e2e
    "SIGKILL during a redeploy" restart exercises this.
- **Scope:**
  - Per host for the service (`/run/atlas`), including any manual run
    after the service has started once since boot (rule 2), whether or
    not the service is still running.
  - Per user for ad-hoc runs while the service file does not exist
    (rules 3 and 4, for example before the service's first start after
    boot, or on a host without the unit): two different users, or one
    user with different `TMPDIR`/`XDG_RUNTIME_DIR`, are not detected.
  - No per-Docker-daemon guarantee: controllers on two hosts (or in two
    containers or mount namespaces) sharing one daemon are not detected.
    This is acceptable under the trust model: the daemon is local
    (`unix://` socket, never exposed), anyone who can start a controller
    against it is root-equivalent, and the supported deployment is one
    systemd unit per host. The lock prevents the realistic mistake, not
    a hostile operator.
- **Negative / residual:**
  - A manual run as root or the service user while the service is
    stopped takes the service's lock; a service start is then refused
    (exit 1) and retried every 5 seconds under `Restart=on-failure`
    until the manual run stops. This is intended: one controller wins.
  - `/run/atlas` stays (empty apart from the lock file) after the
    service is stopped or disabled, until reboot.
  - Once the service has started since boot, a non-root user other
    than the service user cannot run a controller on the host until
    reboot, even with the service stopped: the preserved lock file is
    0600 and owned by the service user, so rule 2 refuses with the
    permission error. Accepted: the supported deployment is the service,
    and silently falling back to a per-user lock would allow two
    controllers. Run as the service user, or as root with the service
    stopped.
  - Ad-hoc runs leave a small `controller.lock` in the user's runtime
    or temporary directory; it is harmless and never needs deleting.

## Verification

- Unit (`cmd/controller/instancelock*_test.go`): in-process conflict
  with path and pid in the message, release and reacquire, stale file
  acquired and rewritten, path-resolution table, insecure and symlinked
  directory, symlinked file, 0600/0700 under umask 0 and 077, `run()`
  refusing before Docker, and subprocess tests for `SIGKILL` and a crash
  (`os.Exit` without release).
- e2e (`scripts/e2e-test.sh`, CI): a second controller on
  `127.0.0.1:9001` exits 1 with `another Atlas controller is running`,
  never listens, and the first controller keeps serving.
- CI VM validation (run 45741414437, combined tree): the journal shows
  `controller lock: holding /run/atlas/controller.lock` at first start,
  after a reboot, after `SIGKILL` and a systemd restart (pid 1273 to
  2497), and after stop/start; the e2e on the real daemon refused a
  second controller on `127.0.0.1:9001` with the expected message.

## Rollback plan

Remove the acquisition from `run()` and the three `RuntimeDirectory*=`
lines;
responsibility 3 in operational-readiness.md becomes documentation-only
again. No persisted state to migrate.
