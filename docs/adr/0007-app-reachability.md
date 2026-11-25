# ADR-0007: Configure the application base domain and proxy address, loopback-only

- Status: Proposed
- Date: 2026-11-20
- Deciders: repository owner
- Related: MVP milestone M6; [ADR-0003](0003-deployment-identity.md)
  (label schema), [ADR-0004](0004-proxy-reconciliation.md) (route
  selection and reconcile), [ADR-0006](0006-configuration.md)
  (environment configuration, loopback-only); follow-ups M8, M9, M10;
  operator guide [runtime.md](../runtime.md#application-reachability)

## Context

Before M6, where an application could be reached was fixed in code:

1. **Hard-coded hostname label.** `appContainerLabels`
   (`internal/docker/deploy_identity.go`) wrote
   `atlas.route.hostname=<name>.localhost` on every deployed container.
2. **Strict routing check.** `proxyRouteFromLabels`
   (`internal/docker/proxy.go`) only routes a container whose hostname
   label is exactly `<name>.localhost`, otherwise it is skipped with
   `hostname mismatch`; `GenerateNginxAppServers` re-checks the same rule
   before writing `server_name <hostname>;`. Any other Host reaches the
   `default_server` that returns `404`, from the base file written by
   `atlas init` (`cmd/atlas/nginx_config.go`).
3. **Fixed proxy binding.** `defaultProxyOptions`
   (`internal/docker/proxy_options.go`) publishes `80/tcp` on
   `127.0.0.1:8080`. `validateProxyWithOptions`
   (`internal/docker/proxy_validate.go`) refuses an existing proxy with
   any other binding, and `createProxyWithOptions` never replaces an
   existing container. `atlas init` probed readiness on the constant
   `http://127.0.0.1:8080/` (`cmd/atlas/readiness.go`).
4. **Routes live in the proxy's writable layer.** The active
   `/etc/nginx/conf.d/atlas-routes.conf` is lost when the proxy is
   recreated and restored by the controller's reconcile within about 30s
   (ADR-0004).
5. **No URL output.** `atlas apps deploy` printed the name, status and
   container ID, but not where the application is reachable.

Constraints: single host; loopback-only controller and proxy in the
approved MVP; standard library only; Docker labels are persisted state;
no REST, NDJSON or exit-code changes; with no new variables set, labels
and Nginx output must be byte-identical to before.

## Decision drivers

- Make the base domain and the proxy's local address configurable
  without a rebuild.
- A container label must never widen routing: only `<name>.<configured
  base>` can be routed.
- No exposure beyond loopback without an explicit, owner-approved
  opt-in.
- Fail closed: an invalid value is an error, never a fallback.
- Never recreate the proxy or any container automatically.

## Options considered

| Option | Verdict |
|---|---|
| A. Strict configured base: route only labels equal to `<name>.<base>` | **Chosen.** Smallest change to the existing rule; tampered or stale labels stay unrouted |
| B. Route any valid domain found in the hostname label | Rejected: anyone who can create a labeled container chooses its hostname, including another app's |
| C. Derive the hostname from the name and ignore the label | Rejected: routes containers with tampered labels and hides the mismatch |
| D. Loopback-only `ATLAS_PROXY_ADDR` now; non-loopback opt-in later | **Chosen** for the loopback part. The opt-in is pending owner approval and is not implemented |
| E. Accept any proxy address | Rejected: publishes unauthenticated, plain-HTTP apps on the network by a typo |
| F. `atlas init` recreates the proxy when the binding differs | Deferred to M10 (`--recreate-proxy`): destructive, and needs an approved procedure |
| G. Do nothing | Rejected: port 8080 conflicts and custom local domains need a rebuild; users must guess the URL |

## Decision

1. **`ATLAS_BASE_DOMAIN`** (controller and CLI; default `localhost`).
   Lowercase ASCII DNS labels (`a-z`, `0-9`, `-`) separated by single
   dots; no leading, trailing or doubled dot; each label 1-63 characters,
   not starting or ending with a hyphen; at most 212 characters so
   `<app>.<base>` (app names are at most 40) fits in 253; the last label
   must contain a letter and the value must not parse as an IP address;
   the `invalid` top-level domain is reserved. The value is not trimmed,
   and a set but empty or invalid value is an error. Error messages never
   echo the value.
2. **Routing rule.** Deploy writes `atlas.route.hostname=<name>.<base>`.
   Route selection and the Nginx generator accept a route only if its
   hostname is exactly `<name>.<base>` for the controller's configured
   base; everything else is skipped as `hostname mismatch` (reason text
   unchanged).
3. **Changing the base.** Apps deployed under the old base are skipped
   (`404`) until redeployed, because Docker cannot change labels.
   Reverting the variable restores their routes on the next reconcile.
4. **`ATLAS_PROXY_ADDR`** (CLI: `atlas init` and `atlas apps deploy`;
   default `127.0.0.1:8080`). `host:port` with host exactly `127.0.0.1`,
   `::1` (written `[::1]:port`) or `localhost` (ASCII case-insensitive,
   normalized to `127.0.0.1`, never resolved), and a canonical decimal
   port 1-65535. Not trimmed; invalid is an error. Any other host is
   refused with "serving applications on other interfaces is not
   supported in this release". The controller does not read it.
5. **Binding changes are refused.** If an existing `atlas-proxy`
   publishes a different binding, `atlas init` fails with
   `proxy port binding mismatch: expected <want>, got <have>; atlas init
   never recreates an existing proxy (see docs/runtime.md, "Changing the
   proxy address")` and makes only inspect requests. The documented
   manual procedure removes the proxy after verifying its label.
6. **Readiness.** `atlas init` probes `http://<configured addr>/` with
   Host `atlas_readiness_check.invalid`, which no app hostname can equal
   (app names cannot contain `_`, and `.invalid` is a reserved base).
7. **CLI URL line.** After `Container ID:`, a successful deploy prints
   `URL:          http://<name>.<base>[:<port>]` (port omitted for 80),
   from the CLI's own `ATLAS_BASE_DOMAIN` and the port of
   `ATLAS_PROXY_ADDR`. Both are validated before any request.
8. **Code structure.** The rules live in a new stdlib-only package,
   `internal/appaddr`. `internal/docker` gains `Config{BaseDomain,
   ProxyAddr}` and `NewManagerWithConfig`; `NewManager()` equals
   `NewManagerWithConfig(Config{})`, and a zero field means the default.
   The controller logs one new line,
   `configuration: base_domain=<base> (source=default|ATLAS_BASE_DOMAIN)`;
   the existing listen line is unchanged.
9. **Not in M6:** TLS, DNS records, editing hosts files, public-suffix
   checks, automatic proxy recreation, any non-loopback proxy bind. The
   controller stays loopback-only (ADR-0006).

### Owner decisions (pending)

- (a) Non-loopback proxy bind via `ATLAS_PROXY_ALLOW_NON_LOOPBACK=1` with
  a startup warning: **not implemented**; awaiting approval.
- (b) The shared rules live in a new package, `internal/appaddr`.
- (c) Strict transition: no compatibility routing for old-base labels.
- (d) The CLI URL line and the `base_domain` controller log line.
- (e) Binding changes are refused; `--recreate-proxy` is deferred to M10.
- (f) Proxy validation now requires `atlas.proxy=true` before anything
  else, so `atlas init` never starts an unlabeled container named
  `atlas-proxy` (implemented as a safety tightening).

## Consequences

- **Positive:**
  - Custom local domains and another loopback port without a rebuild.
  - Labels still cannot widen routing; a stale or tampered label is
    reported, not routed.
  - Users see the URL of a deployed app.
  - `atlas init` no longer validates or starts an unlabeled `atlas-proxy`.
- **Negative / accepted risks:**
  - The controller's `ATLAS_BASE_DOMAIN` and the CLI's must match, as
    must `ATLAS_PROXY_ADDR` for `atlas init` and `atlas apps deploy`;
    a mismatch prints a wrong URL but routes nothing wrongly.
  - Changing the base makes existing apps `404` until redeployed.
  - Changing the proxy address needs a manual, destructive proxy removal.
  - Name resolution for custom bases (DNS or hosts entries) is the
    operator's job. `*.localhost` resolves to loopback in most browsers
    and resolvers without configuration.
  - `atlas init` now refuses an existing `atlas-proxy` without the
    `atlas.proxy=true` label (Atlas has always set it).
- **Operational impact:** unset variables change nothing. Upgrading needs
  no action.
- **Follow-up debt:** M8/M9 (TLS and exposure beyond loopback, if
  approved), M10 (`--recreate-proxy`, stable `ATLAS_HOME`).

## Failure modes

| Failure | Behavior |
|---|---|
| `ATLAS_BASE_DOMAIN` invalid on the controller | `configuration error: invalid ATLAS_BASE_DOMAIN: …`, exit 1 before Docker is contacted |
| `ATLAS_BASE_DOMAIN` or `ATLAS_PROXY_ADDR` invalid on the CLI | `Error: invalid …`, exit 1; deploy sends no request, init contacts no Docker |
| `ATLAS_PROXY_ADDR` non-loopback | Refused with the "not supported in this release" message |
| Base changed with apps deployed | Old apps skipped as `hostname mismatch` in `GET /proxy/status`, `404`; redeploy or revert |
| CLI base differs from controller base | Wrong URL printed; that URL returns `404` |
| Existing proxy on another binding | `atlas init` fails with expected/got; no start, stop, update, create or delete |
| Existing `atlas-proxy` without `atlas.proxy=true` | `atlas init` fails (`ErrUnmanaged`); the container is never started |
| Configured port already in use on the host | Proxy create/start fails with Docker's bind error; nothing replaced |

## Verification

- `internal/appaddr/appaddr_test.go`: accept/reject tables for both
  variables with exact messages (which also proves no echo).
- `internal/docker/app_reachability_test.go`: label and selection under a
  custom base, generator golden for a custom base, rejection of other
  bases, reconcile with a custom base, proxy create sends the configured
  `PortBinding`, binding mismatch makes only inspect requests and reports
  expected and actual, unlabeled `atlas-proxy` is never started.
- Existing golden tests (`TestGenerateNginxAppServersGolden`,
  `TestDeployCreateBodyHasIdentityLabels`) pass unchanged: default output
  is byte-identical.
- `cmd/controller/config_test.go`, `cmd/atlas/reachability_test.go`,
  `cmd/atlas/stream_test.go`, `cmd/atlas/readiness_unit_test.go`: load
  order, the new log line, zero requests on invalid values, the URL line,
  the readiness URL and Host.
- `internal/docker/proxy_base_domain_integration_test.go`
  (shared tier, CI): a default-base and a custom-base app are each routed
  only by their own manager's reconcile; the other is skipped as
  `hostname mismatch` and returns `404`.

## Rollback plan

Revert the M6 change. With the variables unset nothing changed, so
nothing needs to be done. Apps deployed under a custom base keep their
labels and are skipped after the rollback; redeploy them. A proxy created
on a custom address fails `atlas init` validation after the rollback
until it is recreated on `127.0.0.1:8080` (see
[runtime.md](../runtime.md#changing-the-proxy-address)). No volumes or
containers are touched by the rollback itself.
