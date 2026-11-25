# Atlas MVP progress record

This file lets any engineering session resume the MVP program without
reconstructing earlier conversations. Update it at each milestone
checkpoint. The repository and GitHub PRs are the source of truth; this
file summarizes them.

## How to resume

1. Read `CLAUDE.md`.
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
| Claude Code engineering setup | #1 | `9e5e302` |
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
```

Use merge commits (not squash), so the stacked branches keep their SHAs.

## Milestones

| Milestone | Status | Branch | PR | Commits | Verification |
|---|---|---|---|---|---|
| M1 Reboot-safe runtime | review fixes applied; awaiting owner merge | `mvp/m1-reboot-safe-runtime` | [#9](https://github.com/rizkyagungnurbaskoro/atlas/pull/9) | `aa2f769` `b4ae8bb` `6eb4dc9` `6d23cf5` `7b7e831` + review fixes | local suite pass; CI standard + integration pass (15/15 shared); reviewer: approve with minor changes, P2 fixed |
| M7 Deployment identity & concurrency | review fixes applied; awaiting owner merge (after #9) | `mvp/m7-deployment-identity` (base: M1 branch) | [#10](https://github.com/rizkyagungnurbaskoro/atlas/pull/10) | `b661fdc` `6c4b599` `c93d17a` `8529087` + review fixes | local suite pass; CI standard + integration pass (16/16 shared); reviewer: approve with minor changes, P2s fixed. Note: intermediate commit `b661fdc` does not build alone (tip does) |
| M3 Proxy reconciliation | review fixes applied; awaiting owner merge (after #9, #10) | `mvp/m3-proxy-reconciliation` (base: M7 branch) | [#11](https://github.com/rizkyagungnurbaskoro/atlas/pull/11) | `384936b` `ea09267` `9152ff4` `81b6298` `6f1f3e2` + review fixes | local suite pass; CI standard + integration pass (18/18 shared); reviewer: approve with minor changes, P2 (hung exec) fixed |
| M4 Graceful shutdown | review fixes applied; awaiting owner merge (after #9, #10, #11) | `mvp/m4-graceful-shutdown` (base: M3 branch) | [#12](https://github.com/rizkyagungnurbaskoro/atlas/pull/12) | `98c3ba3` `3c31db6` + review fixes | local suite pass; CI standard + integration pass (18/18 shared); reviewer: approve (P3 only; F1, F3, F4, F5 applied) |
| M5b Controller/CLI configuration | review fixes applied; awaiting owner merge (after #9-#12) and owner decision on ADR-0006 deviations | `mvp/m5b-configuration` (base: M4 branch) | [#13](https://github.com/rizkyagungnurbaskoro/atlas/pull/13) | `77ad146` `df2ae2c` `834b2c0` `cb3bd8f` + review fixes | local suite pass; CI standard + integration pass (18/18 shared); reviewer: approve with minor changes (P3 only; all four applied) |
| M6 Application reachability (loopback-only scope) | review fixes applied; awaiting owner merge (after #9-#13) and owner decisions (non-loopback opt-in blocked) | `mvp/m6-app-reachability` (base: M5b branch) | [#14](https://github.com/rizkyagungnurbaskoro/atlas/pull/14) | `7adbb35` `4391fb1` `cebe970` `b081dbe` `054397c` `0310699` + review fixes | local suite pass; CI standard + integration pass (19/19 shared); reviewer: approve with minor changes (P3-1..P3-5 applied) |
| M8 Readiness | review fixes applied; awaiting owner merge (after #9-#14) | `mvp/m8-readiness` (base: M6 branch) | [#15](https://github.com/rizkyagungnurbaskoro/atlas/pull/15) | `2e7d855` `4565f63` `9045cd2` `13bb7db` `5b80f34` + review fixes | local suite pass; CI standard + integration pass (22/22 shared, incl. 3 readiness tests on a real daemon); reviewer: approve with minor changes (P2-1 streaming-body false negative fixed; P3-1..P3-6 applied) |
| M9 Redeploy & rollback | review fixes applied; awaiting owner merge (after #9-#15) (owner decisions 1-4 approved 2026-11-21) | `mvp/m9-redeploy-rollback` (base: M8 branch) | [#16](https://github.com/rizkyagungnurbaskoro/atlas/pull/16) | `d06cd7e`..`2712379` + review fixes | local suite pass; CI standard + integration pass (27/27 shared); review: changes requested (P1-1, P2-1, P2-2) → fixed; re-review: approve with minor changes (P3-a, P3-b applied) |
| M10 Packaging & install | review fixes applied; awaiting owner merge (after #9-#16); publishing blocked pending approval | `mvp/m10-packaging` (base: M9 branch) | [#17](https://github.com/rizkyagungnurbaskoro/atlas/pull/17) | `7ef1afc` `7b175df` `5187465` `ea66981` + review fixes | local suite pass; reproducible build; CI build + ci + integration pass (27/27); reviewer: approve with minor changes (install.md P2s and P3s applied) |
| M11 Docs & end-to-end validation | in review | `mvp/m11-docs-e2e` (base: M10 branch) | pending | see PR | docs link check clean; e2e guard refuses locally (exit 3); CI and review pending |
| Final release-readiness audit | pending | — | — | — | — |

## Open blockers

None yet.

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
  implemented; the owner decides whether to mark them Accepted.
- Optional: making `ATLAS_API_TOKEN` mandatory (follow-up to M5a).
- Optional: migrating or removing the unlabeled development volume
  `atlas-persist-test-data` (see `docs/volumes.md`).

## Next implementation task

Finish M11 (first real CI run of the end-to-end test, then review), then
the final release-readiness audit and the GO / CONDITIONAL GO / NO-GO
decision with the deliverables listed in the program brief.
