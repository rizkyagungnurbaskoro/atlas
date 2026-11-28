# Contributing to Atlas

Thanks for your interest. Atlas is a small, single-maintainer project,
so please open an issue to discuss a change before you spend time on a
large pull request.

## Ground rules

- Security problems go through [SECURITY.md](SECURITY.md), never a
  public issue.
- Keep changes focused: one topic per pull request, no unrelated
  refactoring.
- Preserve the existing CLI, REST API and deploy-spec contracts. A
  change to them needs an issue first and usually an ADR in
  [docs/adr](docs/adr).
- Keep management loopback-only and keep secure defaults. Changes that
  widen what listens on the network will not be accepted.
- New dependencies need a reason.
- Never commit secrets, tokens, password hashes or `.env` files.

## Development setup

- Go at the version in `go.mod`.
- Docker Engine 28.0 or newer for running Atlas.
- Node.js 24 LTS for the dashboard (`dashboard/.nvmrc`).

See the [quick start](docs/quickstart.md) to run Atlas locally.

## Checks before a pull request

Go:

```bash
gofmt -l ./cmd ./internal     # must print nothing
go vet ./...
go test ./...
go test -race ./...
go build ./...
```

Dashboard (from `dashboard/`):

```bash
npm ci
npm run lint && npm run typecheck && npm test
npm run check:api             # the generated API types match api/openapi.json
npx playwright install chromium firefox && npm run test:e2e
```

**Integration tests never run against your everyday Docker daemon.**
They require a disposable daemon marked `atlas.test.disposable=true`
and run through `scripts/integration-test.sh`; see
[docs/testing-integration.md](docs/testing-integration.md). CI runs
them on a throwaway runner for every pull request.

## Pull requests

- Add or update tests for behavior changes; add a regression test for a
  bug fix.
- Update the documentation in `docs/` when behavior changes.
- Write commit messages in the imperative, prefixed with the area, for
  example `dashboard: …`, `controller: …`, `docs: …`.
- All CI workflows must pass.

By contributing, you agree that your contributions are licensed under
the [Apache License 2.0](LICENSE).
