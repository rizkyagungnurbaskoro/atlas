# ADR-NNNN: <decision title in imperative form>

- Status: Proposed  <!-- Proposed | Accepted | Superseded by ADR-XXXX | Rejected -->
- Date: YYYY-MM-DD
- Deciders: repository owner
- Related: <issues, PRs, prior ADRs>

## Context

What forces this decision now. Current behavior with `file:line`
evidence. Constraints (single host, localhost controller, Docker as
source of truth, contracts that must not break).

## Decision drivers

- <driver 1, e.g. "deploy must never leave orphaned containers">
- <driver 2>

## Options considered

### Option A — <smallest change in existing structure>
- Pros:
- Cons:
- Contract impact:
- Failure behavior:

### Option B — <alternative>
- Pros:
- Cons:
- Contract impact:
- Failure behavior:

## Decision

Chosen option and the single most important reason.

## Consequences

- Positive:
- Negative / accepted risks:
- Operational impact (init, upgrade, rollback):
- Follow-up debt created:

## Failure modes

| Failure | Detection | Recovery |
|---|---|---|

## Verification / acceptance

- Tests that prove the decision holds (unit, race, integration).
- Commands and expected results.
- Observable behavior (status codes, NDJSON events, CLI output).

## Rollback plan

How to revert without losing routes, containers, or volumes.
