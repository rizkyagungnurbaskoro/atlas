# Atlas operational readiness (MVP release)

What an operator can rely on, what they must do themselves, and what
Atlas does not cover. Applies to `mvp/m12-release-hardening` (PR #19,
stacked on PRs #9–#18). Install steps are in [install.md](install.md),
day-to-day operation in [runtime.md](runtime.md).

## Supported environment

| Item | Requirement | Verified on |
|---|---|---|
| OS | Linux with systemd (production); macOS with Docker Desktop or Colima (development only) | CI: Ubuntu 24.04 (GitHub-hosted) |
| Docker Engine | 28.0 or newer (claimed; only 28.0.4 is tested) | CI: 28.0.4, cgroup v2. Not tested: 29.x, cgroup v1, rootless Docker, userns-remap |
| Go (build from source) | the `go` line in `go.mod` | CI and local: go1.27.x |
| Architectures | `linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64` binaries from `scripts/build.sh` | All four cross-built on CI; **runtime tested on linux/amd64 only**. The proxy image pin is a multi-arch index |
| Host trust | One operator. No untrusted local users | — |

## What survives what

| Event | Apps | Proxy and routes | Controller (API) | Evidence |
|---|---|---|---|---|
| App process crash | Restarted by Docker (`unless-stopped`, back-off) | Nginx re-resolves the new IP within 10s | Unaffected | `TestRuntimeAppCrashRecoveryIntegration` (CI) |
| Proxy restart | Unaffected | Routes kept; a stopped upstream does not stop the other routes | Unaffected | `TestRuntimeProxyRestartWithStoppedUpstreamIntegration` (CI) |
| Docker daemon restart or host reboot | Running apps return; stopped apps stay stopped | Returns with its last configuration; reconciled when the controller starts | Returns only if installed as the systemd unit in runtime.md | `TestRuntimeRestartPolicyIntegration` (CI); a full reboot is **not** tested on CI |
| Controller crash or SIGKILL, no redeploy running | Unaffected (no controller in the data path) | Unaffected; reconciled at the next start | `Restart=on-failure` in the unit (a crash or SIGKILL; a clean exit 0 after an external SIGTERM is **not** restarted) | Design (ADR-0002, ADR-0004) |
| Controller SIGKILL during a redeploy | **App down or unverified** until a manual action: left in D2–D6 (for example D5: previous stopped, unverified candidate running). Nothing repairs it automatically | Unaffected | The next start logs the state and the exact command | e2e on CI: SIGKILL in the gate → D5 → restart → hint → `atlas apps rollback` restores the same container ID, env and volume marker; every D-state on the fake engine (`TestRollbackAppFromEveryState`) |
| Controller SIGTERM, idle | Unaffected | Unaffected | Drains, exits 0 | e2e on CI: exit 0 after 1s |
| Controller SIGTERM during a redeploy | An uncommitted redeploy is canceled at drain start and rolled back (previous version restored, CLI exit 1); a commit already under way completes; new redeploys get 503. D2–D6 remain only if Docker hangs more than about 60s during the rollback, an F4 stop runs more than about 25s past the signal, or a second signal/SIGKILL ends the process | Unaffected | Reports a leftover state at the next start | e2e on CI (120s gate, longer than the drain: rolled back and controller exit 0 within 45s); unit `TestRunServerShutdownCancelsRedeployGateAtDrainStart`, `TestRedeployRefusedWhileShuttingDown`, `TestRedeployShutdownDuringPrepareReportsNothingChanged`, `TestRunServerShutdownDoesNotCancelManualRollback`, `TestNewServerShutdownSignalsRedeploys`, `TestRunServerShutdownDuringRedeployGateRollsBack`, `TestRunServerShutdownBoundsSlowRedeployRollback` |
| Failed redeploy (readiness) | Previous container restored automatically (same ID). **Volume data is not rolled back**: whatever the failed version wrote stays | Routes back to the previous version | — | e2e and `TestRedeployRollbackOnFailedReadinessIntegration` (CI) |
| Proxy down during a redeploy | Readiness is `unknown`, so every redeploy rolls back until the proxy is back | Down | — | Unit (`TestRedeployStreamRollsBackUnlessReady`); recover the proxy with `atlas init` |
| Hardening problem that appears after commit | **Cannot be rolled back by Atlas** (previous container removed at commit) | — | — | runtime.md "Container runtime hardening" |
| Delete | Container removed; named volumes kept | Route removed at the next sync | — | e2e (CI) |

## Operator responsibilities

1. **Run the controller as the systemd unit** in
   [runtime.md](runtime.md), under a dedicated `atlas` service user in
   the `docker` group. Membership of the `docker` group is
   root-equivalent.
2. **Always set `ATLAS_API_TOKEN`.** It must be 32–512 characters
   (`openssl rand -hex 32`), kept in a 0600 environment file. The
   controller refuses to start without it unless
   `ATLAS_API_AUTH=disabled` is set.
3. **Run only one controller per host.** Two controllers on different
   ports keep deploys safe (Docker name uniqueness), but lose the
   per-app busy guarantee, and their proxy activations can interleave.
   This is now enforced: a second controller exits with
   `another Atlas controller is running: …` before contacting Docker
   ([ADR-0011](adr/0011-single-controller-lock.md), runtime.md
   "One controller per host"). The lock is per host for the service and
   per user for ad-hoc runs; it cannot stop two hosts from sharing one
   Docker daemon, so do not do that.
4. **Avoid stopping the controller during a redeploy.** With the
   shutdown-safe redeploy (#23) a normal stop (SIGTERM, `systemctl
   stop`) rolls an uncommitted redeploy back within the drain. A second
   signal, SIGKILL, or a hung Docker daemon can still leave the app
   mid-redeploy. Then follow the hint the controller logs at its next
   start. In states
   D2–D6 (D7, changed outside Atlas, is refused and needs manual
   inspection), `atlas apps rollback <name> --yes` restores the previous
   container. Accepting the new version with
   `atlas apps delete <name>_previous --yes` is safe **only in D5** (the
   new version is running and you checked it); in D2, D3, D4 or D6 it
   discards the last working version.
5. **Put a TLS reverse proxy in front** if apps must be reachable from
   other machines. Atlas serves apps on `127.0.0.1` only and has no TLS.
   The front proxy must preserve the `Host` header.
6. **Back up named volumes** yourself, especially before a redeploy
   that migrates data. Atlas never removes volumes, but it has no backup,
   and a rollback restores the previous container only: the data stays
   as the failed version left it.
7. **Keep `atlas-proxy` running.** Redeploy readiness is probed from
   inside the proxy, so while it is stopped every redeploy rolls back.
   `atlas init` starts it again. The first `atlas init` pulls the pinned
   proxy image from Docker Hub; air-gapped hosts must pre-load it.
8. **Watch disk space** on `/var/lib/docker`. There are no per-app disk
   quotas.
9. **On cloud VMs, block app egress to the metadata service** with a
   `DOCKER-USER` rule (example in runtime.md).
10. **Pin your app images by digest** if you need repeatable deploys.
   Deploys and redeploys use the cached image for a tag.

## Upgrades

- Build or obtain the new binaries and replace them. Run `atlas init`
  as the `atlas` user with the same `ATLAS_HOME` and
  `DOCKER_HOST=unix:///var/run/docker.sock` (install.md, Upgrade), then
  restart the unit. Running apps and the proxy are not touched.
- **M12 changes on upgrade:**
  - The controller needs a token, or the explicit opt-out.
  - Apps adopt the runtime hardening at their next deploy or redeploy.
  - An existing `atlas-proxy` keeps its legacy image and settings, and
    `atlas init` prints warnings. Adopting the pin and the hardening
    means recreating the proxy by hand (runtime.md, "Recreating the
    proxy"). That removes only the proxy container; routes are rebuilt
    by reconciliation.
- **Changing the proxy pin:** bump the tag and digest together in one
  PR, and append the old pin to the legacy list. CI integration and e2e
  must pass (ADR-0010 amendment).

## Observability

- **Controller log** (journald under systemd): configuration, auth
  state, `Atlas Controller listening on`, sync results, readiness
  outcomes, incomplete-redeploy hints. No secrets or env values are
  logged; request references are quoted.
- **`GET /proxy/status`** (with the token): last sync, consecutive
  failures, routes, syncing.
- **`atlas apps logs <name>`**: app logs (json-file, bounded per
  container).
- **Not provided:** metrics, alerting, audit log, central log shipping.

## Not ready for (needs new design)

- Serving apps beyond loopback without an operator-provided front
  proxy, or with TLS terminated by Atlas.
- Several operators, or roles. The API has one shared token, no audit
  log and no rate limiting.
- Isolating tenants from each other (network per app, user namespaces,
  disk quotas).
- High availability, or more than one host.
- Signed, published releases (owner decision, ADR-0010).
