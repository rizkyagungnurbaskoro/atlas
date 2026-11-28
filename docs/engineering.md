# Engineering standards

How Atlas is built and changed. Start with
[CONTRIBUTING.md](../CONTRIBUTING.md) for the contribution workflow;
this page holds the engineering conventions behind it.

## Principles

- Idiomatic, maintainable Go in a modular monolith. Apply SOLID
  pragmatically; avoid abstractions and dependencies that are not
  needed yet.
- Preserve the existing CLI, REST API, NDJSON and deploy-spec
  contracts. A contract change needs an [ADR](adr/TEMPLATE.md).
- Propagate `context.Context` and handle every error.
- Consider security, reliability and failure recovery in every change.
  Keep secure defaults and input validation; management stays on
  loopback.
- Optimize only with evidence from benchmarks or profiles.
- Never modify unrelated modules.

## Workflow

1. Read the existing code and tests; verify behavior against the source,
   not the docs.
2. Write down the requirements and acceptance criteria.
3. For a significant design decision (new subsystem, cross-package
   change, contract change, new dependency, persistent state, new
   Docker or Nginx orchestration), write an ADR from
   [adr/TEMPLATE.md](adr/TEMPLATE.md) first.
4. Implement the smallest appropriate change, with tests.
5. Run the checks below.
6. Get an independent review for significant changes.
7. Document behavioral and architectural changes in `docs/`.

## Checks

```bash
gofmt -l ./cmd ./internal     # must print nothing
go vet ./...
go test ./...
go test -race ./...
go build ./...
```

The dashboard checks are in [CONTRIBUTING.md](../CONTRIBUTING.md). Never
report a check as passing unless it ran and passed.

## Go conventions

### Where code goes

| Change | Location |
|---|---|
| REST endpoint | `cmd/controller/main.go` (`newRouterReserving`) |
| Error to HTTP status mapping | `writeAppError` in `cmd/controller/main.go` |
| CLI command | `cmd/atlas/main.go` plus its own file |
| Docker operation | a method on `*Manager` in `internal/docker/<area>.go` |
| Input validation | `internal/docker/validation.go` |
| Nginx generation | `internal/docker/proxy.go`, pure functions over the routes |

A new consumer that needs a seam declares a small interface in the
consumer package, asserts `var _ X = (*docker.Manager)(nil)`, and
extends the existing mock.

### Errors

- Classify Docker errors at the boundary (`errdefs.IsNotFound`,
  `errdefs.IsConflict`) and wrap a sentinel from
  `internal/docker/errors.go` with `%w`.
- Add a sentinel only when a caller must branch on it, and map it in
  `writeAppError` and the NDJSON message switch, with tests.
- Never swallow a non-NotFound inspect error. Do not reword existing
  sentinel messages; clients may match them.
- Client-facing messages are fixed strings; log details server-side.

### Context

- Handlers derive from `r.Context()` and bound it.
- Cleanup after cancellation uses a detached, bounded context
  (`context.WithTimeout(context.WithoutCancel(ctx), …)`).
- The CLI uses one top-level timeout per command and an HTTP client
  timeout larger than the server-side budget.

### Docker safety invariants

Every method that changes a container must inspect it first (NotFound
maps to `ErrNotFound`), refuse unless it carries
`atlas.managed=true` (`ErrUnmanaged`), then act. Creation paths set the
`atlas.managed`, `atlas.app` and route labels and remove what they
created, with a detached context, if a later step fails. Commands run
inside `atlas-proxy` are constant strings; request data never reaches a
shell or the Nginx configuration without the name and hostname checks.

### Concurrency

- Every goroutine has an owner, an exit tied to `ctx` and a way to
  report errors.
- NDJSON streams have a single writer, stop after the first write
  error, flush after each event and never write after the handler
  returns.
- `proxySyncer` is the only owner of proxy reconciliation in a process.
- State shared between goroutines needs a mutex; run `go test -race`.

## Tests

| Tier | Needs | Files |
|---|---|---|
| Unit | nothing; `DOCKER_HOST` points at a nonexistent socket in CI | `*_test.go` |
| Isolated integration | a disposable, marked daemon; uniquely named resources | `*_integration_test.go` with `requireIntegration` |
| Shared Atlas | a disposable, marked daemon after `atlas init` | `*_integration_test.go` with `requireSharedAtlasEnv` |

- Prefer table-driven unit tests with the existing mocks and
  `httptest`.
- Inject failures: Docker errors, cancellation, client disconnect,
  invalid Nginx configuration.
- Every bug fix gets a regression test that fails without the fix.
- Integration tests never run against an everyday Docker daemon; see
  [testing-integration.md](testing-integration.md).

## Security

- Never commit secrets, tokens, password hashes or `.env` files.
- Never expose the Docker socket or bind management services beyond
  loopback.
- Never delete Docker resources Atlas does not own.
- Destructive operations need explicit confirmation.

## Git

- Feature branches and pull requests; merges use merge commits.
- No force-pushes to shared branches and no history rewriting.
- Commit messages are imperative, prefixed with the area
  (`controller:`, `dashboard:`, `docs:`).
