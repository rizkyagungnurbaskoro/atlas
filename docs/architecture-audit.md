# Atlas architecture audit (MVP release)

Audited commit: `ee40f70` (tip of the M1–M11 stack, PRs #9–#18, over
`main` `f7d8945`). Auditor: the `architect` agent, read-only, from
source and ADRs. Consolidated and cross-checked by the lead engineer.
Fixes made in response are on `mvp/m12-release-hardening`; see
[release-readiness.md](release-readiness.md) for their status and
[security-audit.md](security-audit.md) for the security findings.

## Summary

Atlas is a single-host, single-operator PaaS with a loopback-only
control plane. The architecture is coherent for that scope:

- **Modular monolith, one-way dependencies.** `cmd/controller` and
  `cmd/atlas` depend on `internal/*`. `internal/docker` depends only on
  `internal/appaddr`. `internal/apiauth` and `internal/controladdr` use
  only the standard library. Nothing in `internal/*` imports `cmd/*`.
- **Docker is the only state store.** Identity lives in labels
  (`atlas.app`, `atlas.deploy.id`), a container name acts as the
  redeploy lock (`<name>_previous`), and proxy routes are rebuilt from
  running containers. The controller keeps no state on disk, so it is
  stateless across restarts.
- **How the milestones fit together.** The data plane survives a reboot
  without the controller: restart policy `unless-stopped`, Nginx
  resolves DNS per request (M1), and routes are reconciled at startup,
  every 30s and on change (M3). The per-deploy nonce (M7) makes the
  ownership-checked cleanup and rollback of redeploys (M9) safe.
  Readiness (M8) is the success gate for a redeploy.
- **No code path removes volumes.** There is no `RemoveVolumes: true`,
  `VolumeRemove` or prune in production code.

No P0 finding.

## Redeploy state machine: crash analysis

From ADR-0009 and `internal/docker/redeploy.go`. P is the previous
container, C the candidate.

| Crash point | Resulting state | Recovery |
|---|---|---|
| After the rename (D2) | P runs as `<name>_previous`. The proxy does not route it, because `_` fails `proxyAppNamePattern` | `atlas apps rollback <name> --yes` renames it back (`redeploy.go:696-706`) |
| After P is stopped (D3) | P is stopped and stays stopped across a daemon restart | Rollback starts P and renames it back |
| C created, running or crash-looping (D4–D6) | Rollback removes C only if it is managed, owned and carries a different nonce (`redeploy.go:672-694`) | Rollback. Accepting C with `atlas apps delete <name>_previous --yes` is safe only in D5 (C running and checked) |
| Reboot in D5 | C restarts and serves while P stays stopped (accepted risk) | Same as D4–D6; no data loss |
| Crash inside a rollback | D2–D6 depending on the step reached. The operation can be repeated. The fake engine injects a failure at every rollback step (`TestRedeployFailureInjection`, `TestRollbackRedeployFailureAtEachStep`) and covers recovery from each state (`TestRollbackAppFromEveryState`) | Rerun rollback |

Two containers cannot share a name: Docker names are unique, and the
rename fails with 409, which acts as a lock across processes. Before
M12, one hole broke the "at most one running version" invariant: a
start of `<name>_previous` (finding A-P2-1 below).

## Findings

The severity scale is P0 (blocks release: security or data loss)
through P3 (minor). "M12" means the fix is on
`mvp/m12-release-hardening`.

| ID | Sev | Finding | Evidence | Resolution |
|---|---|---|---|---|
| A-P1-1 | P1 | The API token is optional and off by default | `internal/apiauth/apiauth.go:56-60`, `cmd/controller/security.go:160-164`, `main.go:805-809` | M12: the controller fails closed; `ATLAS_API_AUTH=disabled` opts out explicitly |
| A-P1-2 | P1 | App containers have no runtime hardening | `internal/docker/manager.go:470-494` | M12: capability allowlist, `no-new-privileges`, PID limit, no extra swap |
| A-P1-3 | P1 | The proxy image is unpinned, and pinning it naively would break existing installs at `atlas init` | `proxy_validate.go:18,95-101`; `images.go:30-56` | M12: tag+digest pin, and the legacy tag is still accepted with a warning |
| A-P1-4 | P1 | No vulnerability scan in CI | `.github/workflows/ci.yml` | M12: pinned `govulncheck` step; OpenTelemetry raised to v1.47.0 |
| A-P2-1 | P2 | `start`/`restart` of `<app>_previous` can run two versions on the same volumes when a redeploy changed `host_port` | `manager.go:116-121,166-247` | M12: refused with 409; ADR-0009 I1 amended |
| A-P2-2 | P2 | Only one controller should run, but nothing enforces it; locks are per process | ADR-0004:150-152, `cmd/controller/redeploy.go:89-114` | Documented as an operational constraint ([operational-readiness.md](operational-readiness.md)). A startup `flock` is backlog |
| A-P2-3 | P2 | The shutdown budget (15s for handlers to exit) is shorter than the rollback budget (60s) | `cmd/controller/shutdown.go:19-28`, `redeploy.go:37` | Fixed in #23 (pending merge): shutdown cancels uncommitted redeploys at drain start; verified on CI (SIGTERM during a 120s gate → exit 0 after 4s, rolled back). Remaining manual cases in ADR-0005 |
| A-P2-4 | P2 | The systemd guidance does not bring the controller back after a reboot | `docs/runtime.md` unit excerpt | M12: full unit with `After=`/`Wants=docker.service`, `Restart=`, `[Install]` |
| A-P2-5 | P2 | The ADRs contradict each other and the code in places (table below) | — | M12: amendments for 0002, 0003, 0005, 0006, 0008, 0009 |
| A-P3-1 | P3 | Docker error types leak into `cmd/controller/reconcile.go:49-71` | — | Backlog |
| A-P3-2 | P3 | `cmd/proxycheck --sync/--activate` bypasses syncer serialization (dev tool, not shipped) | `cmd/proxycheck/main.go:56-78` | Backlog: mark dev-only |
| A-P3-3 | P3 | An app could be named `atlas-proxy` and block `atlas init` | `validation.go:10-12` | M12: `atlas-proxy` and `atlas-network` are reserved |
| A-P3-4 | P3 | The incomplete-redeploy scan runs once at startup | `cmd/controller/main.go:851-858` | Backlog |
| A-P3-5 | P3 | `infra/nginx/*` is stale and unused (the runtime file is `$ATLAS_HOME/.atlas-local/nginx/default.conf`) | `cmd/atlas/nginx_config.go:18` | Backlog |
| A-P3-6 | P3 | D-states across a real daemon restart are untested (only the fake engine covers them) | — | Backlog |

## ADR status for v0.1.0 (stabilization review, 2026-11-26)

The architect re-reviewed every ADR against `main` at `0ff5e61`.
**Formal acceptance is the owner's decision**; this table is the
recommendation.

| ADR | Recommendation | Reason |
|---|---|---|
| 0001 Disposable integration daemon | **Accept** | Implemented; enforced by CI's guard self-test |
| 0002 Reboot-safe runtime | **Accept** | Amendments in place; restart policy proven on CI's real daemon. The VM reboot run (R-2) verifies the systemd unit, not this decision |
| 0003 Deployment identity | **Accept** | Amendments in place; the created-state orphan debt is recorded |
| 0004 Proxy reconciliation | **Accept** | Amend the single-controller note when R-6 lands (ADR-0011) |
| 0005 Graceful shutdown | Keep Proposed, **accept with the R-1 fix** | Its amendment still records R-1 as an accepted risk; the shutdown-safe redeploy fix replaces it |
| 0006 Configuration | Keep Proposed, **amend then accept** | Still says the `ATLAS_HOME` move is "deferred to M10", which M10 did not do; record it as deferred past the MVP. The fail-closed auth amendment is itself marked Proposed |
| 0007 App reachability | Keep Proposed until the serving decision | Owner decision (a), the non-loopback opt-in, is pending. If the first release uses loopback plus an operator TLS proxy, record (a) as "not in v0.1.0", then accept |
| 0008 Readiness | Keep Proposed, **amend then accept** | Still says the policy for `unknown` is pending, although ADR-0009 decided that `unknown` fails a redeploy |
| 0009 Redeploy and rollback | Accepted (keep) | Amend SC3 and note 7 with the R-1 fix; note R-18 (delete guard is advisory) |
| 0010 Packaging | **Accept, scoped** to build and versioning | Publishing and signing belong in a future ADR (see [proposals/license-and-distribution.md](proposals/license-and-distribution.md)) |
| 0011 Single controller (new with R-6) | Proposed | Accept after review of the R-6 PR |

## ADR recommendations (release audit, 2026-11-25)

| ADR | Recommendation |
|---|---|
| 0001 Disposable integration daemon | Accept: implemented, and enforced by CI's guard self-test |
| 0002 Reboot-safe runtime | Amend (the hostname was superseded by ADR-0007; mark its follow-up debt resolved), then accept |
| 0003 Deployment identity | Amend (the hostname label; M9 keys on names, cross-reference ADR-0009; created-state orphans remain debt), then accept |
| 0004 Proxy reconciliation | Accept, with a note that the single-controller assumption is not enforced |
| 0005 Graceful shutdown | Amend (the address is no longer pinned, see ADR-0006; add the redeploy rollback window), then accept |
| 0006 Configuration | Amend (the `ATLAS_HOME` migration is deferred past the MVP; mandatory token), then accept |
| 0007 App reachability | Accept the implemented parts. The non-loopback bind and `--recreate-proxy` stay open |
| 0008 Readiness | Amend (redeploy treats `unknown` as a failure per ADR-0009; dependency on the proxy image and `nc`), then accept |
| 0009 Redeploy / rollback (Accepted) | Amend I1 (the `_previous` start guard) |
| 0010 Packaging | Accept the build and versioning decision. Publishing and signing need a separate future ADR |

Marking ADRs Accepted is the owner's decision.

## Release-architecture verdicts (architect)

| Tier | Verdict | Main reason |
|---|---|---|
| Local technical alpha | CONDITIONAL GO | Stack merged in order; release notes state the trust model |
| Private invited beta | CONDITIONAL GO | P1-1 to P1-4, A-P2-1, A-P2-4 and A-P2-5 fixed; single-operator trust statement |
| Public self-hosted MVP | NO-GO | Loopback-only proxy, no TLS, no signed or published release, the non-loopback design is not approved |
| Commercial production hosting | NO-GO | Single host, no HA, one shared token (no users, roles or audit), flat shared network, no backups or observability |

The final, consolidated decision is in
[release-readiness.md](release-readiness.md).
