# Atlas Controller Security

This document describes how the Atlas Controller (`cmd/controller`)
protects its REST API (M0 request hardening and M5a API token
authentication), and what it does not protect against.

## Trust boundary

The Controller listens only on loopback: `127.0.0.1:9000` by default,
or the address in `ATLAS_CONTROLLER_ADDR`, which must also be loopback
(`127.0.0.1`, `[::1]` or `localhost`, see
[Listen address and CLI URL](#listen-address-and-cli-url)). Every
request must also carry the API token in `ATLAS_API_TOKEN` (see
[API token authentication](#api-token-authentication)); anything that
holds the token and can reach the address has full control of
Atlas-managed containers. Authentication fails closed: the Controller
refuses to start without a token. Only an explicit
`ATLAS_API_AUTH=disabled` runs it with **no authentication** (it then
logs a warning at startup): anything that can open a TCP connection to
that address and pass the request checks below is trusted.

The M0 request checks are **not authentication**. They stop web pages in
a browser from using the Controller. Only the API token stops other
software on the same machine.

## Threat model

| Threat | Description |
|---|---|
| Cross-site request forgery (CSRF) | A page the user visits sends `fetch`/form requests to `http://127.0.0.1:9000` (for example `POST /deploy` or `DELETE /apps/{id}`). The browser sends them even though the page cannot read the response. |
| DNS rebinding | An attacker's hostname (for example `evil.example`) first resolves to the attacker's server, then to `127.0.0.1`. The page becomes "same-origin" with the Controller and can read and write the API. The browser still sends `Host: evil.example:9000`. |

## Controls

The browser checks run in `requireLocalRequest` and the token check in
`requireAPIToken` (`cmd/controller/security.go`), in the order below,
before routing and before any request body is read. They apply to every
route, including unknown paths and `OPTIONS` preflights. `main` runs
`newServer`, which binds the validated loopback listen address (default
`127.0.0.1:9000`) and serves `newHandler` (these
middlewares wrapped around the router). A test fails if `newServer`
changes; `main` must keep calling `newServer`. (The one exception:
`OPTIONS *` is answered by Go's HTTP server itself, before any Atlas
check including the API token runs, with an empty 200 and no CORS
headers. It reveals only that a server is listening.)

| Order | Check | Rejected when | Status |
|---|---|---|---|
| 1 | Host | `Host` is not exactly `localhost`, `127.0.0.1` or `[::1]` (case-insensitive) with an optional port `1`-`65535` (digits only, no leading zero). Alternate spellings such as `127.1`, `2130706433`, `[0:0:0:0:0:0:0:1]`, zone IDs, `localhost.`, `0.0.0.0` and `host.docker.internal` are rejected. | 403 `{"error":"forbidden"}` |
| 2 | Browser origin | An `Origin` header is present (any value, including empty or `null`), or `Sec-Fetch-Site` is present with any value other than a single `none`. | 403 `{"error":"forbidden"}` |
| 3 | Content-Type | For methods other than `GET`/`HEAD`: a `Content-Type` is sent or a body may be present, and the media type is not `application/json` (parameters such as `charset` allowed; unparsable values rejected). `POST /deploy`, `POST /deploy/stream` and `POST /redeploy/stream` always require `application/json`, even with an empty body. | 415 `{"error":"content type must be application/json"}` |
| 4 | API token (always, unless the Controller runs with `ATLAS_API_AUTH=disabled`) | The request does not carry exactly one valid `Authorization: Bearer <token>` header matching the configured token. Applies to every path, including `/health` and unknown paths. | 401 `{"error":"unauthorized"}` |

Because checks 1-3 run first, a forged `Host`, a browser `Origin` or a
non-JSON body is refused with 403/415 whether or not a valid token is
sent; the 401 response is only reached by requests that otherwise look
like a local, non-browser client.

Requiring `application/json` blocks the CSRF "simple requests"
(`text/plain`, form, multipart) that browsers send without a CORS
preflight. The Controller never sends `Access-Control-*` headers, so
preflights fail and cross-origin pages cannot read responses.

Rejections use fixed response bodies and never echo request values. Each
rejection is logged once:

```
rejected request: reason=<host|browser-origin|content-type|auth> method="…" path="…" host="…"
```

Logged values are truncated to 128 bytes and quoted. The `Origin` value,
the `Authorization` header and the query string are not logged.

## Listen address and CLI URL

Since M5b ([ADR-0006](adr/0006-configuration.md)) both ends are
configurable, but only to loopback. The rules are in
`internal/controladdr`.

| Variable | Used by | Default | Accepted values |
|---|---|---|---|
| `ATLAS_CONTROLLER_ADDR` | Controller | `127.0.0.1:9000` | `host:port` with host exactly `127.0.0.1`, `[::1]` or `localhost` (normalized to `127.0.0.1`) and port `1`-`65535` |
| `ATLAS_CONTROLLER_URL` | CLI | `http://127.0.0.1:9000` | `http://host:port` with host exactly `127.0.0.1`, `[::1]` or `localhost`, an explicit port, and no credentials, path, query or fragment (`localhost` is normalized to `127.0.0.1`) |

- **Fail closed.** A set but invalid value, including an empty one, is
  an error; neither side falls back to the default. The Controller exits
  with `configuration error: invalid ATLAS_CONTROLLER_ADDR: …` before it
  contacts Docker; the CLI prints `Error: invalid ATLAS_CONTROLLER_URL:
  …` and sends no request. Values are not trimmed.
- **No remote bind.** `0.0.0.0`, `::`, LAN and public addresses, other
  `127/8` addresses, IPv4-mapped IPv6 and zone IDs are refused. Use an
  [SSH tunnel](#remote-management-via-ssh-tunnel) for remote management.
- **No https.** The Controller serves plain HTTP on loopback, so
  `https://` URLs are refused rather than failing with a TLS error.
- **Token guard.** When `ATLAS_API_TOKEN` is set, the CLI refuses to
  send it to anything but an `http` URL with a loopback host
  (`refusing to send API token to non-loopback controller URL`), even if
  such a URL reached the request code by another path.
- **No secrets in output.** Errors never echo the configured value (a
  URL may contain a password). At startup the Controller logs
  `configuration: listen=<addr> (source=default|ATLAS_CONTROLLER_ADDR) auth=enabled|disabled`,
  `configuration: base_domain=<domain> (source=default|ATLAS_BASE_DOMAIN)`
  and `Atlas Controller listening on <addr>`; none contains the token.
- **Host allowlist unchanged.** The `Host` check accepts any valid port,
  so a custom listen port needs no further configuration.

## API token authentication

Set the same value in the environment of the Controller and of the
`atlas` CLI:

```bash
export ATLAS_API_TOKEN="$(openssl rand -hex 32)"
```

**Storing the token.** Generate it once into a file only you can read,
and load it from there; never type or paste the literal value as a
command-line argument (it would land in shell history and `ps`):

```bash
umask 077
mkdir -p ~/.config/atlas
printf 'ATLAS_API_TOKEN=%s\n' "$(openssl rand -hex 32)" > ~/.config/atlas/controller.env
chmod 600 ~/.config/atlas/controller.env

# In each shell that runs the Controller or the CLI:
set -a; . ~/.config/atlas/controller.env; set +a
```

On Linux under systemd, point the service at the same kind of file with
`EnvironmentFile=/etc/atlas/controller.env` (mode `0600`, owned by the
service user). Do not use an inline `Environment=` line: `systemctl show`
reveals it. Never put the token into a deployment spec's `env`: deployed
apps would receive it.

- **Format.** 32 to 512 characters from the RFC 6750 `b64token`
  alphabet (`A-Z a-z 0-9 - . _ ~ + /`, optionally followed by `=`
  padding). The value is not trimmed: a trailing newline, carriage
  return or space is an error, not part of the token.
- **Startup (fails closed).** The Controller reads `ATLAS_API_TOKEN`
  and `ATLAS_API_AUTH` before connecting to Docker, and exits with a
  `configuration error` when:
  - `ATLAS_API_TOKEN` is unset or empty and `ATLAS_API_AUTH` is not
    `disabled`:
    ``ATLAS_API_TOKEN is not set; generate one with `openssl rand -hex 32`, or set ATLAS_API_AUTH=disabled to run without authentication (not recommended)``;
  - `ATLAS_API_TOKEN` is set but invalid (including whitespace-only);
  - `ATLAS_API_AUTH` has any value other than `disabled` (an empty value
    counts as unset);
  - both a non-empty `ATLAS_API_TOKEN` and `ATLAS_API_AUTH=disabled` are
    set (ambiguous).

  Neither the token nor its length is ever logged or echoed.
- **Explicit opt-out.** `ATLAS_API_AUTH=disabled` (exact, lowercase)
  with no token runs the Controller without authentication, logs
  `configuration: … auth=disabled` and
  `WARNING: API authentication disabled by ATLAS_API_AUTH=disabled; any
  local process can use the controller`. Use it only on a single-user
  machine without untrusted containers. The CLI does not read
  `ATLAS_API_AUTH`; with `ATLAS_API_TOKEN` unset it sends no
  `Authorization` header.
- **Request format.** Exactly one `Authorization` header of the form
  `Bearer <token>`: scheme case-insensitive, a single space, no extra
  whitespace. Two `Authorization` headers, comma-joined values, other
  schemes, tabs or double spaces are rejected. Tokens in the query string
  or in `Proxy-Authorization` are ignored.
- **Comparison.** The Controller keeps only the SHA-256 digest of the
  token and compares digests with `crypto/subtle.ConstantTimeCompare`.
- **Failure response.** `401` with body `{"error":"unauthorized"}`,
  `WWW-Authenticate: Bearer realm="atlas"` and `Cache-Control: no-store`.
  The response never says which part of the credential was wrong.
- **CLI.** When `ATLAS_API_TOKEN` is set, every CLI request sends
  `Authorization: Bearer <token>`. An invalid value is reported as an
  error before any request is sent. On `401` the CLI prints
  `controller requires a valid API token; set ATLAS_API_TOKEN to the
  controller's token`. The token never appears in CLI output. The CLI
  never follows a redirect (a `3xx` answer is reported as a failure), so
  the header is never resent elsewhere, and it escapes control
  characters in Controller-provided messages before printing them.
- **curl.** Read the header from a 0600 file so the token is not
  visible in the process list or shell history:
  `(umask 077 && printf 'Authorization: Bearer %s\n' "$ATLAS_API_TOKEN" > ~/.config/atlas/auth.header)`
  once, then `curl -H @"$HOME/.config/atlas/auth.header" http://127.0.0.1:9000/apps`.
- **Rotation.** Restart the Controller with the new value and update
  every client; there is no overlap period.

## Accepted clients

- The `atlas` CLI (`Host: 127.0.0.1:9000`, JSON body only on deploy and
  redeploy,
  `Authorization: Bearer` from `ATLAS_API_TOKEN` when set).
- `curl` with `-H "Content-Type: application/json"` for request bodies;
  body-less lifecycle calls (`curl -X POST …/apps/demo/stop`) need no
  `Content-Type`. With authentication enabled, every call also needs the
  `Authorization` header.
- SSH tunnels and port forwards that target `localhost` or `127.0.0.1`
  on any port, for example `ssh -N -L 127.0.0.1:19000:127.0.0.1:9000 host`
  then `ATLAS_CONTROLLER_URL=http://127.0.0.1:19000` (see
  [Remote management via SSH tunnel](#remote-management-via-ssh-tunnel)).
- Opening a `GET` URL directly in the browser address bar
  (`Sec-Fetch-Site: none`).

## Remote management via SSH tunnel

The Controller never listens on a network interface. To manage a remote
Atlas host, forward a local port to its loopback address over SSH.

1. **Server.** Run the Controller on loopback (the default
   `127.0.0.1:9000`, or a loopback `ATLAS_CONTROLLER_ADDR`). Set
   `ATLAS_API_TOKEN`; it is strongly recommended whenever a tunnel is
   used (see risks below).
2. **Client.** Open the tunnel with the local end bound to loopback:

   ```bash
   ssh -N -L 127.0.0.1:9000:127.0.0.1:9000 user@host
   ```

   Always write the local bind address `127.0.0.1`. Never use `-g`,
   `GatewayPorts`, `0.0.0.0` or `*` for the local end: that exposes the
   Controller to your network.
3. **Default URL.** With the same local port, the CLI's default
   `http://127.0.0.1:9000` works. SSH does not rewrite the `Host` header,
   so the Controller sees `Host: 127.0.0.1:9000` and accepts it.
4. **Different local port.** If port 9000 is taken on the client, pick
   another local port and point the CLI at it:

   ```bash
   ssh -N -L 127.0.0.1:19000:127.0.0.1:9000 user@host
   export ATLAS_CONTROLLER_URL=http://127.0.0.1:19000
   ```

   The `Host` allowlist ignores the port, so `Host: 127.0.0.1:19000` is
   accepted.
5. **Custom remote port.** If the server sets
   `ATLAS_CONTROLLER_ADDR=127.0.0.1:19500`, change the right-hand side:
   `-L 127.0.0.1:9000:127.0.0.1:19500`.
6. **Token.** Export the same `ATLAS_API_TOKEN` on the client (load it
   from a `0600` file as described above). It crosses the network only
   inside the encrypted tunnel.
7. **Risks.**
   - Every local user and process on the client can connect to the
     forwarded port while the tunnel is open, so the token is effectively
     required.
   - `atlas init` does not use the tunnel. It talks to Docker directly
     through `DOCKER_HOST`/`DOCKER_CONTEXT`, and the Nginx configuration
     path it bind-mounts refers to the Docker host's filesystem. Run
     `atlas init` on the Atlas host itself.
8. **Unsupported.** Binding the Controller to a LAN or public address,
   reverse proxies that rewrite `Host`, and Tailscale `serve`/`funnel`.

## Volume ownership

Since M2, a deploy may only mount named volumes that belong to the app
being deployed: local driver, with labels `atlas.managed=true` and
`atlas.app=<app name>`. Atlas creates missing volumes with these labels.
It rejects any other existing volume (unlabeled, owned by another app,
or using another driver) with `409 {"error":"Volume is not owned by this
application"}`, before any container is created. Atlas never relabels or
removes volumes. The check protects against API clients and mistakes,
not against anyone with Docker access, who can forge the labels. See
[volumes.md](volumes.md) for the lifecycle, limits, breaking changes and
the manual migration steps.

## Application proxy exposure

`atlas-proxy` serves deployed applications over plain HTTP and publishes
`80/tcp` on loopback only: `127.0.0.1:8080` by default, or the address in
`ATLAS_PROXY_ADDR`, which must be `127.0.0.1`, `[::1]` or `localhost`
([ADR-0007](adr/0007-app-reachability.md)). Serving applications on a
non-loopback interface is not supported in this release; `0.0.0.0`, LAN
and public addresses are refused, and there is no opt-in. Any local
process can reach the published apps; the proxy adds no authentication.

The proxy routes only hostnames of the form `<name>.<base domain>`, where
the base is the controller's `ATLAS_BASE_DOMAIN` (default `localhost`). A
container's `atlas.route.hostname` label is routed only if it equals that
exact value, so a label cannot claim another hostname or domain. `atlas
init` never recreates an existing proxy, and refuses to validate or start
a container named `atlas-proxy` that is not labeled `atlas.proxy=true`.
See [runtime.md](runtime.md#application-reachability).

## Residual risks and gaps

- **Authentication can be turned off explicitly.** With
  `ATLAS_API_AUTH=disabled`, any local process or OS user that can reach
  the Controller's loopback port (default `127.0.0.1:9000`) can use the
  full API; the header checks do not stop it. Never use the opt-out on a
  machine with other users or untrusted containers. Before this release
  an unset token silently disabled authentication; it is now a startup
  error ([ADR-0006 amendment](adr/0006-configuration.md#amendment-fail-closed-api-authentication)).
- **Containers on Docker Desktop and Colima** may reach the host loopback
  through `host.docker.internal` (or a gateway address) and can send any
  `Host` header they like. With authentication disabled they can control Atlas; with a
  token they must also know it.
- **The token is a single shared bearer secret.** Anyone who can read
  the environment of the Controller or CLI process (same OS user, root,
  `/proc/<pid>/environ`, shell history, dotfiles) can use it. There are
  no scopes, per-client tokens, expiry or revocation short of a restart
  with a new value.
- **No transport encryption.** The token travels in clear text over
  loopback HTTP. This is acceptable only because the Controller is bound
  to loopback; do not expose it on a network interface.
- **No rate limiting** of failed authentication attempts. A 32+
  character random token makes guessing impractical, but failures are
  only logged, not throttled.
- **Clients that strip `Origin`** (old browsers, extensions, proxies)
  can still send body-less lifecycle `POST`/`DELETE` requests (stop,
  start, restart, delete, rollback). Deploy and redeploy requests are
  still blocked by the Content-Type check.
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
  non-loopback address remain unsupported: the token without TLS does
  not make network exposure safe. `ATLAS_CONTROLLER_ADDR` refuses
  non-loopback addresses.
- **Any port is accepted** in the `Host` header. Anything that forwards
  traffic to the Controller's port while keeping a `localhost`/`127.0.0.1`
  Host is trusted the same as a direct local client.

## Container runtime hardening

Atlas applies a fixed runtime policy to every container it creates
(details and compatibility notes in
[runtime.md](runtime.md#container-runtime-hardening)):

| | Application containers (deploy and redeploy) | `atlas-proxy` (newly created) |
|---|---|---|
| Capabilities | drop `ALL`, add `CHOWN DAC_OVERRIDE FOWNER FSETID KILL NET_BIND_SERVICE SETGID SETUID` | drop `ALL`, add `CHOWN SETGID SETUID NET_BIND_SERVICE KILL` |
| `no-new-privileges` | yes | yes |
| Task limit (`pids-limit`) | 1024 | 512 |
| Memory / swap | spec `memory_mb`, no swap beyond it | 256 MiB, no swap |
| Privileged, host network, Docker socket | never | never |

Compared with Docker's defaults, this removes `NET_RAW` (raw sockets,
ARP/ICMP spoofing on the shared bridge), `MKNOD`, `SYS_CHROOT`,
`SETFCAP`, `SETPCAP` and `AUDIT_WRITE`, and stops setuid/setgid binaries
and file capabilities from raising privileges. There is no per-app
opt-out in the MVP.

Existing containers are never changed in place: apps adopt the policy
on their next deploy or redeploy, and an existing `atlas-proxy` keeps
its settings (and still validates) until it is recreated; `atlas init`
warns about it.

Residual risks:

- **No isolation between apps.** All apps share the `atlas-network`
  bridge and can reach each other on any port. Do not co-host mutually
  untrusted apps.
- **Cloud metadata egress.** Containers can reach the host's network,
  including cloud instance metadata (`169.254.169.254`) unless you block
  it, for example with a `DOCKER-USER` rule (see
  [runtime.md](runtime.md#residual-risks)).
- **No disk quotas.** Writable layers, named volumes and logs beyond the
  rotation limit share the host's disk.
- **Root inside the container.** Images that run as root still do so
  (without the dropped capabilities); user namespaces are not enabled.
- **Docker socket access is root-equivalent.** The controller's service
  user is in the `docker` group; protect that account accordingly.
