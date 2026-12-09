# Integration testing on a disposable Docker daemon

Atlas integration tests create, start, and remove real containers and
networks. Shared-tier tests also run `atlas init`, use the fixed names
`atlas-proxy` and `atlas-network`, and bind `127.0.0.1:8080`. On a
developer's Docker daemon those names, that port, and the
`atlas.managed` containers are the developer's real Atlas installation.
Integration tests therefore run **only** against a daemon that exists
for testing and can be thrown away. A test guard and a runner script
enforce this. See ADR [0001](adr/0001-disposable-integration-daemon.md).

## Contract

| Item | Value |
|---|---|
| Daemon selection | `ATLAS_TEST_DOCKER_HOST=unix:///path/to/docker.sock` (required; only `unix://` accepted; `DOCKER_HOST` and Docker contexts are ignored for selection) |
| Disposable marker | engine label exactly `atlas.test.disposable=true` (dockerd `"labels"` in `daemon.json`) |
| Always refused | `Name` `docker-desktop` or `OperatingSystem` `Docker Desktop`, even when marked. No override exists |
| Daemon pin | `ATLAS_TEST_DAEMON_ID` (exported by the script from `docker info`; the Go guard requires it for the shared tier) |
| Refusal output | always contains `refusing` |
| Isolated tier | `ATLAS_INTEGRATION_TEST=1`; test-owned, uniquely named resources only; shared tests SKIP, and every SKIP must come from the shared-tier gate (message contains `ATLAS_INTEGRATION_SHARED=1`) |
| Shared tier | adds `ATLAS_INTEGRATION_SHARED=1` and `ATLAS_PROXY_CONFIG=$ATLAS_HOME/.atlas-local/nginx/default.conf` (the file `atlas init` bind-mounts; `cmd/atlas/paths.go`, checked by `validateProxyMount`) |
| Temp root | `ATLAS_TEST_TMP_ROOT` (optional; default `$TMPDIR` or `/tmp`): an existing, writable directory the daemon can bind-mount from. The run dir `atlas-it.XXXXXX` is created there |

Two layers enforce the contract:

- **Go guard** (`internal/testenv`): each gated test checks the daemon
  through `ATLAS_TEST_DOCKER_HOST` before it touches anything and fails
  (it does not skip) with a `refusing` message.
- **Runner** (`scripts/integration-test.sh [isolated|shared|all] [--keep]`):
  in order, it:
  1. Validates the host before any docker call.
  2. Isolates the environment: unsets `DOCKER_CONTEXT`/TLS variables,
     uses an empty `DOCKER_CONFIG`, and clears inherited `ATLAS_*`
     variables.
  3. Checks the marker and the Desktop denylist with one read-only
     `docker info`.
  4. Refuses a daemon that already has `atlas-proxy`, `atlas-network`,
     or any `atlas.managed`/`atlas.proxy` resource.
  5. Snapshots container, network, and volume IDs.
  6. Pulls the pinned proxy image (`IMAGE`, equal to `atlasProxyImage`,
     `nginx:1.30-alpine@sha256:…`) and the hardening compatibility image
     `redis:7.4-alpine` (`COMPAT_IMAGE`), retrying each up to 3 times.
  7. Proves that the daemon can bind-mount host paths under the run
     directory.
  8. Runs `atlas init` for the shared tier.
  9. Runs the tests with `-count=1 -p 1 -timeout 15m -v`.
  10. Checks that the run was not vacuous against `go test -list`:
      the shared phase needs PASS == listed and zero SKIP; the isolated
      phase needs PASS ∪ SKIP == listed, at least one PASS, and only
      shared-tier gate SKIPs.
  11. Fails on any new container, network, or volume except the
      recorded init IDs. This check runs on every exit after the
      snapshot, including early failures and interrupts.

  On exit, including SIGINT and SIGTERM, the script first stops the
  running child process tree (`atlas init`, `go test`, or a docker
  call). If `atlas init` had started, it records the IDs of
  `atlas-proxy` and `atlas-network`, keeping only IDs absent from the
  pre-run snapshot. It re-verifies the daemon ID and marker, then
  removes **only** those recorded IDs, never anything by name or label
  filter.

Exit codes: `0` ok, `1` tests failed or vacuous, `2` usage or
prerequisite, `3` daemon refused or unreachable, `4` leftover or leaked
resources, `130` SIGINT, `143` SIGTERM. A leak (`4`) takes precedence
over every other code. `all` runs the
isolated phase on a clean daemon, then `atlas init` and the shared
phase.

The test process sees `TMPDIR=$RUN_DIR/tmp` (so `t.TempDir()` bind
mounts come from a daemon-visible path) and `ATLAS_HOME=$RUN_DIR/home`.
The daemon must forward ports it publishes on `127.0.0.1` to the host's
loopback, because proxy tests send HTTP GETs to `127.0.0.1:<port>`.

## CI

`.github/workflows/integration.yml`, separate from `ci.yml`, runs on
`ubuntu-24.04` with `contents: read` and no `pull_request_target`:

1. **Guard self-test on the unmarked runner daemon.** The script must
   exit 3, and `go test -run 'CreateProxyWithOptionsIntegration$'
   ./internal/docker` must fail. Both outputs must contain `refusing`.
   A pass is treated as an error.
2. **Mark the daemon.** jq merges `atlas.test.disposable=true` into
   `/etc/docker/daemon.json`, reloads dockerd (or restarts it), and
   polls `docker info` for up to 60s.
3. **Run the tests.** `scripts/integration-test.sh all` with
   `ATLAS_TEST_DOCKER_HOST=unix:///var/run/docker.sock`.
4. **Run the end-to-end test.** `scripts/e2e-test.sh` on the same
   daemon (see [End-to-end test](#end-to-end-test)). The guard
   self-test in step 1 also requires this script to exit 3 with
   `refusing` on the unmarked daemon.

On failure, read-only diagnostics are printed. The job timeout is 30
minutes.

The runner VM is destroyed after the job, which is what makes it
disposable.

## End-to-end test

`scripts/e2e-test.sh` exercises the released artefacts the way an
operator uses them: the binaries built by `scripts/build.sh`, a real
`atlas-controller` process, and the real `atlas` CLI talking to it over
HTTP with an API token. It complements the Go integration tests, which
call the Docker manager directly.

**It must never run against a development daemon.** It runs `atlas
init`, publishes `127.0.0.1:8080` and `127.0.0.1:9000`, and creates and
removes containers, a named volume, `atlas-proxy` and `atlas-network`.

### Guard

The script uses the same contract and a copy of the guard logic of
`scripts/integration-test.sh`:

- `ATLAS_TEST_DOCKER_HOST` must be a `unix://` socket (exit 2
  otherwise); `DOCKER_CONTEXT`/TLS variables are unset, `DOCKER_CONFIG`
  is an empty private directory, and every docker call is pinned with
  `--host` and bounded.
- One read-only `docker info` must show the engine label
  `atlas.test.disposable=true` and must not be Docker Desktop. An
  unreachable, unmarked, or Desktop daemon exits **3** with a
  `refusing` message before anything is built, pulled or created. CI
  checks this on the unmarked runner daemon.
- The daemon must be clean: no `atlas-proxy`, no `atlas-network`, no
  `atlas.managed`/`atlas.proxy` container, network or volume (exit 4,
  nothing removed). `127.0.0.1:8080` and `127.0.0.1:9000` must be free
  (exit 2).
- Inherited `ATLAS_*` variables are cleared, so the defaults are used:
  controller `127.0.0.1:9000`, proxy `127.0.0.1:8080`, base domain
  `localhost`.

### Coexistence with the integration phase

`atlas init` is idempotent for one `ATLAS_HOME`, but an existing
`atlas-proxy` whose config bind mount comes from a different
`ATLAS_HOME` is refused (mount-source mismatch). The end-to-end test
therefore never reuses the integration phase's proxy:
`integration-test.sh` removes the `atlas-proxy` and `atlas-network` it
created before it exits (and fails with exit 4 on any leak, which stops
the job), so the end-to-end step starts on a clean daemon and runs its
own `atlas init` with a private `ATLAS_HOME`
(`$RUNNER_TEMP/atlas-e2e.XXXXXX/home`, or under `ATLAS_TEST_TMP_ROOT`).
It runs `atlas init` twice to check that the second run detects the
existing proxy and succeeds.

### What it covers

1. `scripts/build.sh` (recreates `dist/`); `atlas version` and
   `atlas-controller --version` must match.
2. `atlas init` (twice); the proxy answers `404` for an unknown host.
3. `atlas-controller` in the background with a random 64-hex
   `ATLAS_API_TOKEN` (`openssl rand -hex 32`, masked in GitHub Actions,
   never printed; curl reads it from a 0600 header file). Readiness is
   polled with `atlas apps list` for up to 60s.
4. `atlas apps deploy` of the pinned `nginx:1.30-alpine@sha256:…` image
   with a named volume and
   readiness path `/`: `Readiness:    ready`, the `URL:` line, `200`
   through the proxy with `Host: <app>.localhost`, the app in `apps
   list`, and `State`/`Running`/`Restarts` in `apps inspect` (`Health`
   only if the image defines a health check). PID 1 of the app must
   show `NoNewPrivs: 1` in `/proc/1/status` (runtime hardening).
5. `stop` gives `404`: a stopped container is not discovered, so the
   next proxy sync drops its server block and the default server
   answers (a `502` is only possible before that sync, and the test
   waits for `404`). `start` and `restart` report `Readiness: ready`,
   then `200`.
6. A marker file is written into the volume (`docker exec`), then
   `atlas apps redeploy` with a changed env: exit 0, `Previous:` is the
   old ID, the new container has the new env, `200`, the marker is
   still there, no `<app>_previous` remains.
7. A redeploy whose `container_port` (81) has no listener and
   `timeout_seconds: 4`: exit **1** (2 would mean the previous version
   was not restored), `Previous version restored.`, the previous
   container (same ID, old env) serves `200`, the marker is intact, no
   `<app>_previous`.
8. Interrupted redeploy (ADR-0009, Recovery). A fresh marker is
   written into the volume, then a redeploy (`container_port` 81,
   `timeout_seconds: 60`) runs in the background. Once the daemon shows
   `<app>_previous` with the current ID and a different, running
   container named `<app>`, the controller is sent **SIGKILL** in the
   readiness gate (exit 137). The CLI exits **2** with the
   `atlas apps rollback <app> --yes` hint (the stream ended without a
   result). The daemon must be in state D5: `<app>_previous` is the old
   ID, stopped, with its own `atlas.deploy.id`; the candidate is
   running, `atlas.managed=true`/`atlas.app=<app>`, with a different
   `atlas.deploy.id`. The restarted controller (same environment and
   token, log appended) must log `incomplete redeploy of <app> (state
   D5): restore the previous version with ...` within 40s. `atlas apps
   rollback <app> --yes` then exits 0 with `Status: rolled_back`,
   `Readiness: ready`, `Container ID:` the old ID and `Removed:` the
   candidate; `<app>` is the old ID with the old env, the marker is
   intact, no `<app>_previous` and no candidate remain, `200`.
9. SIGTERM during a redeploy (`timeout_seconds: 20`): SIGTERM is sent
   while the candidate is in the readiness gate. The 60s drain lets the
   in-flight request finish: the CLI exits **1** with `Previous version
   restored.`, the controller exits 0 and logs the drain message and
   `HTTP server stopped`. The old container is back (same ID, env,
   marker), no `<app>_previous` or candidate remains, the proxy answers
   `200` while no controller runs, and the controller is started again.
   The drain-expiry path (a gate longer than the 60s drain, which would
   add over 75s) is left to the unit tests
   `TestRunServerForcedCloseCancelsStreamingDeploy` and
   `TestRedeployStreamClientDisconnectRollsBack`.
10. `stop` and `atlas apps delete --yes`: the app is gone from the list
    and the daemon, the host answers `404`, and the named volume still
    exists with `atlas.managed=true`/`atlas.app=<app>`. The script then
    removes that volume by exact name.
11. `GET /proxy/status` with the token: `200`, `consecutive_failures`
    `0`, `syncing` false.
12. No token and a wrong token: `401`. A non-loopback `Host` header,
    even with a valid token: `403` (`requireLocalRequest` runs before
    authentication, `cmd/controller/security.go`).
13. SIGTERM to the controller: it exits 0 within 90s and logs `HTTP
    server stopped` (checked in the current controller instance's part
    of the log).

Every CLI, curl and docker call has a timeout (CLI calls slightly above
the CLI's own bound, for example 500s for `apps deploy` against its 8
minute limit). A call that ignores SIGTERM is sent SIGKILL 10s later.
curl runs with `-q --noproxy '*'`, so a `~/.curlrc` or `HTTP_PROXY` on
the machine cannot redirect the loopback requests. In CI the step has
its own 15 minute `timeout-minutes`.

### Cleanup

On every exit, including failures and SIGINT/SIGTERM, the script stops
a still-running background redeploy CLI (its disconnect makes a live
controller roll the redeploy back), then the controller (SIGTERM, up
to 90s, then SIGKILL), re-verifies the daemon ID and marker, and
removes only what it created: the containers named `<app>` (the app
or a redeploy candidate) and `<app>_previous` (labels `atlas.managed=true`,
`atlas.app=<app>`), `atlas-proxy` (`atlas.proxy=true`, and only the
container ID recorded right after this run's `atlas init`), the test volume
and `atlas-network` (`atlas.managed=true`), each by ID and only if the
ID was absent from the pre-run snapshot. Anything else new on the
daemon is reported as a leak (exit 4).

Exit codes: `0` ok, `1` assertion failed, `2` usage or prerequisite,
`3` daemon refused or unreachable, `4` daemon not clean or leaked
resources, `130`/`143` interrupted.

### Reading a failure

- The summary names the failed step (`result: FAIL (exit N, step: ...)`)
  and the line above it starts with `FAIL:` and the assertion.
- Every CLI call's output is echoed indented with `| `, so the deploy
  or redeploy progress lines show where it stopped.
- On failure the script prints the last 150 lines of the controller
  log, `docker ps -a --filter label=atlas.managed=true`, managed
  volumes, and the `atlas-proxy` logs before cleanup removes them. The
  workflow's diagnostics step then shows what is left on the daemon.
- Exit 4 before any test ran means the integration phase left
  resources behind; fix that leak first.

To run it outside CI, use only a disposable environment such as the
Linux VM in [(a)](#a-recommended-a-disposable-linux-vm):
`ATLAS_TEST_DOCKER_HOST=unix:///var/run/docker.sock scripts/e2e-test.sh`.

## Dashboard end-to-end test

`scripts/dashboard-e2e-test.sh` drives the dashboard in Chromium
(Playwright) against the real `atlas-controller` and Docker (milestone
D3). It runs in its own job, `dashboard-e2e` in
`.github/workflows/integration.yml`, on its own GitHub-hosted runner and
therefore its own throwaway daemon, with the same steps as the
integration job: the `RUNNER_ENVIRONMENT` check, a guard self-test (the
script must exit 3 with `refusing` on the unmarked daemon), then the
`daemon.json` marker. Actions are pinned by SHA; Node comes from
`dashboard/.nvmrc`.

- **Guard and cleanup** are copied from `scripts/e2e-test.sh`: unix
  socket only, isolated environment, one read-only `docker info` for the
  marker and the Desktop denylist, a clean-daemon preflight, free
  `127.0.0.1:8080`, `127.0.0.1:9000` and `[::1]:3000`, a pre-run
  snapshot. On every exit (including SIGINT/SIGTERM) it stops the
  running child, the dashboard, then the controller, re-verifies the
  daemon ID and marker, and removes by ID only the containers `<app>`
  and `<app>_previous` (labels `atlas.managed=true`, `atlas.app=<app>`),
  the `atlas-proxy` created by its `atlas init`, and `atlas-network`,
  each only if absent from the snapshot. The app has no volumes; any
  other new resource is a leak (exit 4). Exit codes as for
  `e2e-test.sh`.
- **Setup:** `go build` of `./cmd/atlas` and `./cmd/controller` into the
  private state dir (`dist/` is not touched), `npm run build`,
  `atlas init` with a private `ATLAS_HOME`, the controller on its
  default `127.0.0.1:9000` with a token generated into a 0600 file
  (masked, never on a command line), and the dashboard with
  `scripts/start.mjs` on its defaults (`[::1]:3000`, host `[::1]`). The
  login password is random per run; its hash comes from
  `npm run hash-password` reading stdin. Playwright runs with
  `dashboard/playwright.real.config.ts` (`tests/e2e-real/`), never sees
  the token, and is bounded at 10 minutes.
- **Specs** (serial, one app `atlas-e2e-<hex>` with the pinned
  `nginx:1.30-alpine@sha256:…` of `e2e-test.sh`): login; deploy through
  the form, `stream-success`, `200` through the proxy with
  `Host: <app>.localhost`; an access-log line in the detail page logs;
  restart through the UI; redeploy of the same image through
  `/api/redeploy/stream` (from the page, with the CSRF token from
  `/api/session`) ends in `success`; a redeploy whose readiness path
  answers 404 ends in `error` with `rollback: restored`, and the app
  still runs and serves `200`; `POST /api/apps/<app>/rollback` answers
  `404 {"error":"No previous version to roll back to"}`; stop (then
  `404` through the proxy) and delete with typed confirmation; logout.
  After the suite the script checks that no `<app>` or
  `<app>_previous` container remains.
- **On failure** it prints the controller and dashboard log tails and
  read-only `docker ps`/`volume ls`/proxy logs, and the job uploads the
  Playwright report and traces (`playwright-report-real`, 7 days).

Like the other scripts it must never run against a development daemon.

## Full-VM validation (install, reboot, recovery)

`.github/workflows/vm-validation.yml` closes the gap that the runner
cannot reboot itself (release-readiness R-2). On a standard
`ubuntu-24.04` GitHub-hosted runner it boots a disposable Ubuntu 24.04
VM with QEMU (KVM when `/dev/kvm` is usable, otherwise TCG, recorded as
`accelerator` in the summary), follows [install.md](install.md) and
[runtime.md](runtime.md) inside it, reboots the whole VM and checks
recovery. The VM is destroyed with the runner. It runs on pull requests
that touch `cmd/**`, `internal/**`, `go.mod`/`go.sum`, `scripts/build.sh`,
the two documents, the workflow or its scripts, and on
`workflow_dispatch` (optional `docker_version` input for a specific
`docker-ce` apt version).

- `scripts/vm-validation.sh run` (host driver) refuses to run outside a
  GitHub-hosted runner. It downloads the dated cloud image
  (`release-20261017`), checks the OpenPGP signature of that
  directory's `SHA256SUMS` against the hard-coded Ubuntu cloud image
  signing key fingerprint and the image against a pinned SHA-256,
  creates a cloud-init seed with a per-run SSH key, and forwards only
  `127.0.0.1:2222` to the guest's SSH.
- `scripts/vm-validation-guest.sh` (guest phases) extracts the commands
  from fenced blocks in install.md and runtime.md (fixed anchor lines)
  and runs them as written: Docker from Docker's apt repository, binary
  install and checksums, the `atlas` user, `controller.env` with a
  random token, the systemd unit verbatim, `atlas init`,
  `systemctl enable --now`. A renamed anchor or a block that no longer
  runs fails the job, so the documents cannot drift from what works.
- Phases: `install`, `pre-reboot` (two apps with named volumes, a
  marker, the second app stopped), `reboot` (`sudo systemctl reboot`,
  new `boot_id`), `post-reboot` (Docker and the unit active, the unit
  started after Docker, app 1 serves 200 with its marker, app 2 still
  stopped, `/proxy/status` healthy), `failure-recovery` (a redeploy
  that never becomes ready exits 1 and restores; `systemctl kill
  --kill-whom=main --signal=SIGKILL` (fallback `kill -KILL` on
  `MainPID`, recorded as `sigkill-method`) during a redeploy gate is restarted by `Restart=on-failure`,
  logs the incomplete-redeploy hint, and `atlas apps rollback --yes`
  restores; `systemctl stop` is clean within `TimeoutStopSec`; logs),
  `cleanup` (delete keeps volumes).
- `scripts/vm-validation.sh report` removes the token from the
  artifacts (it should never be there), and writes the PASS/FAIL table
  to the job summary. The `vm-validation-<run>` artifact (7 days) holds
  the transcript, the guest serial console, journald for `docker` and
  `atlas-controller` across both boots, `docker ps -a`, listeners and
  iptables rules.

If the summary says **BLOCKED**, the VM could not be booted (for
example no KVM and TCG too slow for the 45-minute step bound, QEMU
tools missing, or no SSH within the boot bound). That is not a pass.
An image signature or checksum mismatch, a failed download, or a
missing `dist/` is reported as **FAIL**, because it is an integrity or
build problem, not missing infrastructure. Ubuntu prunes old release
directories eventually; when the pinned one disappears, update
`CLOUD_RELEASE` and `CLOUD_IMAGE_SHA256` in `scripts/vm-validation.sh`
from the new directory's signed `SHA256SUMS`.

Never run either script on a development machine or a real server.

## Running locally

Never mark Docker Desktop. The guard refuses it anyway, so marking it
achieves nothing except confusing the next reader.

### (a) Recommended: a disposable Linux VM

Use any throwaway VM (multipass, UTM, a cloud VM) with Docker Engine,
Go, and the repository checked out inside the VM:

```bash
echo '{"labels":["atlas.test.disposable=true"]}' | sudo tee /etc/docker/daemon.json  # merge if the file exists
sudo systemctl restart docker
ATLAS_TEST_DOCKER_HOST=unix:///var/run/docker.sock scripts/integration-test.sh all
```

Everything runs in one kernel, so paths and loopback match and no extra
constraints apply. Recreate the VM, or at least its Docker data, when a
run leaves resources behind.

### (b) Colima or Lima from macOS (alongside Docker Desktop)

This works with constraints. Use a dedicated profile so the dev
daemon's state is never shared:

```bash
colima start atlas-it   # then edit ~/.colima/atlas-it/colima.yaml:
#   docker:
#     labels: ["atlas.test.disposable=true"]
colima restart atlas-it
mkdir -p "$HOME/.cache/atlas-it"   # ATLAS_TEST_TMP_ROOT must exist
ATLAS_TEST_DOCKER_HOST=unix://$HOME/.colima/atlas-it/docker.sock \
ATLAS_TEST_TMP_ROOT=$HOME/.cache/atlas-it \
scripts/integration-test.sh isolated
```

- The marker goes in the Colima daemon config, never in Docker Desktop.
- `ATLAS_TEST_TMP_ROOT` must be under a directory the VM mounts. By
  default that is your home directory; macOS `$TMPDIR` (`/var/folders`)
  is not mounted. The bind-mount probe catches this case.
- **Shared tier:** Lima forwards the VM's `127.0.0.1:8080` to the Mac's
  `127.0.0.1:8080`, where the dev `atlas-proxy` normally listens. Stop
  the dev proxy first (`docker stop atlas-proxy` on the Desktop
  context, an owner decision). Otherwise the script refuses with exit 2.
- Delete and recreate the profile (`colima delete atlas-it`) to get a
  clean daemon.

#### Reusable `atlas-test` profile that coexists with a running Atlas

Variant (b) above forwards port 8080 to the Mac, which collides with a live
`atlas-proxy`. This variant avoids the collision without stopping anything:
the VM has **no host mounts and no port forwarding**, and the tests run
**inside the VM**, where loopback and paths match (as in variant (a)).
Verified on Apple Silicon with Colima 0.10 (vz) and Docker Desktop running
a live Atlas.

One-time setup:

```bash
brew install colima            # do not run `brew services start colima`
colima start --profile atlas-test --arch aarch64 --vm-type vz \
  --cpus 2 --memory 4 --disk 20 --mount none --port-forwarder none --runtime docker
docker context use default     # colima switches the CLI context; put it back
# mark the daemon: in ~/.colima/atlas-test/colima.yaml replace `docker: {}` with
#   docker:
#     labels:
#       - atlas.test.disposable=true
colima restart --profile atlas-test
docker context use default
```

Verify the daemon before every session, addressing it explicitly (never rely
on the active context or `DOCKER_HOST`):

```bash
S=unix://$HOME/.colima/atlas-test/docker.sock
docker --host "$S" info --format 'name={{.Name}} os={{.OperatingSystem}} id={{.ID}} labels={{json .Labels}}'
# expect name=colima-atlas-test, Ubuntu, labels containing atlas.test.disposable=true
colima ssh -p atlas-test -- ls /Users        # expect: No such file or directory
```

Install Go in the VM once (match `go.mod`; verify the tarball's SHA-256 from
go.dev/dl) and copy the tree in without mounting it:

```bash
git archive --format=tar HEAD | colima ssh -p atlas-test -- bash -c 'rm -rf ~/atlas && mkdir ~/atlas && tar -C ~/atlas -xf -'
colima ssh -p atlas-test -- bash -lc 'export PATH=/usr/local/go/bin:$PATH; cd ~/atlas && \
  ATLAS_TEST_DOCKER_HOST=unix:///var/run/docker.sock scripts/integration-test.sh all && \
  ATLAS_TEST_DOCKER_HOST=unix:///var/run/docker.sock scripts/e2e-test.sh'
```

`ATLAS_TEST_DOCKER_HOST` is the VM's own socket, so the guard sees the
marked daemon and every other daemon is unreachable from the test process.

Stop when done (keeps the profile and its images; `colima delete atlas-test`
gives a clean daemon):

```bash
colima stop --profile atlas-test
docker context show            # confirm the original context is unchanged
```

To exercise a server that is not nginx, build a small image inside the VM
(`colima ssh -p atlas-test -- docker build ...`) and deploy it with a
temporary integration test, as was done for uvicorn in the readiness fix.

### (c) docker:dind on the dev daemon: owner-approved only, not recommended

A `docker:dind` container needs `--privileged` on the development
daemon. That conflicts with the project's least-privilege rule, so it
requires explicit owner approval. If approved:

- The tests and the script must run **inside the dind container's
  network namespace**, for example from a second container started with
  `--network container:<dind>`. Loopback ports published by dind are
  not on the Mac's loopback.
- The checkout and the temp root must be mounted at **identical paths**
  into dind and into the test container, so that `t.TempDir()` paths
  resolve in both.
- Do not publish the dind port 8080 (or the dind Docker API) to the
  host. Expose the inner daemon only as a unix socket on a shared
  volume (`ATLAS_TEST_DOCKER_HOST=unix:///shared/docker.sock`).
- Start dind with `--label atlas.test.disposable=true` as a dockerd
  argument.
- Removing the dind container and its volume is a destructive action on
  the dev daemon, so it needs owner approval too.

## Troubleshooting

| Symptom | Cause | Fix |
|---|---|---|
| exit 3, `lacks engine label atlas.test.disposable=true` | daemon not marked | add the label to that daemon's `daemon.json`/Colima config and restart it; confirm with `docker info --format '{{json .Labels}}'` |
| exit 3, `is Docker Desktop` | pointed at Desktop | use a VM or Colima profile; Desktop is never accepted |
| exit 3, `cannot reach daemon` | wrong socket or daemon stopped | check the socket path in `ATLAS_TEST_DOCKER_HOST` |
| exit 2, `must be a unix:// socket path` | tcp/ssh/npipe host | use the daemon's unix socket (forward it locally if remote) |
| exit 2, `127.0.0.1:8080 is already accepting connections` | dev `atlas-proxy` or another service | `lsof -nP -iTCP:8080 -sTCP:LISTEN` (macOS) / `ss -ltnp` (Linux); free the port or run `isolated` |
| exit 2, `bind-mount probe failed` | daemon cannot see the temp path | set `ATLAS_TEST_TMP_ROOT` under a path shared with the daemon |
| exit 2, `cannot create run dir under …` | `ATLAS_TEST_TMP_ROOT` missing or not writable | `mkdir -p` it first; nothing is created elsewhere |
| exit 2, `docker pull ... failed 3 times` | Docker Hub rate limit or no network | wait, or `docker login` inside the disposable environment (the script itself uses an empty `DOCKER_CONFIG`; pre-pull the image instead) |
| exit 4, `daemon is not clean` | leftover `atlas-*` resources from an earlier run or real use | recreate the disposable daemon. The script never removes them |
| exit 4, `LEAKED resources` | a test did not clean up | fix the test's `t.Cleanup` (by ID); recreate the daemon |
| exit 1, `unexpected SKIP` / `zero PASS` / `SKIP not caused by the shared-tier gate` / set diff | gate or prerequisite skipped a test, or a test was renamed | read the `-v` log; every listed `…Integration` test must actually run, and isolated-tier skips must come from `requireSharedAtlasEnv` |
| exit 130 / 143 | interrupted (Ctrl-C, CI cancel) | the child was stopped and recorded init IDs removed; tests killed mid-run can leak (then exit 4): recreate the daemon |
| `refusing … CLI and SDK target different daemons` | docker CLI resolves to another daemon or context | the script pins `--host` and `DOCKER_CONFIG`; check for a `docker` wrapper or alias on `PATH` |
| client/server API version error | old docker CLI against a newer daemon (or the reverse) | the script prints CLI and server versions; upgrade the CLI in the disposable environment |
| panic `test using t.Setenv … can not use t.Parallel` | the guard sets `DOCKER_HOST` via `t.Setenv` | integration tests must not call `t.Parallel()` |
