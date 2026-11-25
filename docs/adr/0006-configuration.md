# ADR-0006: Configure controller address and CLI URL by environment, loopback-only

- Status: Proposed
- Date: 2026-11-20
- Deciders: repository owner
- Related: MVP milestone M5b; M0 request hardening and M5a API token
  ([security.md](../security.md)); [ADR-0005](0005-graceful-shutdown.md)
  (listen failure at startup); operator guide
  [runtime.md](../runtime.md#running-under-systemd)

## Context

Before M5b, Atlas had no runtime configuration for where the Controller
listens or where the CLI connects:

1. **Hard-coded addresses.** The Controller listened on the constant
   `controllerAddr = "127.0.0.1:9000"` (`cmd/controller/security.go`),
   used by `newServer` and `net.Listen` in `run`
   (`cmd/controller/main.go`). The CLI sent every request to the constant
   `controllerURL = "http://127.0.0.1:9000"` (`cmd/atlas/main.go`).
   Port 9000 already in use, or a tunnel to a different local port,
   meant rebuilding the binaries.
2. **The CLI attaches the token to any URL.** `newControllerRequest`
   adds `Authorization: Bearer <token>` to whatever URL it is given. That
   was harmless with a constant URL, but a configurable URL could send the
   token in clear text to another machine.
3. **The Host allowlist is port-agnostic by contract.** `isLocalHost`
   accepts `localhost`, `127.0.0.1` and `[::1]` with any valid port, and
   docs/security.md lists SSH tunnels to other local ports as accepted
   clients; `cmd/controller/security_test.go` pins this. A different
   listen port therefore needs no allowlist change.
4. **ATLAS_HOME.** The CLI resolves `ATLAS_HOME` (trimmed) or else the
   current directory (`cmd/atlas/paths.go`), and `atlas init` writes and
   bind-mounts `$home/.atlas-local/nginx/default.conf`.
   `validateProxyMount` (`internal/docker/proxy_validate.go`) requires
   the existing `atlas-proxy` bind-mount source to match that path
   exactly, so running `atlas init` from another directory without
   `ATLAS_HOME` fails against an existing proxy. Changing the default
   would break every existing installation without a migration.
5. **The Controller keeps no state on disk**, so it needs no home
   directory.

Constraints: the approved MVP is loopback-only; standard library only; no
REST, CLI argument, NDJSON or exit code changes; with no new variables
set, behaviour must be exactly as before.

## Decision drivers

- Allow a different local port (port conflicts, SSH tunnels) without a
  rebuild.
- Never widen the network exposure of an unauthenticated, plain-HTTP API.
- Never send the API token anywhere but loopback.
- Fail closed: a typo must not silently fall back to a default or bind a
  wider address.
- Keep defaults identical to today's constants.

## Options considered

| Option | Verdict |
|---|---|
| A. Loopback-only environment variables for the listen address and CLI URL | **Chosen.** Solves the port and tunnel cases without new exposure |
| B. Allow a non-loopback bind when a token is set and `ATLAS_ALLOW_REMOTE_MANAGEMENT=1` | Deferred: the token would cross the network in clear text without TLS, the Host allowlist would have to be widened (weakening the DNS-rebinding defence), and it conflicts with the loopback-only MVP |
| C. Do nothing | Rejected: port conflicts need a rebuild, and remote use has no documented safe path |

## Decision

1. **Listen address.** `ATLAS_CONTROLLER_ADDR` sets the Controller's
   listen address as `host:port`. The host must be exactly `127.0.0.1`,
   `::1` (written `[::1]:port`) or `localhost` (ASCII case-insensitive);
   `localhost` is normalized to `127.0.0.1`. The port must be canonical
   decimal `1`-`65535` (no sign, no leading zero; `0` refused). The value
   is not trimmed. Everything else is refused, including `0.0.0.0`, `::`,
   an empty host, other `127/8` addresses, `::ffff:127.0.0.1`, zone IDs
   and `localhost.`. The rules live in the new stdlib-only package
   `internal/controladdr`; the Controller wraps the result in the opaque
   `listenAddr` type, and `newServer` panics on its zero value.
2. **Host allowlist unchanged.** `isLocalHost`, `isValidPort` and
   `requireLocalRequest` are not modified. The allowlist stays
   port-agnostic, so any accepted listen address is reachable with the
   existing Host rules.
3. **CLI URL and token guard.** `ATLAS_CONTROLLER_URL` sets the CLI's
   base URL. It must be `http://host:port` with host `127.0.0.1`,
   `[::1]` or `localhost`, an explicit canonical port, and no
   credentials, path (other than `/`), query or fragment; `https` is
   refused because the Controller serves plain HTTP. It is normalized to
   `http://host:port` with a lowercase host, `localhost` replaced by
   `127.0.0.1` (so the token never depends on name resolution) and no
   trailing slash. As defence in depth, `newControllerRequest` refuses to
   build a request that would carry the token to anything but an `http`
   URL whose host is the literal `127.0.0.1` or `::1` (`refusing to send API token to non-loopback controller
   URL`).
4. **Precedence.** Environment variable, else the default
   (`127.0.0.1:9000`, `http://127.0.0.1:9000`). A set but invalid value,
   including an empty one, is an error and never falls back to the
   default. There are no command-line flags.
5. **ATLAS_HOME unchanged.** The default (current directory) and the
   path layout stay as they are; moving the default to a stable
   per-user directory with migration is deferred to M10. To make the
   current behaviour visible, `atlas init` prints one line to stderr
   when `ATLAS_HOME` is not set: `Note: ATLAS_HOME is not set; using the
   current directory <abs path>. Set ATLAS_HOME to a fixed directory so
   later runs of atlas init use the same proxy configuration.` Standard
   output is unchanged.
6. **Startup configuration log.** The Controller logs once
   `configuration: listen=<addr> (source=default|ATLAS_CONTROLLER_ADDR)
   auth=enabled|disabled`, keeps the existing authentication log lines
   (including the disabled WARNING), and logs `Atlas Controller listening
   on <actual address>`. Configuration is loaded (token first, then
   address) before connecting to Docker. No log or error contains the
   token, its length or a configured URL (which may hold a password).
7. **Remote management.** The only supported remote path is an SSH local
   port forward to the loopback-bound Controller (see
   [security.md](../security.md#remote-management-via-ssh-tunnel)).

### Owner decisions

- (a) A non-loopback bind is refused outright, rather than allowed with a
  token and an explicit opt-in. This is stricter than the roadmap
  wording and matches "loopback-only in the approved MVP".
- (b) The Host allowlist stays port-agnostic.
- (c) The `ATLAS_HOME` default is unchanged; the move and its migration
  are deferred to M10.
- (d) The shared rules live in a new package, `internal/controladdr`,
  modelled on `internal/apiauth`.
- (e) `localhost` is normalized to `127.0.0.1` for listening, so the
  Controller binds one well-defined address instead of whatever the
  resolver returns.

## Consequences

- **Positive:**
  - The Controller can move off port 9000, and the CLI can use a tunnel
    on any local port, without a rebuild.
  - Configuration mistakes fail at startup (Controller) or before any
    request (CLI), with messages that never echo the value.
  - The token can no longer be sent to a non-loopback URL, even through
    the internal `*At` seams.
- **Negative / accepted risks:**
  - Remote management needs SSH access to the host; there is no
    network-facing API.
  - The CLI and Controller settings must be kept consistent by the
    operator; a mismatch shows up as "connection refused".
  - `ATLAS_HOME` still defaults to the current directory; the init notice
    only makes this visible.
  - The startup log lines changed (one new configuration line; the
    listening line now prints the bound address).

## Failure modes

| Failure | Behavior |
|---|---|
| `ATLAS_CONTROLLER_ADDR` invalid or non-loopback | `configuration error: invalid ATLAS_CONTROLLER_ADDR: …`, exit 1 before Docker is contacted |
| Invalid `ATLAS_API_TOKEN` and invalid address | The token error is reported (loaded first) |
| Port in use, or IPv6 loopback unavailable | `listen on <addr>: …`, exit 1; nothing started |
| `ATLAS_CONTROLLER_URL` invalid | CLI prints `Error: invalid ATLAS_CONTROLLER_URL: …`, exit 1; no request sent, token not sent |
| Token set and a non-loopback URL reaches `newControllerRequest` | `refusing to send API token to non-loopback controller URL`; no request sent |
| CLI URL and Controller address do not match | `cannot connect to Atlas Controller: … connection refused` |
| SSH tunnel down | Same as a stopped Controller: connection refused |
| `newServer` given a zero `listenAddr` | Panic at startup (programming error) |

## Verification

- `internal/controladdr/controladdr_test.go`: accept and reject tables
  for both variables, exact error messages, and errors never containing
  the input (including URL passwords and values `url.Parse` rejects).
- `cmd/controller/config_test.go`: `loadControllerConfig` (defaults,
  custom `[::1]:19000`, invalid address, bad token first);
  `newServer` with a custom address sets `server.Addr` while the Host
  allowlist still accepts `127.0.0.1`/`localhost`/`[::1]` on any port and
  rejects `evil.example`; a zero `listenAddr` panics; the configuration
  log line never contains the token.
- `cmd/atlas/config_test.go`: `ATLAS_CONTROLLER_URL` is used by list,
  deploy (stream) and a lifecycle command; an invalid URL sends no
  request; the token guard refuses non-loopback URLs without dialing;
  the `atlas init` notice appears only when `ATLAS_HOME` is not set.
- Existing security, auth and shutdown tests pass unchanged except for
  the mechanical `newServer(defaultListenAddr(), …)` call sites.

Not covered by automated tests: `run` itself (the real listen on a
custom address) and a real SSH tunnel. Manual check: start the Controller
with `ATLAS_CONTROLLER_ADDR=127.0.0.1:19000`, confirm the `configuration:`
and `listening on 127.0.0.1:19000` log lines, and run
`ATLAS_CONTROLLER_URL=http://127.0.0.1:19000 atlas apps list`.

## Rollback plan

Revert the M5b change. The defaults equal the previous constants, so an
installation that never set the new variables behaves exactly as before;
an installation that did set them returns to `127.0.0.1:9000`. No API,
on-disk or state format changes.

## Amendment: fail-closed API authentication

- Status: Proposed
- Date: 2026-11-25
- Related: M12 release hardening; [security.md](../security.md#api-token-authentication)

**Context.** Decision 6 kept the M5a rule that an unset `ATLAS_API_TOKEN`
disables authentication with a startup warning. A Controller started
without the token, for example from a service file that forgot the
`EnvironmentFile=` line, therefore served the full API to every local
process and every container that can reach the host loopback, with only
a log line as evidence.

**Decision.** Authentication fails closed in the Controller:

1. An unset or empty `ATLAS_API_TOKEN` is a startup configuration error,
   reported before Docker is contacted:
   ``ATLAS_API_TOKEN is not set; generate one with `openssl rand -hex 32`, or set ATLAS_API_AUTH=disabled to run without authentication (not recommended)``.
2. The only way to run without authentication is the explicit
   Controller-only opt-out `ATLAS_API_AUTH=disabled` (exact value). It
   keeps the startup log line `configuration: … auth=disabled` and logs
   `WARNING: API authentication disabled by ATLAS_API_AUTH=disabled; any
   local process can use the controller`.
3. Any other non-empty `ATLAS_API_AUTH` value is a configuration error;
   an empty value counts as unset.
4. A non-empty `ATLAS_API_TOKEN` together with `ATLAS_API_AUTH=disabled`
   is a configuration error (ambiguous intent).
5. The token rules, the request check and the CLI are unchanged: the CLI
   does not read `ATLAS_API_AUTH` and sends no `Authorization` header
   when `ATLAS_API_TOKEN` is unset. No error or log contains the token.

**Compatibility consequence.** A Controller started without a token,
which used to run unauthenticated with a warning, now refuses to start
and exits `1`. Operators either set a token (recommended) or add
`ATLAS_API_AUTH=disabled`. No Atlas release has been published, so there
is no installed base to migrate and no migration path is provided. The
"Failure modes" table above gains:

| Failure | Behavior |
|---|---|
| `ATLAS_API_TOKEN` unset or empty, no opt-out | `configuration error: ATLAS_API_TOKEN is not set; …`, exit 1 before Docker is contacted |
| `ATLAS_API_AUTH` set to anything but `disabled` | `configuration error: invalid ATLAS_API_AUTH: …`, exit 1 |
| Token and `ATLAS_API_AUTH=disabled` both set | `configuration error: ATLAS_API_TOKEN is set and ATLAS_API_AUTH=disabled; set only one of them`, exit 1 |

**Verification.** `cmd/controller/auth_test.go` `TestLoadAuthConfig`
(opt-out, missing and empty token, ambiguous, invalid mode, invalid
tokens; no configured value in errors), `cmd/controller/config_test.go`
`TestLoadControllerConfig`, `TestLogControllerConfig` and
`TestRunRefusesMissingTokenBeforeDocker` (`run` exits with the
configuration error before creating a Docker client).

**Rollback.** Revert the amendment's change; an unset token then
disables authentication again. Remove `ATLAS_API_AUTH` from service
files first, because the reverted Controller ignores it.
