---
name: atlas-go-engineering
description: Atlas-specific Go implementation patterns — package placement, consumer-side interfaces, sentinel error wrapping and HTTP mapping, context and detached cleanup contexts, goroutine/stream safety, moby/moby/client SDK usage, ownership-label checks, benchmarks and pprof. Use when writing, refactoring, or reviewing Go code in cmd/atlas, cmd/controller, or internal/docker, adding a REST endpoint or CLI command, calling the Docker SDK, or investigating Go performance.
---

# Atlas Go engineering

Patterns below are taken from the current code; match them unless the
task is explicitly to change them. Before editing, read the target file
and its `_test.go` neighbors.

## 1. Where code goes

| Change | Location | Pattern to copy |
|---|---|---|
| REST endpoint | `cmd/controller/main.go` `newRouter` | `mux.HandleFunc("POST /apps/{id}/stop", ...)`, `r.PathValue("id")` |
| Error → status mapping | `writeAppError` in `cmd/controller/main.go` | `errors.Is` switch |
| CLI command | `cmd/atlas/main.go` switch + own file | `lifecycle.go` (`appActionAt(baseURL, …)` for testability) |
| Docker operation | `internal/docker/<area>.go` method on `*Manager` | `StopApp`, `DeleteApp` |
| Input validation | `internal/docker/validation.go` | `DeploySpec.Validate`, anchored regexes |
| Nginx generation | `internal/docker/proxy.go` | pure functions over `[]ProxyRoute` |
| Test-only knobs | unexported options struct | `proxyOptions` / `defaultProxyOptions()` |

Need a seam for a new consumer? Declare a small interface **in the
consumer package**, add `var _ X = (*atlasdocker.Manager)(nil)`, and
extend the existing mock. Do not add interfaces in `internal/docker`.

## 2. Errors

- Classify at the Docker boundary with `errdefs.IsNotFound` /
  `errdefs.IsConflict` (`github.com/containerd/errdefs`), then wrap a
  sentinel: `fmt.Errorf("%w: application %s already exists", ErrConflict, name)`.
- Add a new sentinel to `internal/docker/errors.go` only if a caller must
  branch on it; then add its case to `writeAppError` **and** the NDJSON
  message switch in `POST /deploy/stream`, plus a test for each.
- Never swallow a non-NotFound inspect error (see `DeployApp` step 1).
- New error strings: lowercase, no trailing punctuation. Do not reword
  existing sentinels — tests and clients may match their text.
- Client-facing messages are fixed strings; raw `err.Error()` is only
  returned for `Validate()` errors. Log details with `log.Printf`.

## 3. Context

- Handlers: derive from `r.Context()` and bound it
  (`context.WithTimeout(r.Context(), 5*time.Minute)` for deploys).
- Cleanup after cancellation must use a detached, bounded context.
  Existing code uses `context.WithTimeout(context.Background(), …)`; for
  new code prefer `context.WithTimeout(context.WithoutCancel(ctx), …)` so
  values survive while cancellation does not.
- Work that must complete after the client leaves (proxy sync) uses its
  own timeout — see `proxySyncer.Trigger` (cmd/controller/reconcile.go).
- CLI: one top-level `context.WithTimeout` per command plus an
  `http.Client{Timeout: …}` sized to the server-side budget (deploy 6m >
  controller 5m).

## 4. Ownership and safety invariants (Docker code)

Every method that mutates a container must:

1. `ContainerInspect` first; map NotFound → `ErrNotFound`.
2. Refuse unless `Config.Labels["atlas.managed"] == "true"` → `ErrUnmanaged`.
3. Act, then return; the controller triggers proxy sync.

Creation paths must set `atlas.managed`, `atlas.app`, and route labels,
and remove the created container (detached ctx) if a later step fails.
Shell run inside `atlas-proxy` via `execProxyCommand` must be a constant
string; never interpolate request data into shell or Nginx config
without the name/hostname regex check.

## 5. moby/moby/client SDK (v0.6.x API)

- Calls take an options struct and return a result struct:
  `m.client.ContainerList(ctx, client.ContainerListOptions{})` → `result.Items`;
  `ContainerInspect(...)` → `result.Container`.
- Types live in `github.com/moby/moby/api/types/{container,network,mount}`;
  ports via `network.MustParsePort("80/tcp")`, IPs via `netip`. Do not
  mix in old `docker/docker` or `go-connections/nat` types.
- Streams (image pull, logs, exec attach) must be fully drained or
  closed; demux non-TTY logs with `stdcopy.StdCopy`; cap reads with
  `io.LimitReader` and handle frame truncation.
- Always pass `ctx`; never `context.TODO()` in production paths.

## 6. Concurrency

- Every goroutine needs an owner, an exit path tied to `ctx`, and a way
  to report errors. Prefer no goroutine at all in handlers.
- NDJSON streaming: single writer goroutine (the handler); stop emitting
  after the first encode error and `cancel()` (see `emit`); flush after
  each event; never write after the handler returns.
- `proxySyncer` is the only owner of proxy reconciliation in one process;
  do not add parallel sync paths that bypass it.
- Shared mocks/state touched from multiple goroutines need a mutex; run
  `go test -race` on the package.

## 7. Performance (evidence first)

Docker API round trips dominate; count them before micro-optimizing.
No benchmarks exist yet. Good first candidates: `GenerateNginxAppServers`,
`DeploySpec.Validate`, route filtering in `DiscoverProxyRoutes`.

```go
func BenchmarkGenerateNginxAppServers(b *testing.B) {
    routes := make([]ProxyRoute, 200) // fill realistically
    for b.Loop() {                    // Go 1.24+
        if _, err := GenerateNginxAppServers(routes); err != nil {
            b.Fatal(err)
        }
    }
}
```

```bash
go test -run '^$' -bench . -benchmem -count 10 ./internal/docker > old.txt
# change code, re-run > new.txt; compare (benchstat needs owner approval to install)
go test -run '^$' -bench BenchmarkX -cpuprofile cpu.out -memprofile mem.out ./internal/docker
go tool pprof -top cpu.out
```

Report before/after numbers; keep profiles out of the repo.

## 8. Simplicity checklist (before handing off)

- [ ] Change sits in the package from §1; no new package or interface without need
- [ ] Contracts unchanged (routes, JSON fields, status codes, CLI args/output, `DeployEvent`)
- [ ] Errors wrapped with `%w`, classified via sentinels, mapped in both REST and NDJSON paths
- [ ] Every I/O call has a bounded `ctx`; cleanup uses a detached bounded ctx
- [ ] Ownership check precedes every mutation
- [ ] No unclosed bodies/streams; no goroutine without exit path
- [ ] Functions stay readable top-to-bottom; no speculative options or flags
- [ ] Tests added per `atlas-test-engineering`
- [ ] `gofmt -l`, `go vet`, `go test` (and `-race` if concurrency touched) actually run
