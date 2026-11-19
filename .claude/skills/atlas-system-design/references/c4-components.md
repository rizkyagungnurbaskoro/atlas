# Atlas C4 model (verified 2026-11-19 — re-verify before relying on it)

Re-check with:
`grep -n "HandleFunc" cmd/controller/main.go`,
`grep -n "^func (m \*Manager)" internal/docker/*.go`,
`grep -rn "^type .* interface" cmd internal`.

## Level 1 — System context

```mermaid
flowchart LR
  dev[Developer / operator] -->|atlas CLI| atlas[Atlas PaaS]
  user[End-user browser] -->|http://name.localhost:8080| atlas
  atlas -->|Docker Engine API via DOCKER_CONTEXT / DOCKER_HOST| engine[(Docker Engine)]
  engine -->|pull| registry[(Image registry)]
```

## Level 2 — Containers (deployable units)

| Unit | Source | Runtime | Notes |
|---|---|---|---|
| `atlas` CLI | `cmd/atlas` | host binary | Talks to the controller at hardcoded `http://127.0.0.1:9000` (`cmd/atlas/main.go:15`); `atlas init` talks to Docker directly |
| Controller | `cmd/controller` | host process | `127.0.0.1:9000`, no auth |
| Docker Manager | `internal/docker` | library in both binaries | Only package importing `moby/moby/client` |
| `atlas-proxy` | `infra/nginx/*.conf` + generated routes | container on `atlas-network`, host `127.0.0.1:8080` | Config bind-mounted read-only, routes written into the container |
| App containers | `DeploySpec` | containers on `atlas-network` | Labels: `atlas.managed`, `atlas.app`, `atlas.route.hostname`, `atlas.route.port` |
| Diagnostics | `cmd/dockercheck`, `cmd/proxycheck` | dev tools | Not part of runtime contract |

## Level 3 — Components

```mermaid
flowchart TB
  subgraph cli[cmd/atlas]
    main[main.go arg dispatch]
    deploy[deploy.go NDJSON client]
    life[lifecycle.go REST client]
    init[init.go + init_manager.go]
    ready[readiness.go]
    paths[paths.go ATLAS_HOME]
  end
  subgraph ctl[cmd/controller]
    router[newRouter ServeMux]
    stream[POST /deploy/stream emitter]
    errs[writeAppError]
    sync[syncProxyAfterChange + proxySyncMu]
  end
  subgraph dk[internal/docker]
    mgr[Manager lifecycle]
    spec[DeploySpec.Validate]
    img[images.go pull + classify]
    net[network.go atlas-network]
    disc[proxy.go DiscoverProxyRoutes/Generate]
    apply[proxy_apply.go Stage/Validate/Activate/Sync]
    pinit[proxy_init/validate/health]
    ctx[context.go endpoint resolution]
  end
  main --> deploy & life & init
  deploy & life -->|HTTP| router
  init -->|initializationManager| pinit & net
  router -->|AppManager| mgr
  stream -->|ProgressAppManager| mgr
  router --> sync -->|ProxySyncManager| apply
  mgr --> spec & img & net
  apply --> disc
```

Seams (consumer-owned interfaces): `AppManager`, `ProgressAppManager`,
`ProxySyncManager` (controller), `initializationManager` (CLI). Inside
`internal/docker`, `Manager` holds a concrete `*client.Client`; there is
no SDK seam, so Docker behavior is covered by integration tests only.

## Known structural debt (verified)

- Legacy `DeployApp` (fixed `atlas-web`) still in `AppManager` beside `DeployFromSpec`.
- All handlers inline in `cmd/controller/main.go` (~600 lines).
- `proxySyncMu` is a package global: correct for one controller process only.
- Proxy sync after deploy/lifecycle failure is logged, not retried or reconciled.
- No authentication; safety relies on loopback binding.
- `go test ./...` is not fully hermetic: `TestInspectAtlasProxyIntegration`
  (`internal/docker/proxy_init_test.go`) runs if a daemon is reachable.

## Describing a change

Show a before/after of only the affected Level-3 components, label new
edges with the interface or protocol, and mark removed edges explicitly.
