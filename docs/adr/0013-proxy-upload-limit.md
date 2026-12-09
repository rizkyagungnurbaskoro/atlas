# ADR-0013: Fixed 12 MiB request body limit for application server blocks

- Status: Accepted
- Date: 2026-12-09
- Deciders: repository owner
- Related: [ADR-0004](0004-proxy-reconciliation.md),
  [runtime.md](../runtime.md#serving-apps-to-other-machines-first-release)

## Context

The generated Nginx server blocks set no `client_max_body_size`, so the
Nginx default of 1 MiB applied to every hosted application. Applications
that accept uploads (for example photographs of up to 10 MB) received
`413` from `atlas-proxy` for any larger request, even though the same
request worked on the app's direct `127.0.0.1:<host_port>`.

## Decision

Every generated application server block sets
`client_max_body_size 12m;` (`proxyMaxBodySize` in
`internal/docker/proxy.go`).

- The limit is fixed and global. It is not configurable per app, so the
  deploy spec, the REST API and the CLI are unchanged.
- It leaves room for a 10 MB payload plus multipart overhead.
- The default (unknown host) server block is unchanged.
- The limit is a ceiling for the proxy only. Each application must still
  validate and limit its own uploads; a smaller application limit
  answers requests between its limit and 12 MiB with its own error.
- Existing routes pick up the change through the normal proxy
  synchronization and reconciliation (ADR-0004): the config content
  differs, so once `atlas-proxy` is running the next sync writes, validates and reloads it.

## Consequences

- Positive: uploads up to 12 MiB reach applications. No contract change.
- Negative: an app that expects the old 1 MiB ceiling now receives larger
  bodies and must enforce its own limit. A fixed value cannot serve apps
  that need more than 12 MiB; a per-app field would be a spec change for
  a later ADR.
- Uploads up to 12 MiB are buffered by Nginx (`proxy_request_buffering` is
  unchanged), so they use proxy memory and temporary disk space.
- Unchanged: no `proxy_read_timeout` or WebSocket support is added.

## Verification

`TestGenerateNginxAppServersGolden` and
`TestGenerateNginxAppServersBodyLimit` pin the generated blocks.
