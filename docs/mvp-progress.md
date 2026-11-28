# Atlas MVP progress record

This file lets any engineering session resume the MVP program without
reconstructing earlier conversations. Update it at each milestone
checkpoint. The repository and GitHub PRs are the source of truth; this
file summarizes them.

## How to resume

1. Read [engineering.md](engineering.md).
2. Read this file.
3. Run `git fetch origin`, `git status`, and list open PRs.
4. Continue with the first incomplete task in "Next implementation task".

## Ground rules (owner-approved program)

- Draft PRs only. The owner merges. Never push to `main`, force-push, or
  delete branches.
- Never run integration tests or destructive Docker commands against the
  owner's development daemon. Integration tests run only on CI's
  disposable runner (ADR-0001).
- Management stays loopback-only. Never publish releases or deploy
  publicly without approval.
- Commits use the owner's Git identity, with no AI attribution trailers.

## Baseline (merged to `main`)

| Item | PR | Merge commit |
|---|---|---|
| Engineering tooling setup | #1 | `9e5e302` |
| `atlas init` infrastructure | #2 | `c683c8d` |
| CI baseline | #3 | `b87e369` |
| Deploy network/cleanup fix | #4 | `a6b648a` |
| Disposable integration environment | #5 | `5f4d067` |
| M0 controller request hardening | #6 | `606f55f` |
| M5a optional API token auth | #7 | `6cf1fdc` |
| M2 Docker volume ownership | #8 | `f7d8945` |

`main` at program start: `f7d8945`.

## Branch strategy

PRs cannot be merged by the engineering session, and the milestones
depend on each other, so they form one linear stack. Each PR targets the
previous milestone's branch, which keeps its diff to that milestone
only. After the owner merges a PR, retarget the next PR to `main`.

```
main (f7d8945)
 └─ mvp/m1-reboot-safe-runtime        M1
     └─ mvp/m7-deployment-identity     M7
         └─ mvp/m3-proxy-reconciliation M3
             └─ mvp/m4-graceful-shutdown  M4
                 └─ mvp/m5b-configuration   M5b
                     └─ mvp/m6-app-reachability  M6
                         └─ mvp/m8-readiness        M8
                             └─ mvp/m9-redeploy-rollback M9
                                 └─ mvp/m10-packaging       M10
                                     └─ mvp/m11-docs-e2e         M11
                                         └─ mvp/m12-release-hardening M12
```

Use merge commits (not squash), so the stacked branches keep their SHAs.

## Milestones

| Milestone | Status | Branch | PR | Commits | Verification |
|---|---|---|---|---|---|
| M1 Reboot-safe runtime | **merged** 2026-11-26 as `2302f4a` | `mvp/m1-reboot-safe-runtime` | [#9](https://github.com/rizkyagungnurbaskoro/atlas/pull/9) | `aa2f769` `b4ae8bb` `6eb4dc9` `6d23cf5` `7b7e831` + review fixes | local suite pass; CI standard + integration pass (15/15 shared); reviewer: approve with minor changes, P2 fixed |
| M7 Deployment identity & concurrency | **merged** 2026-11-26 as `4ae4748` | `mvp/m7-deployment-identity` (base: M1 branch) | [#10](https://github.com/rizkyagungnurbaskoro/atlas/pull/10) | `b661fdc` `6c4b599` `c93d17a` `8529087` + review fixes | local suite pass; CI standard + integration pass (16/16 shared); reviewer: approve with minor changes, P2s fixed. Note: intermediate commit `b661fdc` does not build alone (tip does) |
| M3 Proxy reconciliation | **merged** 2026-11-26 as `dd65c9b` | `mvp/m3-proxy-reconciliation` (base: M7 branch) | [#11](https://github.com/rizkyagungnurbaskoro/atlas/pull/11) | `384936b` `ea09267` `9152ff4` `81b6298` `6f1f3e2` + review fixes | local suite pass; CI standard + integration pass (18/18 shared); reviewer: approve with minor changes, P2 (hung exec) fixed |
| M4 Graceful shutdown | **merged** 2026-11-26 as `5d19bad` | `mvp/m4-graceful-shutdown` (base: M3 branch) | [#12](https://github.com/rizkyagungnurbaskoro/atlas/pull/12) | `98c3ba3` `3c31db6` + review fixes | local suite pass; CI standard + integration pass (18/18 shared); reviewer: approve (P3 only; F1, F3, F4, F5 applied) |
| M5b Controller/CLI configuration | **merged** 2026-11-26 as `adcbd21` | `mvp/m5b-configuration` (base: M4 branch) | [#13](https://github.com/rizkyagungnurbaskoro/atlas/pull/13) | `77ad146` `df2ae2c` `834b2c0` `cb3bd8f` + review fixes | local suite pass; CI standard + integration pass (18/18 shared); reviewer: approve with minor changes (P3 only; all four applied) |
| M6 Application reachability (loopback-only scope) | **merged** 2026-11-26 as `792e0f2` | `mvp/m6-app-reachability` (base: M5b branch) | [#14](https://github.com/rizkyagungnurbaskoro/atlas/pull/14) | `7adbb35` `4391fb1` `cebe970` `b081dbe` `054397c` `0310699` + review fixes | local suite pass; CI standard + integration pass (19/19 shared); reviewer: approve with minor changes (P3-1..P3-5 applied) |
| M8 Readiness | **merged** 2026-11-26 as `26373bd` | `mvp/m8-readiness` (base: M6 branch) | [#15](https://github.com/rizkyagungnurbaskoro/atlas/pull/15) | `2e7d855` `4565f63` `9045cd2` `13bb7db` `5b80f34` + review fixes | local suite pass; CI standard + integration pass (22/22 shared, incl. 3 readiness tests on a real daemon); reviewer: approve with minor changes (P2-1 streaming-body false negative fixed; P3-1..P3-6 applied) |
| M9 Redeploy & rollback | **merged** 2026-11-26 as `0b0e042` | `mvp/m9-redeploy-rollback` (base: M8 branch) | [#16](https://github.com/rizkyagungnurbaskoro/atlas/pull/16) | `d06cd7e`..`2712379` + review fixes | local suite pass; CI standard + integration pass (27/27 shared); review: changes requested (P1-1, P2-1, P2-2) → fixed; re-review: approve with minor changes (P3-a, P3-b applied) |
| M10 Packaging & install | **merged** 2026-11-26 as `04bef8b` | `mvp/m10-packaging` (base: M9 branch) | [#17](https://github.com/rizkyagungnurbaskoro/atlas/pull/17) | `7ef1afc` `7b175df` `5187465` `ea66981` + review fixes | local suite pass; reproducible build; CI build + ci + integration pass (27/27); reviewer: approve with minor changes (install.md P2s and P3s applied) |
| M11 Docs & end-to-end validation | **merged** 2026-11-26 as `d553b70` | `mvp/m11-docs-e2e` (base: M10 branch) | [#18](https://github.com/rizkyagungnurbaskoro/atlas/pull/18) | `0d896ac` `eaa8d1c` `2c73e91` `99eae98` `ee40f70` | CI build + ci + integration pass on `ee40f70` (27/27 shared, e2e PASS); reviewer: approve with minor changes (P3s applied in `ee40f70`) |
| M12 Release hardening (final audit) | **merged** 2026-11-26 as `0ff5e61` | `mvp/m12-release-hardening` (base: M11 branch) | [#19](https://github.com/rizkyagungnurbaskoro/atlas/pull/19) | `71e79f7` `2b4c9bd` `2a70cde` interrupted-redeploy e2e, recovery tests, `b1881da` `271f03d` `3dc69da` `192ef17` | local suite pass on `192ef17`; CI build + ci + integration pass on `192ef17` (30/30 shared, e2e PASS incl. SIGKILL/SIGTERM-during-redeploy recovery); govulncheck clean on go1.27.4 |
| Final release-readiness audit | decision recorded in [release-readiness.md](release-readiness.md) | — | — | — | — |
| Release stabilization (R-1, R-6, flaky test, VM reboot validation, governance) | **merged** 2026-11-26; `main` = `4582762` | feature branches from `main` | #20–#25 merged; #26 (integration check) closed unmerged | see PRs | on `4582762`: ci, integration, build and vm-validation (run 45799030416) pass |

## Open blockers

No code blocker is open for the private beta. Public-release blockers
(R-1 to R-4, R-6) and the full backlog are in
[release-readiness.md](release-readiness.md#open-findings-release-blocker-backlog).

## Pending owner approvals

- Merging the stacked PRs, in order.
- M5b design deviations from the roadmap wording (ADR-0006, "Owner
  decisions"): non-loopback controller bind is refused outright (no
  token + opt-in path); the M0 Host allowlist stays port-agnostic;
  the `ATLAS_HOME` default is unchanged (moving it breaks the proxy
  bind-mount check), with migration deferred to M10 and an `atlas init`
  notice when it is unset; new package `internal/controladdr`;
  `localhost` normalized to `127.0.0.1` for listening.
- **M6 non-loopback proxy bind (BLOCKED until approved):** serving apps on
  a LAN IP or `0.0.0.0` via an explicit `ATLAS_PROXY_ALLOW_NON_LOOPBACK=1`
  opt-in with a printed warning. Not implemented; M6 accepts loopback
  only. The management controller stays loopback-only regardless.
- M6 design choices (ADR-0007, "Owner decisions"): strict base-domain
  transition (old-base apps 404 until redeployed); additive deploy
  `URL:` line and `base_domain` log line; `atlas init` refuses proxy
  binding changes (manual documented procedure; `--recreate-proxy`
  deferred to M10); proxy validation now requires `atlas.proxy=true`.
- M8 readiness choices (ADR-0008, "Owner decisions"): not-ready deploys
  still report success in M8; the M9 policy for `unknown` is open;
  optional spec field `readiness {path, timeout_seconds}` (default 30s,
  max 120s); start/restart wait up to 10s (at least 3s) and the CLI
  lifecycle timeout is 4m; the probe relies on busybox `nc` in the
  unpinned `nginx:stable-alpine` (verified by CI integration tests,
  degrades to `unknown`); `--require-ready` deferred to M9.
- **M9 approved by the owner (2026-11-21):** recreate-with-rollback,
  strict success (readiness `unknown` = failure), previous container
  removed after success, redeploy refused for anonymous volumes
  (ADR-0009). To confirm in the PR: manual `atlas apps rollback <name>
  --yes`, reserved `_previous` suffix, exit code 2, 409-busy, rollback on
  Ctrl-C, no automatic mutation at startup.
- **M10 publishing (BLOCKED until approved):** publishing official
  releases or binaries, pushing tags, signing/provenance, and a
  controller container image. The `build` workflow only uploads
  7-day workflow-run artifacts (`contents: read`). Also confirm the
  `atlas-controller` binary name (ADR-0010).
- ADR status: ADRs 0001-0008 and 0010 are still "Proposed" although
  implemented; the owner decides whether to mark them Accepted. The
  release audit's per-ADR recommendation is in
  [architecture-audit.md](architecture-audit.md#adr-status-for-v010-stabilization-review-2026-11-26);
  the amendments it asked for are done.
- **M12 compatibility (please confirm in PR #19):** the controller
  refuses to start without `ATLAS_API_TOKEN` unless
  `ATLAS_API_AUTH=disabled`; runtime hardening with no per-app opt-out;
  `host_port` 8080/controller port and the app names
  `atlas-proxy`/`atlas-network` are rejected; the proxy image is pinned
  to `nginx:1.30-alpine@sha256:8eb2b554…` (legacy tag still accepted);
  Go 1.27.4 is required.
- **Licence and `SECURITY.md` (R-15):** needed before any public release,
  and usage terms before inviting beta users.
- Optional: Dependabot or Renovate for actions, modules and the proxy
  pin (it opens PRs automatically).
- Optional: migrating or removing the unlabeled development volume
  `atlas-persist-test-data` (see `docs/volumes.md`).

## Integration plan

**Executed 2026-11-26 by the lead with the owner's written authorization.**
#9 → #19 were merged in order with merge commits, each pinned to its
reviewed head (`gh pr merge --merge --match-head-commit`). Each merge was
checked for the commit count, parents (previous `main`, reviewed head)
and resulting tree, and every head branch was kept. Final `main` is
`0ff5e61`, and its tree `b34eee1d` is identical to the reviewed PR #19
head. On `0ff5e61`, the ci, integration and build workflows passed
(runs 45725142754, 45725142727 and the dispatched build 45725189763, as
shown in the GitHub Actions UI).

One ci run on an intermediate merge commit (`26373bd`, #15) failed in
`TestAuthRejectionLog` (run 45725010271, per the GitHub Actions UI). The
cause, found in #20, is a test leak, not a product defect:
`TestRunServerHandlerExitWaitIsBounded` left a stop handler blocked,
and it logged into the next test that captured the log. Tracked as
R-23, fixed in #20.

The plan as prepared before the merge:

Verified 2026-11-25. All PRs are drafts, `MERGEABLE`/`CLEAN`
(#19: green on `271f03d`). All 78+ commits between `main` and the M12
tip are authored and committed by the owner's identity, and none carries
AI attribution.

| Order | PR | Head branch | Base now | Checks |
|---|---|---|---|---|
| 1 | #9 M1 | `mvp/m1-reboot-safe-runtime` | `main` | ci, integration |
| 2 | #10 M7 | `mvp/m7-deployment-identity` | M1 branch | ci, integration |
| 3 | #11 M3 | `mvp/m3-proxy-reconciliation` | M7 branch | ci, integration |
| 4 | #12 M4 | `mvp/m4-graceful-shutdown` | M3 branch | ci, integration |
| 5 | #13 M5b | `mvp/m5b-configuration` | M4 branch | ci, integration |
| 6 | #14 M6 | `mvp/m6-app-reachability` | M5b branch | ci, integration |
| 7 | #15 M8 | `mvp/m8-readiness` | M6 branch | ci, integration |
| 8 | #16 M9 | `mvp/m9-redeploy-rollback` | M8 branch | ci, integration |
| 9 | #17 M10 | `mvp/m10-packaging` | M9 branch | build, ci, integration |
| 10 | #18 M11 | `mvp/m11-docs-e2e` | M10 branch | build, ci, integration |
| 11 | #19 M12 | `mvp/m12-release-hardening` | M11 branch | build, ci, integration |

Procedure for each PR in order, done by the owner:

1. Mark it ready for review.
2. If its base is not `main` yet, retarget it:
   `gh pr edit <n> --base main`. Its diff then shrinks to that milestone.
3. Wait for its checks on `main` as the base, and merge with **"Create a
   merge commit"**. Never squash or rebase: later branches contain these
   exact commits.
4. Do not delete the head branch until the next PR has been retargeted.

After the last merge, check that `git rev-parse origin/main^{tree}`
equals `git rev-parse origin/mvp/m12-release-hardening^{tree}`, and that
the ci, integration and build workflows are green on the `main` commit
itself.

The sequence was simulated in a throwaway worktree: eleven `--no-ff`
merges onto `f7d8945`, with no conflicts. The final tree equals the
PR #19 head tree, so CI on the PR #19 head covers exactly what `main`
will contain, provided nothing else is merged into `main` first. Green
checks on the individual PRs are not, by themselves, proof that the
combined `main` works. The tree-equality check above is what makes
that true.

## Agent contributions (final audit and M12)

All work below happened in this session. Each agent's report is
summarized here, and each claim was checked against code, local runs or
CI logs before it was used.

| Agent | Assigned scope | Findings | Corrections | Verification evidence |
|---|---|---|---|---|
| architect (2 rounds, read-only) | Round 1: architecture, M1–M11 integration, redeploy state machine, ADR consistency, release architecture. Round 2: M12 design review and the interrupted-redeploy recovery matrix | R1: no P0; 4 P1 (fail-open auth, no container hardening, unpinned proxy image, no vulnerability scan); 5 P2; 6 P3; ADR-by-ADR recommendations. R2: no P0/P1; M12-P2-1 (startup hint offered deleting `<app>_previous` in D4/D6); M12-P2-2 (hardening failures after commit cannot be rolled back); 12 doc statements overclaiming recovery | Designs only (it edits nothing). Its findings drove the M12 scope, the D5-only hint fix, the recovery doc corrections and the ADR amendments | Source reading with file:line; did not run tests (no shell). [architecture-audit.md](architecture-audit.md) |
| go-engineer (3 tasks) | Audit of controller, CLI and Go code paths; then the M12 Go fixes; then recovery-path tests and checking every documented CLI command | Audit: no P0; P1 fail-open auth; P2: ID references bypass the per-app lock, inverted pull filter, shutdown versus rollback budget; 13 P3. Reproduced with overlay tests in the scratchpad | Fail-closed auth, ID-reference locking, ErrTwoVersions guard, pull-filter fix, reserved ports and names, path-traversal check, quoted logs, no CLI redirects, control-character escaping, logs read by inspected ID (`2b4c9bd`). 13 recovery tests, no production bug found; cli.md and api.md corrections | gofmt, vet, build, test, -race, -shuffle all passing in its worktree, re-run by the lead on the merged tree; coverage controller 87.8%, docker 84.0% |
| platform-engineer (3 tasks) | Audit of Docker and Nginx security, CI and packaging; then M12 hardening, pinning, govulncheck and systemd docs; then real-daemon interrupted-redeploy e2e phases and a fresh-host doc check | Audit: no P0; P1 app and proxy hardening, PID limits, unpinned image; P2 no scan or update automation, no app isolation and open metadata egress, reserved `host_port`, incomplete systemd guidance, no disk quotas, Docker before 28.0 LAN routing | App and proxy hardening, the proxy pin with a legacy list and warnings, govulncheck step, OpenTelemetry v1.47.0, runner guard, `nginx -v` record, 3 integration tests, systemd unit and host docs (`71e79f7`). e2e SIGKILL/SIGTERM-during-redeploy phases; `DOCKER_HOST` and `ProtectHome` doc fixes | Unit tests local; integration and e2e only on CI (never on the owner's daemon): 30/30 shared, e2e PASS on `271f03d` |
| reviewer (independent) | Independent assessment of the final implementation, evidence and the release decision | See [Independent review](#independent-review) | — | — |
| lead (this session) | Coordination, consolidation, verification, commits | govulncheck findings GO-2026-6974/6975 (OpenTelemetry) and GO-2026-6859 (Go 1.27.3 `net/http`, caught by the new CI gate); pull-filter inversion confirmed; e2e did not cover `atlas apps logs` | Go 1.27.4 requirement; D5-only startup hint; recovery doc corrections; ADR 0002/0003/0005 amendments; `apps logs` e2e check; audit and readiness documents; merge simulation | Every CI result quoted is from saved run logs. Local runs: [release-readiness.md](release-readiness.md#evidence) |

## Independent review

The `reviewer` agent reviewed `271f03d` (code, tests, workflows, CI logs,
release documents). It ran nothing itself: it traced the code and read
the saved CI logs. It then re-reviewed `192ef17` after the fixes below.

| Finding | Sev | Lead response | Re-review at `192ef17` |
|---|---|---|---|
| F1: a hex-only app name (`a`, `cafe`) that matches no container fell back to a Docker ID-prefix match, so Atlas acted on another app | P2 | Fixed by go-engineer in `3dc69da`: names under 12 hex characters resolve only to `<name>`/`<name>_previous`, otherwise 404 (security-audit S-20; 19 of 24 new subtests fail on the old code). 12+ characters stay ID prefixes (Docker short-ID length), accepted by the lead | Resolved; the 12-character cutoff is acceptable |
| F2: no licence and no `SECURITY.md` | P2 | Owner decision, R-15: blocks Public; beta needs usage terms | Reflected |
| F3: manager errors embedded the raw reference, so log forging was still possible | P3 | Fixed in `3dc69da` (references quoted; test with the real manager) | Resolved |
| F4: CLI printed list, inspect and logs-header fields raw | P3 | Fixed in `3dc69da`; cli.md now states log content is passed through | Resolved |
| F5: stale statements in the release documents | P3 | Corrected in `f22d838`, `192ef17` and the final docs commit. Evidence now cites `192ef17`; the local run records commit, tree and Go version | Resolved. Its one leftover, the hand-check output, is recorded below |
| F6: OpenTelemetry contrib version skew | P3 | R-16 | Reflected |

**Hand check of the controller binary** (commit `192ef17`, go1.27.4
darwin/arm64, `DOCKER_HOST` set to a nonexistent socket):

| Environment | Result | Exit |
|---|---|---|
| No `ATLAS_API_TOKEN`, no `ATLAS_API_AUTH` | `configuration error: ATLAS_API_TOKEN is not set; generate one with openssl rand -hex 32, or set ATLAS_API_AUTH=disabled …` | 1 |
| `ATLAS_API_AUTH=bogus` | `invalid ATLAS_API_AUTH: the only accepted value is disabled …` | 1 |
| `ATLAS_API_AUTH=disabled` plus a token | `ATLAS_API_TOKEN is set and ATLAS_API_AUTH=disabled; set only one of them` | 1 |
| `ATLAS_API_AUTH=disabled` alone | Starts; logs `WARNING: API authentication disabled by ATLAS_API_AUTH=disabled …` | (stopped by hand) |
| Valid 64-hex token | `auth=enabled`, `API authentication enabled`, listening; `HTTP server stopped` on SIGTERM | 0 |

### Final verdicts (all four agents, at `192ef17`, CI green)

| Agent | Local alpha | Private beta | Public self-hosted | Commercial | Additions accepted by the lead |
|---|---|---|---|---|---|
| reviewer | GO after merge | CONDITIONAL GO | **NO-GO** | NO-GO | — |
| architect | GO after merge | CONDITIONAL GO (VM run required, or invitees told in writing) | **NO-GO** | NO-GO | R-18 (delete guard is advisory only); a stopped proxy blocks every redeploy (operational-readiness item 7); S-20 residual stated |
| platform-engineer | GO after merge | CONDITIONAL GO, with the R-2 VM run as a **required** condition | **NO-GO** | NO-GO | Beta condition 5 made required; R-17 (environment claims wider than tested); Docker Hub needed for the first `atlas init`; scheduled govulncheck in the checklist; doc corrections (darwin/amd64, `Restart=on-failure` scope, `atlas init` on upgrade) |
| go-engineer | GO | CONDITIONAL GO | **NO-GO** (Go side: R-1, R-6) | NO-GO | R-19 to R-22; S-8 and S-14 wording tightened |

All four agree, independently of the lead: **no P0 or P1 is open, and
the first public self-hosted release is NO-GO**, for the reasons in
[release-readiness.md](release-readiness.md#public-release-conditions).

## v0.1.0 baseline

Verified 2026-11-26 for the v0.2.0 kickoff:

- `main` = `4582762` (merge of #25). All stabilization PRs (#20–#25)
  are merged; #26 was closed without merging, and its contents are the
  combined #20–#25 tree, now on `main`.
- Workflows green on `4582762`: ci (45798994130), integration
  (45798994067), build (45799025007, `workflow_dispatch`), vm-validation
  (45799030416, `workflow_dispatch`).
- Internal baseline: `4582762` is the v0.1.0 baseline commit. A local
  annotated tag may be created with
  `git tag -a v0.1.0 4582762 -m "Atlas v0.1.0 baseline"`. **Pushing the
  tag or publishing a release needs owner approval** (M10, R-15).
- The v0.2.0 dashboard program does not change the Go controller's
  API, CLI or Docker behavior except for additive, reviewed changes
  listed in its PRs.

## v0.2.0 dashboard program

Design: [ADR-0012](adr/0012-web-dashboard.md) (added with D1). A
Next.js dashboard in `dashboard/` acts as a server-side backend for
the browser: it holds `ATLAS_API_TOKEN`, keeps its own operator
sessions, and calls the loopback controller. The browser never talks
to the controller or Docker.

The PRs are stacked: #28 → #29 → #30 → #32 → #33 → #34 (#31 is independent). Merge them in that order with
merge commits, retargeting each to `main` after the one below it is
merged.

| Milestone | Scope | Branch | PR | Status |
|---|---|---|---|---|
| P0 Baseline | This record | `docs/v0.2.0-kickoff` | [#27](https://github.com/rizkyagungnurbaskoro/atlas/pull/27) | draft PR, CI green |
| API contract | `api/openapi.json` and route drift test | `feat/openapi-contract` | [#28](https://github.com/rizkyagungnurbaskoro/atlas/pull/28) | draft PR, CI green; reviewed: approve |
| D1 Foundation | Scaffold, auth, sessions, CSRF, read-only BFF: overview, apps, app detail, proxy status; CI job | `feat/dashboard-d1` (base: #28) | [#29](https://github.com/rizkyagungnurbaskoro/atlas/pull/29) | draft PR, CI green; reviewed (approve with minor changes; F2-F5, F7, F9, F10, F12-F14 fixed) |
| D2 Operations | Deploy with live progress, logs, start/stop/restart/delete | `feat/dashboard-d2` (base: D1) | [#30](https://github.com/rizkyagungnurbaskoro/atlas/pull/30) | draft PR, CI green; reviewed (approve with minor changes; F1, F6, F8, F11-F13 fixed) |
| Design agents | `product-designer`, `frontend-design-engineer` | `chore/design-agents` | [#31](https://github.com/rizkyagungnurbaskoro/atlas/pull/31) | draft PR |
| Cookie isolation | Dashboard on the `[::1]` host (R1), architect and reviewer findings fixed | `feat/dashboard-host-isolation` (base: #30) | [#32](https://github.com/rizkyagungnurbaskoro/atlas/pull/32) | draft PR, CI green; reviewed (approve with minor changes, fixed) |
| UX pass | UX audit, design system, accessibility (axe clean, keyboard, 360px) | `feat/dashboard-ux` (base: #32) | [#33](https://github.com/rizkyagungnurbaskoro/atlas/pull/33) | draft PR, CI green; reviewed (approve with minor changes, fixed) |
| D3 Release flows | Redeploy, rollback, readiness and proxy states; real-controller Playwright on the disposable CI daemon | `feat/dashboard-d3` (base: #33) | [#34](https://github.com/rizkyagungnurbaskoro/atlas/pull/34) | draft PR; reviewed (changes requested → fixed) |

## v0.2.1 dashboard polish — ENGINEERING COMPLETE (frozen 2026-11-28)

The v0.2.0 PRs #27–#34 were merged earlier (`main` at `e4ffd6c`).
v0.2.1 is [#35](https://github.com/rizkyagungnurbaskoro/atlas/pull/35),
merged with a merge commit pinned to head `80f7665`.

| Item | Value |
|---|---|
| PR #35 merge commit (final `main`) | `6564335e371f6abf68ee9ebe658a34ea57914f11` |
| CI on `main` | ci, dashboard, integration (incl. real-controller E2E): pass |
| CI on PR head `80f7665` (same tree) | ci, build, dashboard, integration, vm-validation: pass |
| Independent review | Approve on `80f7665`; no P0/P1/P2 open |
| Supported browsers | Chromium and Firefox; Safari/WebKit unsupported over plain HTTP |

Scope: petrol identity and horizon mark, overview attention list,
proxy guidance and runbook, readiness copy, page polish; app links
built from validated `ATLAS_BASE_DOMAIN` and `ATLAS_PROXY_ADDR` (shared
Go/TypeScript vectors); `checker_unavailable` in the OpenAPI contract;
favicon on an opaque tile for dark tabs.

Local-access security model (unchanged): the dashboard listens on
`[::1]` only and holds the controller token server-side; password
login, host-only `__Host-` session cookie, same-origin check on every mutation and a CSRF token on every signed-in one;
apps publish on `127.0.0.1`, so they never receive the session
cookie; remote use is an SSH tunnel. See
[dashboard.md](dashboard.md#security-notes).

Known limitations:
- App links are built from the dashboard's own `ATLAS_BASE_DOMAIN` and
  `ATLAS_PROXY_ADDR`; if they differ from the controller's, the links
  are wrong (routing is unaffected).
- No TLS; Safari is unsupported.
- One operator password; sessions are in memory and end on restart.
- One Firefox manual-rollback E2E test (`redeploy.spec.ts`) flaked once (passed on retry and 5/5
  in isolation).

Deferred to v0.3 (backlog, not scheduled):
- Controller-reported addressing so the dashboard cannot drift from it.
- Align TypeScript appaddr error wording with Go (reviewer P3s).
- Visual regression snapshots.
- Stabilize the flaky Firefox rollback E2E.
- Owner decisions for a public v0.1.0 (licence, security contact,
  signing, serving model, repository visibility).

## Next implementation task

v0.2.1 is frozen. v0.3 starts only on the owner's request, from the
backlog above.

1. Owner decisions for v0.1.0, listed in
   [release-readiness.md](release-readiness.md#public-release-conditions):
   licence, security contact, publishing and signing, serving model,
   ADR acceptance, making the repository public.
2. Run the release-candidate checklist on the merged `main`, including
   `vm-validation` via `workflow_dispatch`.
