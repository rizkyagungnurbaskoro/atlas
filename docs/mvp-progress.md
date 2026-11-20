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
| M1 Reboot-safe runtime | in progress | `mvp/m1-reboot-safe-runtime` | — | — | — |
| M7 Deployment identity & concurrency | pending | — | — | — | — |
| M3 Proxy reconciliation | pending | — | — | — | — |
| M4 Graceful shutdown | pending | — | — | — | — |
| M5b Controller/CLI configuration | pending | — | — | — | — |
| M6 Application reachability | pending | — | — | — | — |
| M8 Readiness | pending | — | — | — | — |
| M9 Redeploy & rollback | pending | — | — | — | — |
| M10 Packaging & install | pending | — | — | — | — |
| M11 Docs & end-to-end validation | pending | — | — | — | — |
| Final release-readiness audit | pending | — | — | — | — |

## Open blockers

None yet.

## Pending owner approvals

- Merging the stacked PRs, in order.
- Optional: making `ATLAS_API_TOKEN` mandatory (follow-up to M5a).
- Optional: migrating or removing the unlabeled development volume
  `atlas-persist-test-data` (see `docs/volumes.md`).

## Next implementation task

M1: restart policies, log rotation, runtime Nginx upstream resolution,
`atlas init` restart-policy update for an existing proxy, and
integration tests for crash recovery and proxy restart with a stopped
upstream.
