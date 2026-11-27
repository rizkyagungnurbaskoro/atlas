# ADR-0012: Web dashboard as a server-side backend (BFF) for the loopback Controller

- Status: Proposed
- Date: 2026-11-26
- Deciders: repository owner
- Related: [ADR-0006](0006-configuration.md) (loopback-only, token guard),
  [ADR-0009](0009-redeploy-rollback.md), [security.md](../security.md),
  [api.md](../api.md), [mvp-progress.md](../mvp-progress.md#v020-dashboard-program)

## Context

- The Controller serves plain HTTP on loopback only and refuses any other
  bind (`internal/controladdr`, `cmd/controller/security.go`).
- Every request passes these checks before routing, in order: the Host
  allowlist, the non-browser check, a JSON Content-Type, then the Bearer
  token. The non-browser check refuses any `Origin` header and any
  `Sec-Fetch-Site` other than `none`. So a browser cannot call the
  Controller even when it holds the token.
- The API uses one shared bearer secret, with no scopes and no expiry.
  Anything that holds it controls every Atlas-managed container.
- The 13 routes are registered in `cmd/controller/main.go` and
  `cmd/controller/redeploy.go`. Closing the client connection cancels an
  NDJSON stream, and a canceled redeploy rolls back.
- Neither inspect nor list returns environment values. Deploy-spec errors
  echo environment keys, never values.
- App `host_port`s are published on `127.0.0.1`
  (`internal/docker/manager.go`). The proxy listens on `127.0.0.1:8080`.
- Owner requirements:
  - Next.js App Router, React, strict TypeScript, Tailwind and shadcn/ui.
  - OpenAPI-generated types, Vitest and Playwright.
  - The token never reaches browser JavaScript.
  - The Controller stays loopback-only.
  - CSRF protection, and no Docker access from the frontend.
  - No secrets in logs, and no API or CLI contract changes.

## Decision

### 1. Layout

`dashboard/` is a standalone Node 24 LTS project with its own
`package.json` and a committed lockfile (`npm ci`), outside the Go
module.

- It is built with `output: "standalone"`, `poweredByHeader: false` and
  `NEXT_TELEMETRY_DISABLED=1`.
- The dashboard depends on `api/openapi.json`. Go code never depends on
  `dashboard/`.

### 2. BFF

The browser talks only to the Next.js server.

- **Reads and mutations.** Reads go through server components.
  Mutations and streams go through `/api/*` route handlers. Server
  Actions are not used, so one CSRF control covers every mutation.
- **One module for Controller access.** All of it is in
  `src/lib/server/controller.ts`, which imports `server-only`.
- **Configuration.**
  - `ATLAS_API_TOKEN` is validated with the `apiauth` rules (32 to 512
    b64token characters, not trimmed).
  - `ATLAS_CONTROLLER_URL` follows the ADR-0006 CLI rules: `http://host:port`,
    where the host is `127.0.0.1`, `[::1]` or `localhost` (normalized to
    `127.0.0.1`), with an explicit port and nothing else.
  - An invalid value fails startup with an error that does not echo it.
  - `ATLAS_BASE_DOMAIN` and `ATLAS_PROXY_ADDR` (amended for v0.2.1) are
    read with the same rules as `internal/appaddr`, and only to build app
    links. Both implementations run the same test vectors
    (`internal/appaddr/testdata/addr_vectors.json`).
- **Outbound requests.** Each request to the Controller is sent with
  `node:http` and a fresh set of headers:
  - `Authorization`, `Accept`, and `Content-Type: application/json` only
    when a body is sent.
  - Incoming browser headers are never copied. No `Origin`,
    `Sec-Fetch-*` or `Cookie` header reaches the Controller.
  - Body-less calls send no body at all.
  - Redirects are not followed, and nothing is cached.

### 3. Bind

- The launcher `dashboard/scripts/start.mjs` validates
  `ATLAS_DASHBOARD_ADDR` (default `[::1]:3000`) with the ADR-0006
  listen rules. It then sets `HOSTNAME` and `PORT` and loads the
  standalone server.
- `next start` is not supported, because it binds every interface by
  default.
- `instrumentation.ts` checks `HOSTNAME` again and exits when it is not
  loopback. This is a backstop only: it runs after the socket is open,
  so the launcher is the enforcing check.
- **v0.2.0 has no non-loopback bind and no opt-in.** There is no TLS, so
  the password and the cookie would cross the network in clear text.
  Remote access is an SSH local forward only.

### 4. Dashboard host and Host allowlist (amended 2026-11-26)

**Default host.** The dashboard binds `[::1]:3000` and answers only on
the host `[::1]` (`ATLAS_DASHBOARD_HOST`, default `[::1]`), on any
port.

- **Why `[::1]`.** Cookies ignore the port, and Atlas publishes every
  app `host_port` on `127.0.0.1` only (`internal/docker`), never on
  `::1`. So no app can serve a page on the dashboard's host on any port,
  and no app page can be same-site with the dashboard.
- **Second hop (architect review).** An app page can navigate the
  browser to `http://[::1]:<its host_port>`. That fails to connect,
  because nothing listens there. With a `.localhost` name, the same
  navigation reached the app: its page was then same-site, and its own
  `fetch` carried the cookie. This is verified in Chromium and Firefox.
- **Proxy.** If the proxy is moved to `[::1]:8080`, a request with
  `Host: [::1]` hits Nginx's default server (`404`), never an app.

**Fallback name.** `ATLAS_DASHBOARD_HOST` may instead name a host under
`.localhost` with one label containing `_`, for example
`atlas_dashboard.localhost`, bound on `127.0.0.1`. Use it only on hosts
without IPv6 loopback.

- No app shares that host name, because app names and base domains
  cannot contain `_`.
- It is weaker: the second hop above works against it.
- The launcher prints a warning when it is used.

**Other hosts.**

- A page `GET`/`HEAD` on another loopback name (`127.0.0.1`,
  `localhost`, and `[::1]` in name mode) gets a `421` HTML page that
  links to the dashboard URL.
  - It is a page, not a redirect: Next.js rewrites a same-origin
    `Location` to a relative one, which would loop.
  - The link keeps the path, drops the query and is HTML-escaped, and
    the page runs no script.
- All other requests on those names, and any other Host, get `403`.
  This is still the DNS rebinding defense.
- Ports must be canonical (no leading zero).

### 5. Authentication (single operator)

- **Password hash.** `ATLAS_DASHBOARD_PASSWORD_HASH` holds a value in the
  form `scrypt$N=131072,r=8,p=1$<salt b64>$<hash b64>`, made with
  `node:crypto` (no dependency).
- **Hash helper.** `dashboard/scripts/hash-password.mjs` reads the
  password from a TTY with echo off, or from stdin, never from argv. The
  minimum length is 12 characters.
- **Verification.**
  - Comparison uses `timingSafeEqual`.
  - Checks are serialized: one scrypt at a time, with at most 4 waiting,
    then `429`. This bounds memory at about 128 MiB per hash.
- **Rate limiting.** Every client looks like loopback, so the limit is
  global.
  - After 5 consecutive failures, logins are delayed exponentially, up to
    60 seconds, with `Retry-After`.
  - There are delays only, never a hard lockout.
- **No way to turn it off.** The dashboard refuses to start without a
  valid hash, and there is no auth-disabled mode.

### 6. Sessions

- **ID and storage.**
  - Each session has a random 256-bit ID (base64url).
  - The in-memory store is keyed by SHA-256 of the ID and kept as a
    `globalThis` singleton.
- **Expiry.**
  - A session expires after 30 minutes idle, or 12 hours in total.
  - Login issues a new ID, so a session cannot be fixed in advance.
  - Logout deletes the entry, and a restart logs everyone out.
  - The dashboard runs as a single process only.
- **Background polling.** Pages poll only while the tab is visible and
  for 10 minutes after the last user interaction, so polling cannot
  keep an unattended session alive past the idle expiry.
- **Cookie.** `__Host-atlas_session; HttpOnly; Secure; SameSite=Strict;
  Path=/`, with no `Domain` and no `Max-Age`.
- **Browser support.** Chromium and Firefox accept Secure cookies on
  `http://localhost` and `http://127.0.0.1`, because they treat loopback
  as a secure context. WebKit is unverified (owner decision O2).
- **Where sessions are checked.** Every route handler and every
  server-side data read call `requireSession()`. Proxy middleware is not
  trusted for authentication (the CVE-2025-29927 class): it only adds
  headers, applies the Host check and redirects.

### 7. CSRF

Every non-GET/HEAD `/api/*` request, including login and logout, must
pass these checks in order:

1. The Host allowlist.
2. `Origin` is present and is exactly `http://<Host>`. `Sec-Fetch-Site`,
   if present, is `same-origin`.
3. A body is sent as `Content-Type: application/json`, which forces a
   preflight for any cross-origin request.
4. After login, `X-CSRF-Token` equals the session's synchronizer token
   (32 bytes, compared with `timingSafeEqual`).

SameSite=Strict is defense in depth only, because other ports on the
same loopback host are *same-site*. Login passes checks 1 to 3 without a
token issued before the session. Login CSRF has no target account: there
is one operator, and the attacker does not know the password.

### 8. BFF API

- The routes are a fixed allowlist (below), with no generic passthrough.
- `{id}` must match `^[a-z][a-z0-9-]{0,39}(_previous)?$`. Container IDs
  are not accepted, which avoids ambiguous ID prefixes.
- A request body is at most 1 MiB and must be one JSON object.
- The Controller stays the semantic validator, so the BFF keeps no
  second rule set.

### 9. Errors

- Controller JSON errors pass through with the same status.
- A Controller `401` becomes
  `502 {"error":"dashboard is not authorized by the controller"}`, so a
  wrong token does not look like an expired session.
- A plain-text `404` or `405` from an older Controller becomes
  `502 {"error":"controller does not support this operation"}`.
- A refused connection becomes `502 {"error":"controller unreachable"}`,
  and a BFF timeout becomes `504`.
- The dashboard's own errors are `401 {"error":"session required"}` and
  `403 {"error":"forbidden"}` (Host, Origin or CSRF). Their messages are
  fixed and never echo input.

### 10. Streams

- **Pass-through.** Deploy and redeploy return the Controller's body byte
  for byte, as `application/x-ndjson`, with `Cache-Control: no-store`
  and `X-Accel-Buffering: no`.
- **Cancellation.** `request.signal` is wired to the upstream request,
  so closing or reloading the tab cancels the operation, like Ctrl-C in
  the CLI. A client-side navigation inside the dashboard keeps the
  document alive and does not cancel it (verified by E2E).
- **Guard.** While a stream is open, the UI warns on `beforeunload`,
  because a canceled redeploy rolls back.
- **Parsing.** The client parses line by line, with a 64 KiB cap per
  line. A stream that ends without a final event means the outcome is
  unknown: the UI refreshes the app list.

### 11. Logs

- While the detail page is visible, the UI polls
  `GET /api/apps/{id}/logs` every 5 seconds. Polling pauses when the tab
  is hidden.
- There is no follow endpoint in v0.2.0.
- Logs render as text only, with control characters stripped.

### 12. Environment values and secrets

- **In the UI.** Values are entered in masked inputs and kept only in
  React state. They never go into URLs, browser storage or logs, and are
  cleared after submit.
- **In the BFF.** It never logs request bodies, headers or NDJSON
  content. If an access log is added, each line is at most
  `method route status duration`; v0.2.0 D1 and D2 log only startup
  and configuration errors.
- **On redeploy.** The Controller cannot return environment values, so
  the redeploy form cannot pre-fill them. The operator re-enters every
  value.

### 13. Response headers (all responses)

- **CSP** with a nonce per request:
  `default-src 'self'; script-src 'self' 'nonce-…' 'strict-dynamic';
  style-src 'self' 'nonce-…'; style-src-attr 'unsafe-inline';
  img-src 'self' data:; connect-src 'self'; object-src 'none';
  base-uri 'none'; form-action 'self'; frame-ancestors 'none'`.
  `'unsafe-eval'` is allowed only in `next dev`.
- **Other headers.**
  - `X-Content-Type-Options: nosniff` and `Referrer-Policy: no-referrer`.
  - `Cross-Origin-Opener-Policy: same-origin` and
    `Cross-Origin-Resource-Policy: same-origin`.
  - A restrictive `Permissions-Policy`.
- **Caching.** API and HTML responses use `Cache-Control: no-store`.
- **No HSTS**, because the dashboard serves plain HTTP only.
- **Redirect after login.** It accepts only same-origin relative paths.

### 14. Contract

- `api/openapi.json` (OpenAPI 3.1) describes all 13 Controller routes.
- `openapi-typescript`, a pinned dev dependency, generates
  `dashboard/src/lib/api/schema.d.ts`, which is checked in. CI regenerates
  it and fails on any difference.
- A Go test compares the spec's method and path set with the Controller's
  routes.

### 15. Process isolation

- The dashboard runs as its own OS user, *not* in the `docker` group.
- Its secrets come from a 0600 `EnvironmentFile`.
- It gets no Docker client and no Docker environment variables.

## Security boundaries and threat model

| Threat | Control | Residual |
|---|---|---|
| XSS steals the API token | The token lives only in the server environment and a `server-only` module; it never appears in props or HTML. CI builds with a canary token and searches the client assets for it | While a session is live, XSS can still drive the BFF (mitigated by the CSP and text-only rendering) |
| CSRF from any web page or another local port | Origin must equal `http://<Host>`, plus `Sec-Fetch-Site`, a JSON content type and the synchronizer token | A browser that sends no `Origin` on POST is blocked by the token check |
| DNS rebinding on :3000 | Host allowlist; cookies are bound to the host | None known |
| Session theft or fixation | 256-bit ID, HttpOnly, a new ID at login, idle and absolute expiry, logout revokes | R1 below |
| Password brute force (a local process or a tunnel) | scrypt, a global backoff, serialized verification | Delays only, so a local attacker can slow the operator down |
| The browser calls the Controller directly | The Controller refuses `Origin` and `Sec-Fetch-Site`; no CORS | None |
| SSRF or path abuse through the BFF | Fixed Controller URL (loopback literal), route allowlist, `{id}` pattern, no passthrough | None known |
| Secrets leak through logs, errors, caches or URLs | No body or header logging, fixed error messages, `no-store`, environment values only in POST bodies | App logs may contain app secrets; only a signed-in operator sees them |
| Malicious log or NDJSON content | Text rendering, control characters stripped, a line cap | None known |
| Clickjacking | `frame-ancestors 'none'` | None |
| npm supply chain | Lockfile, `npm ci`, few and pinned dependencies | Inherent to Node |
| Network exposure | The launcher enforces the loopback-only bind and the server re-checks it; the SSH tunnel is documented | Misusing the tunnel (`-g`) is the operator's responsibility |

**R1 (closed for apps reached directly on the server, section 4).** Cookies ignore the port. While
the dashboard served on `127.0.0.1`, the browser sent its cookie to
every app's `host_port`. On `[::1]`, no Atlas app can receive it,
directly or through a second hop.

What remains:

- **App ports forwarded over SSH without a bind address.** With remote
  access, `[::1]` is the operator's own machine. `ssh -L 5000:…`
  listens on `[::1]:5000` as well, so an app page could navigate the
  browser to `http://[::1]:5000/` and its requests there would carry
  the cookie. The documented rule is to forward app ports with an
  explicit `127.0.0.1:` local bind (docs/dashboard.md). Forwarding the
  proxy port is safe, because `Host: [::1]` reaches Nginx's default
  `404` server.
- **Local processes.** A process on the operator's machine that listens
  on `[::1]` or `[::]` (some dev servers bind all IPv6 addresses) would
  get the cookie if the operator opened it in the same browser.
- **Replaying a cookie.** Any local process holding a session cookie
  can replay it with a forged `Host`.

Mitigations are the short idle expiry and logout.

## BFF API contract (v0.2.0)

All routes need a session, except login. All non-GET routes need checks
1 to 4 of section 7; login needs checks 1 to 3.

| Method | Path | Controller | Success | Milestone |
|---|---|---|---|---|
| POST | `/api/auth/login` `{"password":string}` | none | `204` + Set-Cookie; `401 invalid credentials`; `429` + `Retry-After` | D1 |
| POST | `/api/auth/logout` | none | `204`, cookie cleared | D1 |
| GET | `/api/session` | none | `200 {csrf_token, idle_expires_at, expires_at}` | D1 |
| GET | `/api/health` | `GET /health` | `200` with the Controller's body; `502` when it is unreachable | D1 |
| GET | `/api/proxy/status` | `GET /proxy/status` | `200` | D1 |
| GET | `/api/apps` | `GET /apps` | `200` | D1 |
| GET | `/api/apps/{id}` | `GET /apps/{id}` | `200` | D1 |
| GET | `/api/apps/{id}/logs` | `GET /apps/{id}/logs` | `200` | D2 |
| POST | `/api/deploy/stream` (spec JSON) | `POST /deploy/stream` | `200` NDJSON | D2 |
| POST | `/api/apps/{id}/{stop,start,restart}` | the same | `200` | D2 |
| DELETE | `/api/apps/{id}` | the same | `200` | D2 |
| POST | `/api/redeploy/stream` (spec JSON) | `POST /redeploy/stream` | `200` NDJSON | D3 |
| POST | `/api/apps/{id}/rollback` | the same | `200` | D3 |

- `POST /deploy` (non-streaming) is intentionally not exposed.
- Success bodies are the Controller's, unchanged.
- Each upstream timeout is the Controller's limit plus 5 seconds, and
  streams are capped at 10 minutes.
- Destructive operations need the app's name typed in to confirm.

## Alternatives considered

| Option | Verdict |
|---|---|
| A. Next.js BFF with its own sessions (this ADR) | **Chosen.** Meets every owner requirement with no Go change |
| B. The browser calls the Controller with the token in JavaScript (CORS) | Rejected: the token would reach browser JavaScript, and the Controller's Origin check would have to change |
| C. The Go Controller serves the dashboard (embedded, with Go sessions) | Rejected for v0.2.0: it grows the Controller's attack surface and conflicts with the Next.js requirement |
| D. An auth library (Auth.js) or a session store backed by a database | Rejected: one operator and no identity provider; more dependencies and state, with no requirement for either |
| E. A one-time login URL printed to the logs instead of a password | Deferred: simpler, but access to the logs becomes a credential |
| F. A logs follow endpoint (NDJSON) | Deferred: needs a new Controller route, and polling meets v0.2.0 |
| G. Do nothing (CLI only) | Viable, but misses the v0.2.0 goal |

## Consequences

**Positive**

- The Controller's API, CLI and Docker behavior do not change.
- The token stays on the server.
- The contract is machine-checked against the Controller's routes.

**Negative**

- Node is a second runtime to package, patch and audit.
- A restart logs the operator out.
- The dashboard runs as a single process, with no horizontal scaling.
- Environment values must be re-entered for every redeploy.
- Closing the tab cancels a deploy or redeploy.
- Risk R1 is closed for apps (section 4). Local processes on `[::1]`
  remain.
- The dashboard needs IPv6 loopback; the `_` name fallback is weaker.

## Owner decisions

Decided 2026-11-26:

- **Password login stays (O1).**
- **Supported browsers (O2).** Chromium and Firefox are supported.
  Safari without TLS is unsupported.
- **Loopback only (O4).** Management and dashboard access stay
  loopback-only.
- **Distinct host (O3).** The dashboard uses a distinct host, subject to
  the security review. After the architect's review the default is the
  `[::1]` literal (section 4), and the `_` name is only a fallback.

The original options follow.

- **O1.** Log in with a password hash (recommended), or with a one-time
  login URL (option E).
- **O2.** If WebKit rejects Secure cookies on `http://localhost`:
  declare Safari unsupported over plain HTTP (recommended), or allow a
  cookie without the `__Host-` prefix for loopback only.
- **O3.** Use a dedicated dashboard hostname to reduce R1, or only
  document R1 (recommended for v0.2.0).
- **O2 evidence (2026-11-26).** In Playwright WebKit on macOS the
  `Secure` session cookie is not kept over `http://127.0.0.1`: login
  succeeds, but the next page sends no cookie. Chromium and Firefox
  keep it. The CI matrix runs Chromium and Firefox only.
- **O4.** Confirm that v0.2.0 has no non-loopback bind, not even as an
  opt-in.
