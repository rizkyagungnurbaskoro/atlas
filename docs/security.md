# Atlas Controller Security

This document describes how the Atlas Controller (`cmd/controller`)
protects its REST API in milestone M0, and what it does not protect
against.

## Trust boundary

The Controller listens only on `127.0.0.1:9000` and has **no
authentication**. Anything that can open a TCP connection to that
address and pass the request checks below is trusted with full control
of Atlas-managed containers.

The request checks are **not authentication**. They stop web pages in a
browser from using the Controller. They do not stop other software on
the same machine.

## Threat model

| Threat | Description |
|---|---|
| Cross-site request forgery (CSRF) | A page the user visits sends `fetch`/form requests to `http://127.0.0.1:9000` (for example `POST /deploy` or `DELETE /apps/{id}`). The browser sends them even though the page cannot read the response. |
| DNS rebinding | An attacker's hostname (for example `evil.example`) first resolves to the attacker's server, then to `127.0.0.1`. The page becomes "same-origin" with the Controller and can read and write the API. The browser still sends `Host: evil.example:9000`. |

## Controls

All checks run in `requireLocalRequest` (`cmd/controller/security.go`),
before routing and before any request body is read. They apply to every
route, including unknown paths and `OPTIONS` preflights. `main` runs
`newServer`, which binds `127.0.0.1:9000` and serves `newHandler` (this
middleware wrapped around the router). A test fails if `newServer`
changes; `main` must keep calling `newServer`. (`OPTIONS *` is answered
by Go's HTTP server itself with an empty 200 and no CORS headers; it
never reaches the router.)

| Order | Check | Rejected when | Status |
|---|---|---|---|
| 1 | Host | `Host` is not exactly `localhost`, `127.0.0.1` or `[::1]` (case-insensitive) with an optional port `1`-`65535` (digits only, no leading zero). Alternate spellings such as `127.1`, `2130706433`, `[0:0:0:0:0:0:0:1]`, zone IDs, `localhost.`, `0.0.0.0` and `host.docker.internal` are rejected. | 403 `{"error":"forbidden"}` |
| 2 | Browser origin | An `Origin` header is present (any value, including empty or `null`), or `Sec-Fetch-Site` is present with any value other than a single `none`. | 403 `{"error":"forbidden"}` |
| 3 | Content-Type | For methods other than `GET`/`HEAD`: a `Content-Type` is sent or a body may be present, and the media type is not `application/json` (parameters such as `charset` allowed; unparsable values rejected). `POST /deploy` and `POST /deploy/stream` always require `application/json`, even with an empty body. | 415 `{"error":"content type must be application/json"}` |

Requiring `application/json` blocks the CSRF "simple requests"
(`text/plain`, form, multipart) that browsers send without a CORS
preflight. The Controller never sends `Access-Control-*` headers, so
preflights fail and cross-origin pages cannot read responses.

Rejections use fixed response bodies and never echo request values. Each
rejection is logged once:

```
rejected request: reason=<host|browser-origin|content-type> method="…" path="…" host="…"
```

Logged values are truncated to 128 bytes and quoted. The `Origin` value
is not logged.

## Accepted clients

- The `atlas` CLI (`Host: 127.0.0.1:9000`, JSON body only on deploy).
- `curl` with `-H "Content-Type: application/json"` for request bodies;
  body-less lifecycle calls (`curl -X POST …/apps/demo/stop`) need no
  header.
- SSH tunnels and port forwards that target `localhost` or `127.0.0.1`
  on any port, for example `ssh -L 19000:127.0.0.1:9000 host` then
  `http://localhost:19000`.
- Opening a `GET` URL directly in the browser address bar
  (`Sec-Fetch-Site: none`).

## Residual risks and gaps

- **Any local process or OS user** that can reach `127.0.0.1:9000` can
  use the full API. The header checks do not stop it.
- **Containers on Docker Desktop and Colima** may reach the host loopback
  through `host.docker.internal` (or a gateway address) and can send any
  `Host` header they like. A compromised or untrusted container can
  therefore control Atlas. Token authentication is planned for M5;
  consider bringing it forward.
- **Clients that strip `Origin`** (old browsers, extensions, proxies)
  can still send body-less lifecycle `POST`/`DELETE` requests (stop,
  start, restart, delete). Deploy requests are still blocked by the
  Content-Type check.
- **Browsers without Fetch Metadata** (for example Safari before 16.4)
  send neither `Sec-Fetch-Site` nor, for `GET`s, `Origin`. Cross-site
  link navigations and `no-cors` subresource `GET`s are therefore
  accepted. These `GET` routes are read-only and the attacker page cannot
  read the response. (Browsers with Fetch Metadata send
  `Sec-Fetch-Site: cross-site` for such requests, which is rejected; only
  address-bar or bookmark navigation sends `none`.)
- **Log flooding:** a hostile page can trigger many rejections, each of
  which writes a log line. Lines are bounded but not rate-limited.
- **Unsupported deployments:** Tailscale `serve`/`funnel`, reverse
  proxies that rewrite `Host`, and binding the Controller to a
  non-loopback address are not supported until M5 authentication.
- **Any port is accepted** in the `Host` header. Anything that forwards
  traffic to port 9000 while keeping a `localhost`/`127.0.0.1` Host is
  trusted the same as a direct local client.
