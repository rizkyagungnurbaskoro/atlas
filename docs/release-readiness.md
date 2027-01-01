# Atlas release readiness (MVP)

Status as of 2026-11-26. `main` is `0ff5e61` (M1–M12, PRs #9–#19,
merged). The v0.1.0 candidate is `main` plus six stabilization draft
PRs (#20–#25). Merged in that order (#20, #24, #23, #22, #21, #25) they
apply cleanly, and the combined tree passes every check (draft PR #26,
do-not-merge). The stabilization PRs need the owner's merge; nothing is
published.

Companion documents:
[security-audit.md](security-audit.md),
[architecture-audit.md](architecture-audit.md),
[operational-readiness.md](operational-readiness.md),
[mvp-progress.md](mvp-progress.md),
[proposals/license-and-distribution.md](proposals/license-and-distribution.md).

## Decision

| Release tier | Verdict | Restrictions or blockers |
|---|---|---|
| Local technical alpha (the owner's own machine) | **GO** | None beyond the trust model below |
| Private invited beta (invitees run it on their own single-operator Linux hosts) | **CONDITIONAL GO** | Merge #20–#25, then [Beta conditions](#beta-conditions): usage terms (R-15) and the trust model |
| Public single-host self-hosted MVP (first public release: v0.2.1, which includes the internal v0.1.0 CLI and Controller baseline) | **CONDITIONAL GO: no engineering blocker remains; not publishable until the owner decisions are made** | [Public release conditions](#public-release-conditions): licence and `SECURITY.md` (#37), private vulnerability reporting enabled, publishing and signing, the release-candidate checklist on `main` |
| Commercial production hosting | **NO-GO** | Needs new architecture (multi-user auth, tenant isolation, built-in TLS ingress, HA, backups, observability) |

No P0 or P1 finding is open. Every P2 engineering item that blocked the
public tier is fixed in a draft PR and verified on CI:

- R-1, shutdown versus rollback: #23;
- R-2, VM install and reboot: #21;
- R-6, single controller: #22.

What remains for v0.1.0 is owner decisions (R-3 confirmation, R-4,
R-15, ADR acceptance) and the final checklist run on the merged `main`.

## Trust model (applies to every tier)

- One operator per host. No untrusted local users. Docker access is
  root-equivalent.
- The controller API is loopback-only and requires a token by default.
- Apps are published on `127.0.0.1` only. Reaching them from other
  machines needs an operator-run TLS reverse proxy.
- App images run hardened but are not isolated from each other (one
  shared bridge network, no disk quotas, root inside containers unless
  the image says otherwise).
- Atlas has no backups. A rollback restores containers, never volume
  data.

## Implemented vs verified

The tiers are: **CI-real**, run on CI's disposable Docker daemon;
**unit**, hermetic tests with fakes; **doc**, documented only.

| Capability | Implemented | Verified by |
|---|---|---|
| Build, version metadata, deterministic cross-build, checksums | Yes | CI-real (`build` workflow: two builds on the same runner give identical `SHA256SUMS`; this shows determinism in one environment, not reproducibility across machines) |
| `atlas init` (twice, idempotent), pinned and hardened proxy | Yes | CI-real (e2e, `TestProxyHardeningIntegration`; `nginx/1.30.8` recorded) |
| Fail-closed API auth, explicit `ATLAS_API_AUTH=disabled` opt-out | Yes | unit (`TestLoadAuthConfig`, `TestRunRefusesMissingTokenBeforeDocker`); CI-real e2e (401 without and with a wrong token); binary checked by hand by the lead (output recorded in [mvp-progress.md](mvp-progress.md#independent-review)) |
| Host allowlist and browser refusal | Yes | unit; CI-real e2e (non-loopback `Host` → 403) |
| Deploy, route, inspect, list | Yes | CI-real e2e (`Readiness: ready`, 200 through the proxy, `apps list`, `apps inspect`) |
| Logs (`atlas apps logs`) | Yes | unit (`TestGetAppLogsReadsInspectedID`); CI-real e2e (the app's access-log line for the proxied `GET /`) |
| Stop, start, restart with readiness | Yes | CI-real e2e (404 after stop, 200 after start and restart) |
| App runtime hardening (caps, no-new-privileges, PID limit, no swap) | Yes | CI-real (`TestAppContainerHardeningIntegration`, `TestAppHardeningCompatibilityIntegration` with redis; e2e `NoNewPrivs: 1`) |
| Redeploy (success keeps volume data, previous removed) | Yes | CI-real e2e and `TestRedeployReplacesAppIntegration` |
| Failed redeploy rolls back automatically | Yes | CI-real e2e (exit 1, same container ID, data intact) and `TestRedeployRollbackOnFailedReadinessIntegration` |
| Interrupted redeploy (controller SIGKILL) recovered with a manual rollback | Yes (manual) | CI-real e2e: SIGKILL in the gate → D5 on the daemon → restart → exact hint → `atlas apps rollback` restores the same ID, env and marker. Every D-state: unit |
| SIGTERM during a redeploy (gate ends within the drain) | Yes | CI-real e2e (rollback, controller exit 0, proxy serves without the controller) |
| SIGTERM during a redeploy (drain expires) | Yes, with a known window | unit only (`TestRunServerShutdownBoundsSlowRedeployRollback`) |
| Delete keeps volumes | Yes | CI-real e2e |
| Proxy reconciliation (startup, periodic, on change) | Yes | CI-real (`TestProxyReconcileRepairsDriftIntegration`, `…SkipsInvalidRoute…`), e2e `/proxy/status` |
| Crash restart of apps and proxy | Yes | CI-real (`TestRuntimeAppCrashRecoveryIntegration`, `TestRuntimeProxyRestartWithStoppedUpstreamIntegration`) |
| Host reboot, systemd unit start at boot | Documented | **Not verified** (no VM reboot test) |
| Fresh-host install following install.md | Documented | **Partly**: the e2e builds and runs the binaries on a fresh runner, but not as a systemd service under a dedicated user. install.md was corrected afterwards (`DOCKER_HOST` for `atlas init`); that correction has not been run on a host |
| govulncheck, actions pinned by SHA, read-only workflow permissions, runner guard | Yes | CI |

## Evidence

CI on the PR #19 head. The final run is recorded in
[mvp-progress.md](mvp-progress.md). The final candidate head, `192ef17`,
is fully green (CI merge ref of `192ef17` into `ee40f70`; saved run logs
for ci `45634194763`, integration `45634194751`, build `45634194894`):

- `ci` workflow:
  - gofmt, `go mod verify`, `go mod tidy -diff`, vet, build;
  - `go test -shuffle=on` and `go test -race`;
  - **govulncheck v1.9.0: "No vulnerabilities found."** on go1.27.4.
- `integration` workflow:
  - GitHub-hosted runner guard;
  - shellcheck (warning level);
  - guard self-test: every entry point refuses an unmarked daemon;
  - pinned image recorded as `nginx/1.30.8`;
  - integration, isolated phase: 2 passed, 28 skipped by design;
  - integration, shared phase: **30 of 30 passed**;
  - **e2e: PASS**.
- `build` workflow: cross-build and checksum verification passed.

Local run at commit `192ef17`, tree `d784c4a`, go1.27.4 darwin/arm64,
with `DOCKER_HOST` pointing at a nonexistent socket so Docker is never
contacted:

- gofmt clean; `go mod verify` and `go mod tidy -diff` pass;
- vet and build pass;
- `go test`, `-race` and `-shuffle=on` pass on all 8 test packages;
- govulncheck: no vulnerabilities;
- `bash -n` passes on both scripts.

The govulncheck gate caught a real problem during M12. GO-2026-6859 is
an HTTP/1 server crash in Go 1.27.3's `net/http` (a `MaxBytesReader`
header race) that the controller's request path can reach. Fixed by
requiring Go 1.27.4.

**Integrated tree.** Merging #9 → #19 into `main` in order with merge
commits, simulated in an isolated worktree, produces a tree identical to
the PR #19 head (`git rev-parse HEAD^{tree}` equal). CI on the PR #19
head therefore covers exactly what `main` will contain, provided nothing
else is merged into `main` first.

## Open findings (release-blocker backlog)

Fixed findings are listed with their tests in
[security-audit.md](security-audit.md) and
[architecture-audit.md](architecture-audit.md). Still open:

| ID | Sev | Finding | Impact | Recommended action | Owner | Blocks |
|---|---|---|---|---|---|---|
| R-1 | — | (Fixed in **#23**, pending merge: shutdown cancels uncommitted redeploys at drain start, so the rollback runs inside the drain with its full budget; new redeploys get 503. Verified on CI's real daemon: a SIGTERM during a 120s gate makes the controller exit 0 after 4s, with "Previous version restored." and the same container and volume marker. Remaining manual cases are in ADR-0005: hung Docker, a slow stop, a second signal or SIGKILL) | — | — | go-engineer | — |
| R-2 | — | (Verified by **#21**, pending merge: a disposable Ubuntu 24.04 VM booted with QEMU and KVM inside a GitHub-hosted runner. It followed install.md and runtime.md as written, rebooted, and recovered. **All 10 phases PASS** on #21 (run 45739442566) and on the combined tree (run 45741414437): the unit started after Docker; the app, proxy and volume data came back; a deliberately stopped app stayed stopped; failed-redeploy rollback; SIGKILL then systemd restart then manual rollback; clean `systemctl stop`; the lock at `/run/atlas`. Docker Engine 29.10.1) | — | — | platform-engineer | — |
| R-3 | P2 | Apps are served on loopback only and Atlas has no TLS | Public users must run their own TLS front proxy | **Recommended v0.1.0 model, documented in #21** (runtime.md, *Serving apps to other machines*): an operator-managed TLS proxy (Caddy or nginx examples) forwarding to `127.0.0.1:8080` with `Host` preserved; DNS per app or a wildcard; firewall open only on 80/443. Owner to confirm the model and record ADR-0007 decision (a) as "not in v0.1.0". Known limitation: `X-Forwarded-Proto` is always `http` (an architect-proposed one-line `map` fix is backlog); no WebSockets | owner | Public (decision only) |
| R-4 | P2 | No published, signed release | Users must build from source; checksums prove integrity, not origin | Owner approval for release publishing and signing (ADR-0010) | owner | Public |
| R-5 | P2 | Hardening problems that appear only after commit cannot be rolled back by Atlas | A redeploy that passes readiness but fails under load stays broken until redeployed with a fix | Documented, with a pre-upgrade check. Later: keep the previous container after the first hardened redeploy, or a per-app opt-out ADR | architect | Beta (documented) |
| R-6 | — | (Fixed in **#22**, pending merge: a `flock(2)` lock taken before any Docker contact, ADR-0011. Verified on CI: a second controller on another port is refused with "another Atlas controller is running". In the VM journal the lock is held at `/run/atlas/controller.lock` after reboot and after a SIGKILL restart) | — | — | go-engineer | — |
| R-7 | P2 | No isolation between apps, egress to cloud metadata, no disk quotas | One app can reach or starve another | Documented with `DOCKER-USER` example; per-app networks need an ADR | architect | Commercial |
| R-8 | — | (Fixed in `3dc69da`: hex-only app names under 12 characters never resolve to another app; security-audit S-20) | — | — | — | — |
| R-9 | P3 | Apps not redeployed since M12 run unhardened, with no warning | Operators may assume hardening | Add hardening gaps to `atlas apps inspect` | go-engineer | — |
| R-10 | P3 | Legacy proxy-pin list depends on a manual step when the pin changes | `atlas init` refuses a proxy created from an intermediate pin | Release checklist item, plus a test | platform-engineer | — |
| R-11 | — | (Closed: `atlas apps logs` is now checked by the e2e) | — | — | — | — |
| R-12 | P3 | Lifecycle and rollback CLI output does not show `proxy_sync` | A failed sync is visible only in the API, the logs and `/proxy/status` | Print it (additive) | go-engineer | — |
| R-13 | P3 | `infra/nginx/*` is stale; `cmd/proxycheck` mutating flags; Docker types in `cmd/controller/reconcile.go`; one-shot startup scan | Maintainability | Backlog | architect | — |
| R-14 | P3 | No Dependabot or Renovate. **Scheduled scan addressed (pending review/merge):** `.github/workflows/govulncheck-scheduled.yml` runs govulncheck v1.9.0 weekly (Mondays 03:17 UTC) and on `workflow_dispatch`; it has not run yet | A disclosure can go unnoticed until the next successful scan: about a week if every run succeeds, longer if a run fails, is delayed or is disabled; dependency updates stay manual. GitHub runs schedules only from the default branch and disables them in a public repository after 60 days without activity | Still open: owner decision on Dependabot (it opens PRs automatically) | owner + platform-engineer | — |
| R-15 | P2 | Licence and disclosure policy. Found by the reviewer (F2). **Addressed by #37:** `LICENSE` (Apache-2.0, approved by the owner) and `SECURITY.md` (GitHub private vulnerability reporting, to be enabled once the repository is public; GitHub offers it only for public repositories) | Until reporting is enabled, reporters have no private channel | Owner enables private vulnerability reporting right after making the repository public | owner | Public |
| R-17 | P3 | Supported-environment claims are wider than tested. Runtime is tested on linux/amd64 and cgroup v2 only: Docker 28.0.4 (integration/e2e) and 29.10.1 (VM) | arm64 runtime, cgroup v1 (PID and swap limits), rootless Docker and userns-remap are unproven | Narrow the documented claims, or add a CI matrix | platform-engineer | — (recommended before public; see Public release conditions, item 3) |
| R-18 | P3 | Deleting `<app>_previous` checks only "managed and stopped"; the D5-only rule lives in the startup hint and the docs | An operator who ignores the hint can discard the last working version in D3, D4 or D6 (containers only; volumes kept) | Refuse with 409 unless `<app>` is owned and running, plus an ADR-0009 note | go-engineer + architect | — |
| R-19 | P3 | The reserved proxy port is hard-coded to 8080; the controller does not read `ATLAS_PROXY_ADDR`. **Addressed by H-1 (pending review/merge):** `loadControllerConfig` loads and validates `ATLAS_PROXY_ADDR` (`appaddr.LoadProxyAddr`, default `127.0.0.1:8080`) and `newServer` reserves its port instead of hard-coded 8080. Tests: `TestProxyPortReservedFromProxyAddr`, `TestLoadControllerConfigInvalidProxyAddrFailsClosed` | Custom proxy port is reserved and 8080 freed once configured | Done via `ATLAS_PROXY_ADDR` (not read from `atlas-proxy` container) | go-engineer | — |
| R-20 | P3 | The CLI decodes NDJSON events with no per-event size cap. **Addressed by H-1 (pending review/merge):** `cmd/atlas/stream.go` and `redeploy.go` decode via a bounded line reader (`maxStreamEventSize` = 1 MiB); oversized lines return `errStreamEventTooLarge` (`read deployment progress` / `read redeploy progress`, redeploy exits 2 with the manual check hint). Tests: `TestReadDeploymentStreamEventSizeCap`, `TestReadRedeployStreamEventSizeCap` | A hostile listener can no longer make the CLI buffer an event of any size | Done: line size capped at 1 MiB | go-engineer | — |
| R-21 | — | (Fixed, pending merge: deploy's existence check conflicts only on a container named exactly `<app>`, so a Docker ID-prefix match no longer answers 409 "already exists"; follows security-audit S-20. Test: `TestDeployExistenceCheckNeedsExactName`) | — | — | — | — |
| R-22 | P3 | `POST /deploy` timeout returns a generic 500; `DOCKER_HOST` accepts any scheme while contexts are limited to `unix://`; no server `ReadTimeout` (S-18); API over loopback TCP, not a 0600 Unix socket (S-17). **Partly addressed by H-1 (pending review/merge):** on `POST /deploy` only, deadlines (`context.DeadlineExceeded`, including when wrapped in `ErrImagePullFailed`, or the deploy `ctx` timeout) now map to `504 {"error":"Gateway Timeout"}` while every other endpoint keeps its previous status codes; `resolveDockerHost` refuses a non-`unix://` (or empty-path) `DOCKER_HOST` with a clear error not echoing the value; `newServer` sets `ReadTimeout` 30s alongside `ReadHeaderTimeout` 5s (`WriteTimeout` stays 0). Tests: `TestDeployTimeoutReturns504`, `TestResolveDockerHostRejectsUnsupportedScheme`, `TestNewServerTimeouts`. Still open: 0600 Unix socket API (S-17) | Remaining exposure is loopback port squatting (S-17) only | Unix socket API needs an ADR and owner approval (out of H-1 scope) | go-engineer + architect | — |
| R-23 | — | (Fixed in **#20**, pending merge: `TestAuthRejectionLog` failed CI run 45725010271 because `TestRunServerHandlerExitWaitIsBounded` leaked a blocked handler that logged later. The leak is fixed; assertions match only their own lines and still forbid the token anywhere) | — | — | go-engineer | — |
| R-24 | — | (Fixed in **#24**, pending merge: the CI gating audit could pass with nothing checked if a `go list` failed; each `go list` now fails the step) | — | — | platform-engineer | — |
| R-25 | P3 | Remaining reviewer P3s from the stabilization review: unsynchronised `captureLog` buffer in tests; `find` failure hidden in the audit loops; X-Forwarded-Proto `map` | Test robustness; HTTPS-redirecting apps behind a TLS proxy | Backlog | go-engineer + platform-engineer | — |
| R-16 | P3 | OpenTelemetry contrib `otelhttp` v0.60.0 runs with otel v1.47.0 (indirect, pulled in by the Docker SDK). Found by the reviewer (F6) | Builds, tests and govulncheck pass; possible skew | Bump with the next Docker SDK update | go-engineer | — |

## Beta conditions

1. The owner merges #20–#25 (in the order #20, #24, #23, #22, #21, #25;
   all merge cleanly), and CI on `main` is green afterwards.
2. Invitees run Atlas on hosts where they are the only operator, from a
   source build of `main` (no published binaries exist yet).
3. Invitees receive usage terms from the owner (R-15), the trust model
   above, and the residual risks in [security-audit.md](security-audit.md)
   and [operational-readiness.md](operational-readiness.md). In
   particular:
   - TLS only through their own front proxy (runtime.md);
   - no backups;
   - rollback restores containers, not data;
   - deleting `<app>_previous` is safe only in D5;
   - a second signal or SIGKILL during a redeploy needs a manual
     rollback.
4. Invitees deploy only images they trust, and test them under the
   hardening policy first (runtime.md).
5. Done: the VM install, reboot and recovery run (R-2) passed every
   phase on CI (#21, and the combined tree #26).

## Public release conditions

Engineering is complete once #20–#25 are merged. Publication still
requires:

1. **Owner decisions**:
   - a licence (R-15; options in
     [proposals/license-and-distribution.md](proposals/license-and-distribution.md));
   - enable GitHub private vulnerability reporting, the only channel in `SECURITY.md` (#37);
   - publishing and signing (R-4);
   - confirm the serving model (R-3);
   - make the repository public;
   - ADR acceptance ([architecture-audit.md](architecture-audit.md#adr-status-for-v010-stabilization-review-2026-11-26)).
2. The release-candidate checklist below, run on the merged `main`
   commit that would be tagged.
3. Recommended, not blocking: narrow the supported-environment claims
   (R-17), and fix the `X-Forwarded-Proto` limitation (R-3, R-25).

## Release candidate checklist

Run on the merged `main` commit that would be tagged.

- [ ] PRs #9–#19 merged in order with merge commits; `main` tree equals
      the tested PR #19 tree.
- [ ] `ci`, `integration` and `build` workflows green on that `main`
      commit (not only on the PR heads).
- [ ] govulncheck clean on the release toolchain (CI log shows the Go
      version).
- [ ] A scheduled govulncheck workflow exists (R-14), so a disclosure
      after the release is caught without waiting for a PR
      (`govulncheck-scheduled.yml`: confirm it is enabled and its latest
      run is green; Dependabot is still open).
- [ ] `nginx -v` recorded for the proxy pin, and the legacy list
      contains every pin ever shipped.
- [ ] `scripts/build.sh` reproducible: two builds give identical
      `SHA256SUMS`.
- [ ] The `vm-validation` workflow (install, reboot, recovery) passes
      every phase on that `main` commit (run it with `workflow_dispatch`
      once it is on `main`).
- [ ] Token required: the controller refuses to start without
      `ATLAS_API_TOKEN`.
- [ ] Release notes state the trust model, the residual risks, the M12
      compatibility changes and the upgrade steps (runtime.md
      "Upgrading an existing installation").
- [ ] Owner approval to publish, and the signing decision recorded.

## Independent review

The `reviewer` agent's independent assessment of the final
implementation, the evidence and this decision is recorded in
[mvp-progress.md](mvp-progress.md#independent-review), together with
any verdict changes made in response.
