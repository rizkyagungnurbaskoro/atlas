# Atlas release readiness (MVP)

Status as of 2026-11-25. The release candidate is the tip of draft PR #19
(`mvp/m12-release-hardening`), which is stacked on draft PRs #9–#18.
Nothing is merged or published; both need owner approval.

Companion documents:
[security-audit.md](security-audit.md),
[architecture-audit.md](architecture-audit.md),
[operational-readiness.md](operational-readiness.md),
[mvp-progress.md](mvp-progress.md).

## Decision

| Release tier | Verdict | Restrictions or blockers |
|---|---|---|
| Local technical alpha (the owner's own machine) | **GO** after the stack is merged | None beyond the trust model below |
| Private invited beta (invitees run it on their own single-operator Linux hosts) | **CONDITIONAL GO** | See [Beta conditions](#beta-conditions) |
| Public single-host self-hosted MVP | **NO-GO** | See [Public release blockers](#public-release-blockers) |
| Commercial production hosting | **NO-GO** | Needs new architecture (multi-user auth, tenant isolation, TLS ingress, HA, backups, observability) |

**FINAL ATLAS RELEASE VERDICT (first public self-hosted release): NO-GO.**
Atlas is a **CONDITIONAL GO** for a private invited beta, and a GO for
local technical alpha use.

No P0 or P1 finding is open. The public release is blocked by:

- owner decisions that are still pending: merging, publishing and
  signing a release, a licence and a security-disclosure policy;
- verification that has not been done: a real-host reboot under
  systemd;
- one P2 code defect still open: the shutdown/rollback window (R-1);
- documented limitations a public user would hit: loopback-only
  serving with no TLS.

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
| Fresh-host install following install.md | Documented | **Partly**: the e2e builds and runs the binaries on a fresh runner, but not as a systemd service under a dedicated user |
| govulncheck, actions pinned by SHA, read-only workflow permissions, runner guard | Yes | CI |

## Evidence

CI on the PR #19 head. The final run is recorded in
[mvp-progress.md](mvp-progress.md); the most recent fully green run at
the time of writing is `2a70cde`:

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

Local, on the merged tree (macOS, go1.27.4, Docker never contacted): the
same Go checks pass, and govulncheck reports no vulnerabilities.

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
| R-1 | P2 | A controller shutdown during a redeploy can cut off the rollback (about 25s after the drain expires, `cmd/controller/shutdown.go`) | The app is left in D2–D6 until a manual `atlas apps rollback` | Wait for in-flight redeploy settlements before closing the Docker manager; for now, documented | go-engineer | Public |
| R-2 | P2 | Host reboot and systemd recovery not verified on a real host | Boot ordering, `Restart=` and sandbox directives unproven | Run the documented install on a disposable Linux VM and reboot it; record the result | platform-engineer | Public |
| R-3 | P2 | Apps are served on loopback only and Atlas has no TLS | Public users must run their own TLS front proxy | Owner decision on the non-loopback opt-in (ADR-0007), plus front-proxy guide | owner + architect | Public |
| R-4 | P2 | No published, signed release | Users must build from source; checksums prove integrity, not origin | Owner approval for release publishing and signing (ADR-0010) | owner | Public |
| R-5 | P2 | Hardening problems that appear only after commit cannot be rolled back by Atlas | A redeploy that passes readiness but fails under load stays broken until redeployed with a fix | Documented, with a pre-upgrade check. Later: keep the previous container after the first hardened redeploy, or a per-app opt-out ADR | architect | Beta (documented) |
| R-6 | P2 | Only one controller should run, but nothing enforces it | Two controllers lose the busy guarantee | Startup `flock`; documented for now | go-engineer | Public |
| R-7 | P2 | No isolation between apps, egress to cloud metadata, no disk quotas | One app can reach or starve another | Documented with `DOCKER-USER` example; per-app networks need an ADR | architect | Commercial |
| R-8 | P2 | A hex-only app reference (for example `a`, `cafe`) that matches no container name falls back to a Docker ID-prefix match, so Atlas can act on another app (after a delete, on a typo). Found by the reviewer (F1) | An operator command stops or deletes the wrong app (volumes are kept) | Refuse with 404 when the resolved container is neither `<ref>` nor `<ref>_previous`. Fix in progress, see [mvp-progress.md](mvp-progress.md#independent-review) | go-engineer | Public; beta (avoid hex-only names until fixed) |
| R-9 | P3 | Apps not redeployed since M12 run unhardened, with no warning | Operators may assume hardening | Add hardening gaps to `atlas apps inspect` | go-engineer | — |
| R-10 | P3 | Legacy proxy-pin list depends on a manual step when the pin changes | `atlas init` refuses a proxy created from an intermediate pin | Release checklist item, plus a test | platform-engineer | — |
| R-11 | — | (Closed: `atlas apps logs` is now checked by the e2e) | — | — | — | — |
| R-12 | P3 | Lifecycle and rollback CLI output does not show `proxy_sync` | A failed sync is visible only in the API, the logs and `/proxy/status` | Print it (additive) | go-engineer | — |
| R-13 | P3 | `infra/nginx/*` is stale; `cmd/proxycheck` mutating flags; Docker types in `cmd/controller/reconcile.go`; one-shot startup scan | Maintainability | Backlog | architect | — |
| R-14 | P3 | No Dependabot or Renovate, and govulncheck runs only on PRs and pushes | A vulnerability disclosed after a release goes unnoticed until the next PR | Owner decision on Dependabot (it opens PRs automatically); a scheduled govulncheck workflow | owner + platform-engineer | — |
| R-15 | P2 | No licence (README: "To be determined") and no `SECURITY.md` disclosure policy. Found by the reviewer (F2) | A public release cannot legally be used or redistributed, and reporters have no channel | Owner chooses a licence and a disclosure contact | owner | Public; beta (give invitees usage terms) |
| R-16 | P3 | OpenTelemetry contrib `otelhttp` v0.60.0 runs with otel v1.47.0 (indirect, pulled in by the Docker SDK). Found by the reviewer (F6) | Builds, tests and govulncheck pass; possible skew | Bump with the next Docker SDK update | go-engineer | — |

## Beta conditions

1. The owner merges PRs #9–#19 in order, using merge commits (plan in
   [mvp-progress.md](mvp-progress.md#integration-plan)), and CI on
   `main` is green afterwards.
2. Invitees run Atlas on hosts where they are the only operator, from a
   source build of the merged `main` (no published binaries exist).
3. Invitees receive usage terms from the owner (R-15), the trust model above and the residual risks in
   [security-audit.md](security-audit.md) and
   [operational-readiness.md](operational-readiness.md). Specifically:
   - no TLS;
   - loopback only;
   - no backups;
   - rollback does not restore data;
   - do not stop the controller during a redeploy;
   - deleting `<app>_previous` is safe only in D5.
4. Invitees deploy only images they trust, and test them under the
   hardening policy first (runtime.md).
5. Recommended: run the R-2 VM install and reboot once before inviting,
   because invitees will follow the systemd path exactly. Otherwise,
   tell them it is unverified.

## Public release blockers

To move the public tier to CONDITIONAL GO:

1. Owner approvals: merge the stack; decide publishing and signing (R-4),
   the serving model (R-3), and a licence plus `SECURITY.md` (R-15).
2. Close R-1 (shutdown versus rollback) in code, with a test. R-8 must
   be fixed with a test (in progress).
3. Close R-2: a recorded install, reboot and recovery run on a
   disposable Linux VM, following install.md exactly.
4. Close R-6, or state the single-controller limit prominently in the
   README.
5. ADR status: the owner marks the ADRs Accepted after the amendments
   (see architecture-audit.md).
6. A release-candidate run of the checklist below on the merged `main`.

## Release candidate checklist

Run on the merged `main` commit that would be tagged.

- [ ] PRs #9–#19 merged in order with merge commits; `main` tree equals
      the tested PR #19 tree.
- [ ] `ci`, `integration` and `build` workflows green on that `main`
      commit (not only on the PR heads).
- [ ] govulncheck clean on the release toolchain (CI log shows the Go
      version).
- [ ] `nginx -v` recorded for the proxy pin, and the legacy list
      contains every pin ever shipped.
- [ ] `scripts/build.sh` reproducible: two builds give identical
      `SHA256SUMS`.
- [ ] Fresh-VM install following install.md exactly, as the `atlas`
      service user under systemd; reboot; apps, proxy and controller
      come back; `/proxy/status` healthy.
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
