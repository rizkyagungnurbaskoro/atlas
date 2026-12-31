# CLI reference

`atlas` (built from `./cmd/atlas`) manages Atlas from the command line.
`atlas init` talks to Docker directly; every `atlas apps` command is a
client of the Controller's [REST API](api.md). `atlas version` contacts
nothing.

Atlas is an unreleased MVP. Commands and output may still change.

## Synopsis

```text
atlas init                          Initialize Atlas infrastructure
atlas apps list                     List applications
atlas apps inspect <name>           Inspect an application
atlas apps logs <name>              View application logs
atlas apps deploy --file <path>     Deploy an application
atlas apps redeploy --file <path>   Replace an application, rolling back unless it becomes ready
atlas apps rollback <name> --yes    Restore the previous version after an incomplete redeploy
atlas apps stop <name>              Stop an application
atlas apps start <name>             Start an application
atlas apps restart <name>           Restart an application
atlas apps delete <name> --yes      Delete a stopped application
atlas version                       Print the Atlas version (also: atlas --version)
```

Arguments are positional and must appear exactly as shown: `--file` is
the third argument, `--yes` the last, and nothing else may follow. There
are no other flags and no `help` command. Anything else prints the usage
to stdout and exits with `1`.

`<name>` is normally the app name. The `apps` commands also accept
`<name>_previous` (during an incomplete redeploy) and a container ID or
ID prefix. `rollback` accepts only the app name. An app name made only
of the hex digits `0-9a-f` and shorter than 12 characters (for example
`cafe`) is only ever that app: if no container has that name, the
command fails with `404` (`Not Found`) instead of matching another
container's ID prefix. Use at least 12 characters for an ID prefix.

## Environment

| Variable | Commands | Default | Notes |
|---|---|---|---|
| `ATLAS_CONTROLLER_URL` | all `apps` commands | `http://127.0.0.1:9000` | `http://host:port` with host `127.0.0.1`, `[::1]` or `localhost` and an explicit port; no credentials, path, query or fragment; `https` is refused |
| `ATLAS_API_TOKEN` | all `apps` commands | unset (no `Authorization` header) | 32-512 characters from `A-Z a-z 0-9 - . _ ~ + /`, optionally ending in `=`; must match the Controller's. Sent only as `Authorization: Bearer <token>` to a loopback `http` URL |
| `ATLAS_BASE_DOMAIN` | `apps deploy`, `apps redeploy` | `localhost` | Only used to print the `URL:` line; must equal the Controller's value |
| `ATLAS_PROXY_ADDR` | `init`, `apps deploy`, `apps redeploy` | `127.0.0.1:8080` | `init` publishes the proxy there; deploy and redeploy use its port in the `URL:` line. Host `127.0.0.1`, `[::1]` or `localhost` |
| `ATLAS_HOME` | `init` | current directory | Directory for `.atlas-local/nginx/default.conf`, which `atlas-proxy` bind-mounts. Surrounding whitespace is trimmed; empty means the current directory |
| `DOCKER_HOST`, `DOCKER_CONTEXT` | `init` | the active Docker CLI context | A non-empty `DOCKER_CONTEXT` wins over `DOCKER_HOST`. Otherwise a non-empty `DOCKER_HOST` is used as is. In every other case the endpoint is read with the `docker` CLI (`docker context show`, `docker context inspect`), so `docker` must be on `PATH`, and it must be a `unix://` socket |

A set but invalid `ATLAS_*` value is an error, never a fallback to the
default, and nothing is sent. Except for `ATLAS_HOME`, `ATLAS_*` values
are not trimmed.
Errors never contain the configured value. The rules are shared with
the Controller ([ADR-0006](adr/0006-configuration.md),
[ADR-0007](adr/0007-app-reachability.md)).

## Exit codes and errors

| Code | Meaning |
|---|---|
| `0` | Success. A deploy whose readiness is `not_ready` or `unknown` is still a success, with a warning |
| `1` | Any failure, and usage errors |
| `2` | `apps redeploy` only: the previous version was not restored, or the outcome is unknown (the stream ended or broke without a result, an unknown event type, or a success without a valid container ID). Check `atlas apps list` and follow [incomplete redeploys](runtime.md#redeploying-and-rolling-back) |

Errors go to stderr as `Error: <message>`. For HTTP errors the CLI
prints the status and, for commands that change something, the
Controller's JSON body, for example
`Error: operation failed (HTTP 409): {"error":"Conflict"}`. Control
characters in text from the Controller (messages, errors, container
IDs, and the fields of `apps list`, `apps inspect` and the `Logs for`
header of `apps logs`) are printed escaped (`\x1b`, `\x0a`), never raw.
The log content of `apps logs` is the application's own output and is
printed unchanged, including any control characters it contains. The CLI never
follows an HTTP redirect; a `3xx` answer is reported as an error. On `401` it
prints `controller requires a valid API token; set ATLAS_API_TOKEN to
the controller's token`. The token is never printed.

## Timeouts

| Command | Client timeout |
|---|---|
| `apps list`, `apps inspect`, `apps logs` | 15 seconds |
| `apps deploy` | 8 minutes |
| `apps redeploy` | 10 minutes |
| `apps stop`, `start`, `restart`, `delete`, `rollback` | 4 minutes |
| `init` | 120 seconds in total |

Each client timeout is longer than the Controller's worst case for that
call (operation, readiness check, proxy-sync lock wait and sync
attempts), so a slow but successful change is not reported as a
failure.

## Commands

### atlas init

Prepares the Docker resources Atlas needs. Run it once per host, and
again after an upgrade. It is idempotent.

1. Validates `ATLAS_PROXY_ADDR` before contacting Docker.
2. Creates `$ATLAS_HOME/.atlas-local/nginx/default.conf` (a default
   server answering `404`) if it does not exist; an existing regular
   file is kept as is.
3. Ensures the bridge network `atlas-network` exists (created with
   `atlas.managed=true`; an existing one must use the `bridge` driver).
4. Creates `atlas-proxy` (the pinned image
   `nginx:1.30-alpine@sha256:8eb2b554…`, label `atlas.proxy=true`,
   `80/tcp` published on `ATLAS_PROXY_ADDR`, runtime hardening as in
   [runtime.md](runtime.md#container-runtime-hardening)) if it does not
   exist, and starts it. An existing proxy created from the legacy
   `nginx:stable-alpine` image or without hardening is still accepted;
   init prints a `Warning:` line for each. An existing proxy is never recreated:
   it must carry `atlas.proxy=true` and publish exactly
   `ATLAS_PROXY_ADDR`, otherwise init stops and changes nothing
   ([Changing the proxy address](runtime.md#changing-the-proxy-address)).
5. Sets the proxy's restart policy to `unless-stopped`, runs `nginx -t`
   in it, and checks that the proxy answers `404` for an unknown host
   (up to 20 attempts).

It prints one `✓` line per step and ends with
`Atlas initialization completed successfully.` When `ATLAS_HOME` is
unset or empty it also prints a note on stderr naming the current
directory. Run init as the user that owns `ATLAS_HOME`, on the Docker
host itself ([install.md](install.md#first-run)). Init does not contact
the Controller and does not use `ATLAS_API_TOKEN`.

### atlas apps list

`GET /apps`. Prints every Atlas-managed container, including stopped
ones and any `<name>_previous`:

```text
NAME    IMAGE                 STATE     STATUS
hello   nginx:stable-alpine   running   Up 2 minutes
```

With no apps: `No Atlas-managed applications found.`

### atlas apps inspect &lt;name&gt;

`GET /apps/{name}`.

```text
Application Details
-------------------
ID:      3f2a9c…
Name:    hello
Image:   nginx:stable-alpine
State:   running
Running: true
Restarts: 0
```

`Health:` is added when the image defines a Docker health check.
`Hardening gaps: … (redeploy to apply)` is added only when the container
lacks some of the
[runtime hardening](runtime.md#container-runtime-hardening), typically
because it was not redeployed since hardening was introduced.

### atlas apps logs &lt;name&gt;

`GET /apps/{name}/logs`. Prints `Logs for <name>`, a separator line, and
the last 100 lines (stdout and stderr, with timestamps), or
`No logs available.` It does not follow the log.

### atlas apps deploy --file &lt;path&gt;

Reads a [deploy spec](spec.md) (at most 1 MiB, valid JSON; checked before
anything is sent) and streams `POST /deploy/stream`. The name must not
exist yet; to replace an app use `redeploy`.

```text
Sending deployment request to Atlas Controller...
Waiting for deployment to complete...
[DEPLOYMENT] Deployment accepted
[IMAGE] Checking image: nginx:stable-alpine
…
[READINESS] Application is ready
[PROXY] Proxy routes synchronized

Application deployed successfully!
Name:         hello
Status:       deployed
Readiness:    ready
Container ID: 3f2a9c…
URL:          http://hello.localhost:8080
```

Each progress event prints as `[<STAGE>] <message>`
([stages](api.md#deploy-stream)). The `URL:` line is built from
`ATLAS_BASE_DOMAIN` and the port of `ATLAS_PROXY_ADDR` in the CLI's
environment; the port is omitted when it is `80`. For `not_ready` or
`unknown` readiness the CLI adds, for example,
`Warning: application is not ready (http_status); check: atlas apps logs hello`
and still exits `0`. A failure event prints
`Error: deployment failed: <message>` and exits `1`.

### atlas apps redeploy --file &lt;path&gt;

Same input as `deploy`, for an app that exists. Streams
`POST /redeploy/stream`: the old version is kept as `<name>_previous`
until the new one is `ready`, then removed; otherwise it is restored
([Redeploying and rolling back](runtime.md#redeploying-and-rolling-back)).

On success:

```text
Application redeployed successfully!
Name:         hello
Status:       redeployed
Readiness:    ready
Container ID: 7b1e04…
Previous:     3f2a9c…
URL:          http://hello.localhost:8080
```

| Outcome | Output | Exit |
|---|---|---|
| Success | As above | `0` |
| Failed, nothing changed | `Error: redeploy failed: <message>` | `1` |
| Failed, previous version restored | `Previous version restored.`, its `Readiness:` and `Container ID:`, then `Error: redeploy failed: Redeploy failed; the previous version was restored` | `1` |
| Failed, previous version not restored | `Error: redeploy failed and the previous version was not restored: …` | `2` |
| Stream ended without a result | `Error: redeploy stream ended without a final result; check: atlas apps list; if <name>_previous exists, run: atlas apps rollback <name> --yes` | `2` |

A proxy sync that fails after the commit or the rollback is printed as
`[PROXY] Proxy sync failed; it will be retried automatically` before the
result; it does not change the outcome or the exit code. If the old
version kept after the commit could not be removed, the stream prints
`[REDEPLOY] Warning: previous version kept; remove it with: atlas apps delete <name>_previous --yes`
and the redeploy still succeeds.

Against a Controller without redeploy support it prints
`controller does not support redeploy; upgrade it`.

### atlas apps rollback &lt;name&gt; --yes

`POST /apps/{name}/rollback`. Only for an incomplete redeploy, when
`<name>_previous` exists (see
[incomplete redeploys](runtime.md#redeploying-and-rolling-back)). It
removes the newer container named `<name>` (only if Atlas made it for
this app) and brings `<name>_previous` back as `<name>`. `--yes` is
required.

```text
Application:  hello
Status:       rolled_back
Container ID: 3f2a9c…
Removed:      7b1e04…
Readiness:    ready
Proxy sync:   synced
```

`Removed:` is printed only when a container was removed. `Proxy sync:`
is the Controller's `proxy_sync` result, printed by `rollback`, `stop`,
`start`, `restart` and `delete`. `failed` means the proxy routes were not
updated: the Controller retries, and `GET /proxy/status`
([api.md](api.md#get-proxystatus)) shows the state. It does not change
the exit code. Without a previous version `rollback` fails with
`Error: rollback failed (HTTP 404): {"error":"No previous version to roll back to"}`.
To return to an older release after a successful redeploy, redeploy the
older spec instead.

### atlas apps stop | start | restart &lt;name&gt;

`POST /apps/{name}/stop|start|restart`.

```text
Application: hello
Status:      running
Readiness:   ready
Proxy sync:  synced
```

`Status:` is `stopped`, `running` or `restarted`. `start` and `restart`
also print `Readiness:` (a check of up to 10 seconds) and a warning when
the app is not ready. A stopped app stays stopped across Docker and host
restarts until started again.

### atlas apps delete &lt;name&gt; --yes

`DELETE /apps/{name}`. Removes the container of a **stopped** app; a
running app is refused with `Error: operation failed (HTTP 409): {"error":"Conflict"}`.
Stop it first. Named volumes are kept ([volumes.md](volumes.md)).
`--yes` is required.

```text
Application: hello
Status:      deleted
```

### atlas version

`atlas version` or `atlas --version` prints one line, for example
`atlas 2ca9af6 (commit 2ca9af6…, built 2026-11-21T04:57:48Z, go1.27.4 linux/amd64)`,
and exits `0`. It reads no configuration. A plain `go build` reports
version `dev` ([install.md](install.md#build-from-source)).

## The Controller binary

`atlas-controller` (built from `./cmd/controller`) is configured only
through its environment and ignores its arguments, except `--version` or
`-version` as the first argument, which prints the same line as
`atlas version` and exits. It reads:

| Variable | Default | Notes |
|---|---|---|
| `ATLAS_API_TOKEN` | required | Same rules as for the CLI. Unset or empty is a configuration error unless `ATLAS_API_AUTH=disabled` |
| `ATLAS_API_AUTH` | unset | Only `disabled` is accepted: runs without authentication and logs a warning (not recommended). Setting it together with a non-empty `ATLAS_API_TOKEN` is a configuration error. The CLI does not read it |
| `ATLAS_CONTROLLER_ADDR` | `127.0.0.1:9000` | Listen address; host `127.0.0.1`, `[::1]` or `localhost` (normalized to `127.0.0.1`) |
| `ATLAS_BASE_DOMAIN` | `localhost` | Apps are routed at `<name>.<base>` |
| `DOCKER_HOST`, `DOCKER_CONTEXT` | the active Docker CLI context | As for `atlas init` |

It exits `1` on a missing token or an invalid value
(`configuration error: …`, before Docker is contacted), when it cannot create its Docker client, or when it
cannot listen, and `0` after a graceful
shutdown on `SIGINT` or `SIGTERM`
([Stopping the controller](runtime.md#stopping-the-controller)).
