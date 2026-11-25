---
name: atlas-system-design
description: Atlas architecture workflow — map current components, check package boundaries and dependency direction, compare design alternatives, run failure-mode analysis, and write an ADR. Use when a change adds a subsystem, crosses cmd/ and internal/ boundaries, changes REST/CLI/NDJSON contracts, introduces a dependency or persistent state, alters Docker/Nginx orchestration, or when asked "how should we design/architect X" for Atlas. Not for routine bug fixes inside one package.
argument-hint: "[feature, problem, or design question]"
---

# Atlas system design

Design request: $ARGUMENTS

Work through the phases in order. Each phase has an exit check; do not
skip ahead to a recommendation before the current state is mapped from
source. Use `references/c4-components.md` for the verified component
model and `templates/adr.md` for the decision record.

## Phase 1 — Frame the decision

Write down, in 5–8 lines:

- The user-visible outcome and who triggers it (CLI user, controller API
  client, `atlas init`).
- Which contracts are touched: REST route/JSON shape/status code, CLI
  syntax/output/exit code, NDJSON event shape (`DeployEvent`), Docker
  labels, Nginx config layout.
- Hard constraints: single Docker host, localhost-only controller, no
  auth yet, Docker is the source of truth (no Atlas database).
- What would make this *not* worth doing.

Exit check: you can state the decision as one question with a yes/no or
A/B/C answer.

## Phase 2 — Map the current state from source

Do not trust `docs/` alone — `docs/01_*.md` §10 "Known Limitations" is
partly stale (proxy routing, image pulls, env vars, and volumes now exist).
Verify with code:

```bash
# Package import graph (internal must never import cmd)
go list -f '{{.ImportPath}} -> {{join .Imports " "}}' ./... | grep atlas
# Who calls the thing you plan to change
grep -rn "FuncOrType" cmd internal
# Consumer-side interfaces (the existing seams)
grep -rn "^type .* interface" cmd internal
# Labels = persisted state
grep -rn '"atlas\.' internal/docker/*.go | grep -v _test
```

Record: affected components (C4 level 3), current call path, where state
lives (container labels, `atlas-proxy` files, `ATLAS_HOME`), and existing
tests covering it.

Exit check: every claim about current behavior has a `file:line`.

## Phase 3 — Boundary and dependency check

| Rule | How to verify |
|---|---|
| `cmd/*` → `internal/*` only, never reverse | `go list` graph above |
| HTTP/NDJSON/JSON concerns stay in `cmd/controller` | no server/handler code in `internal/docker` (`images.go` imports `net/http` for SDK status codes only) |
| CLI concerns (args, printing, `ATLAS_HOME`) stay in `cmd/atlas` | no `fmt.Print*` / `os.Args` in `internal` |
| Docker SDK types do not leak into REST responses | handlers return `atlasdocker.App`/`AppDetail`, not `container.InspectResponse` |
| Interfaces are declared by the consumer, sized to its needs | follow `AppManager`, `ProgressAppManager`, `ProxySyncManager`, `initializationManager`, each with `var _ X = (*atlasdocker.Manager)(nil)` |
| Domain errors cross boundaries, SDK errors do not | sentinels in `internal/docker/errors.go`, mapped in `writeAppError` |
| New module dependency | `go mod graph` delta + justification vs. stdlib; Lead approval |

A new package under `internal/` is justified only when it has a distinct
responsibility *and* at least one consumer that should not see the rest
of `internal/docker`. Splitting a file is not a package decision.

## Phase 4 — Alternatives and tradeoffs

Produce 2–3 options; one should usually be "smallest change inside the
existing structure". Score each:

| Criterion | Question |
|---|---|
| Contract impact | Does any existing client/CLI invocation break? |
| Blast radius | How many packages/files change? |
| Failure behavior | What happens on partial failure (see Phase 5)? |
| Operability | Can a developer diagnose it with `atlas apps inspect`, logs, `docker inspect`? |
| Reversibility | Can it be rolled back without data/route loss? |
| Cost of being wrong | Is this a two-way door? |

Overengineering guardrails — reject an option if it:

- Adds an interface with one implementation and no test seam need.
- Adds a database, queue, scheduler, or plugin system before a stated
  requirement needs it (Docker labels already carry app state).
- Generalizes for multi-host/multi-tenant when the requirement is single host.
- Introduces a framework (router, DI, ORM, config lib) the stdlib covers.
- Requires the third occurrence of a pattern to be imagined, not observed.

## Phase 5 — Failure-mode analysis

Fill this table for the recommended option. Atlas-specific failure
catalog to walk through:

| Failure | Detect | Effect on running apps | Recovery / invariant |
|---|---|---|---|
| Docker daemon unreachable / context switch (`DOCKER_CONTEXT`) | | | |
| Image pull fails / not found | | | |
| Container created, start fails (port conflict) | | | must not leave `Created` container |
| Client disconnects / ctx canceled mid-deploy | | | detached cleanup ctx |
| Deploy OK, proxy sync fails | | | reported as `proxy_sync`; startup/periodic reconcile repairs it (ADR-0004) |
| Candidate Nginx config invalid | | | never activate; keep previous |
| Nginx reload fails after activation | | | rollback trap in `ActivateStagedProxyConfig` |
| Concurrent requests mutate same app / proxy | | | `proxySyncer` lock is per-process only |
| Controller restarts mid-operation | | | state re-derived from Docker |
| Unmanaged container with same name/labels | | | `atlas.managed` ownership check |
| Hostile input (names, env, volumes → Nginx/shell) | | | `DeploySpec.Validate`, name regexes |

Exit check: every row has a recovery or an explicit "accepted risk".

## Phase 6 — Decide and record

Write an ADR from `templates/adr.md`. Status starts as **Proposed**; only
the owner moves it to Accepted. Suggested location if the owner wants it
persisted: `docs/adr/NNNN-kebab-title.md` (directory does not exist yet —
create only with approval).

## Phase 7 — Implementation slices and acceptance

Break the decision into slices that each compile, pass tests, and keep
contracts working on their own. For each slice give: files touched,
tests added (hand to `atlas-test-engineering`), verification command,
and rollback. Route Go work to `go-engineer`, Docker/Nginx work to
`platform-engineer`, and request `reviewer` once implemented.

## Deliverable checklist

- [ ] Decision question stated
- [ ] Current state mapped with `file:line` evidence
- [ ] Boundary table checked; violations named
- [ ] ≥2 alternatives with tradeoff scoring
- [ ] Failure-mode table complete
- [ ] C4 component delta (before/after) from `references/c4-components.md`
- [ ] ADR draft (Proposed)
- [ ] Slice plan with acceptance criteria and verification commands
- [ ] Verified facts separated from assumptions
