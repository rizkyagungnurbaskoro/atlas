# REST API reference

The Atlas Controller (`cmd/controller`, binary `atlas-controller`) serves
a small JSON API on loopback. The `atlas` CLI is a client of this API
([cli.md](cli.md)).

> **Stability: MVP, unreleased.** The API is not versioned and may
> change. Changes so far have been additive: new fields and routes were
> added, and existing fields, status codes and messages were kept.
> Clients should ignore fields they do not know.

A machine-readable OpenAPI 3.1 contract for every route below is in
[`api/openapi.json`](../api/openapi.json). It describes the same routes,
schemas and errors as this page. `cmd/controller/openapi_test.go` fails
when the registered routes, response fields or enum values drift from it.

## Base URL

`http://127.0.0.1:9000` by default. The listen address comes from
`ATLAS_CONTROLLER_ADDR` and must be loopback (`127.0.0.1`, `[::1]` or
`localhost`). The Controller serves plain HTTP only; there is no TLS and
no non-loopback bind. For remote use, see
[Remote management via SSH tunnel](security.md#remote-management-via-ssh-tunnel).

## Request checks

Every request, including unknown paths, `/health` and `OPTIONS`, passes
these checks in order before routing and before the body is read
([security.md](security.md#controls)). The responses are fixed and
never echo request values.

| Order | Check | Rejected when | Response |
|---|---|---|---|
| 1 | `Host` | `Host` is not exactly `localhost`, `127.0.0.1` or `[::1]` (any case), optionally with a port 1-65535 | `403 {"error":"forbidden"}` |
| 2 | Browser | An `Origin` header is present (any value), or `Sec-Fetch-Site` is present and is not a single `none` | `403 {"error":"forbidden"}` |
| 3 | `Content-Type` | The method is not `GET` or `HEAD`, a `Content-Type` is sent or a body may be present, and the media type is not `application/json`. `POST /deploy`, `POST /deploy/stream` and `POST /redeploy/stream` always require exactly one `Content-Type: application/json` (parameters such as `charset` are allowed) | `415 {"error":"content type must be application/json"}` |
| 4 | Token (always, unless the Controller was started with `ATLAS_API_AUTH=disabled`) | Not exactly one `Authorization: Bearer <token>` header with the configured token | `401 {"error":"unauthorized"}` with `WWW-Authenticate: Bearer realm="atlas"` and `Cache-Control: no-store` |

Body-less `POST` and `DELETE` calls (stop, start, restart, delete,
rollback) need no `Content-Type`. The Controller refuses to start
without `ATLAS_API_TOKEN` unless `ATLAS_API_AUTH=disabled` is set
explicitly ([security.md](security.md#api-token-authentication)), so
write the header to a 0600 file once and add `-H @"$HOME/.config/atlas/auth.header"`
to every `curl` call below, so the token stays off the command line:

```bash
(umask 077 && printf 'Authorization: Bearer %s\n' "$ATLAS_API_TOKEN" > ~/.config/atlas/auth.header)
```

## Conventions

- Responses are JSON (`Content-Type: application/json`), except the
  NDJSON streams. Errors are `{"error":"<message>"}` with the fixed
  messages listed below. Raw Docker errors are only logged by the
  Controller.
- A request that matches no route gets Go's plain-text
  `404 page not found`. A known path with the wrong method gets
  `405 Method Not Allowed` with an `Allow` header. Neither is JSON.
- `{id}` is an application reference: the app name, `<name>_previous`
  (the version kept during a redeploy), or a Docker container ID or ID
  prefix. Only Atlas-managed containers (label `atlas.managed=true`) are
  accepted. A hex-only app name shorter than 12 characters (for example
  `cafe`) refers only to the container named `<name>` or
  `<name>_previous`; if neither exists the answer is `404`, never
  another container whose ID starts with those characters. Hex strings
  of 12 or more characters are treated as container ID prefixes.
- **One operation per app.** Deploy, redeploy, rollback, and
  stop/start/restart/delete take a per-app lock in the Controller. A
  second one for the same app gets
  `409 {"error":"Application operation in progress"}` at once. A
  lifecycle reference by container ID or ID prefix (or a name made only
  of the hex digits `0-9a-f`, which Docker also accepts as an ID prefix)
  is first resolved to its container; the container's name selects the
  app to lock (`<name>` or `<name>_previous` lock `<name>`), and the
  operation then addresses the full container ID. A reference that
  cannot be resolved answers as in the [error mapping](#error-mapping)
  (`403`, `404`, `500`).
- A `<name>_previous` container can only be managed by that exact name.
  Addressing it by container ID or prefix answers
  `409 {"error":"A previous version can only be managed by its <name>_previous name"}`.
- `proxy_sync` reports the proxy route sync that ran after a change:
  `synced`, `unchanged`, `failed`, `deferred` or `unavailable`. The
  operation succeeded whatever this value is; `failed` and `deferred`
  are retried by the periodic sync ([reconciliation.md](reconciliation.md)).
- `readiness` is `ready`, `not_ready` or `unknown`; `readiness_reason`
  is empty when ready, otherwise one of the reasons in
  [Application readiness](runtime.md#application-readiness). In the
  JSON responses below both fields are always present (the reason may be
  `""`); in NDJSON events empty fields are omitted.

### Error mapping

Operations that reach Docker map errors to these responses:

| Status | `error` | Cause |
|---|---|---|
| `403` | `Forbidden` | The container exists but is not Atlas-managed |
| `404` | `Not Found` | No such container |
| `409` | `Conflict` | Invalid state, for example deploying an existing name or deleting a running app |
| `409` | `Application operation in progress` | Another operation holds the app's lock |
| `409` | `Application has a previous version from an incomplete redeploy; roll it back or delete it first` | A managed `<name>_previous` exists |
| `409` | `Volume is not owned by this application` | A listed volume belongs to someone else ([volumes.md](volumes.md)) |
| `409` | `Previous version stores data in an anonymous volume; add a named volume for that path before redeploying` | Redeploy only |
| `409` | `A previous version can only be managed by its <name>_previous name` | `<name>_previous` addressed by ID |
| `409` | `Starting this container would run two versions of <name>; nothing changed; restore the previous version with: atlas apps rollback <name> --yes` (with the real app name; `the application` and `<name>` when it is unknown) | Start or restart only: `<name>_previous` while a container named `<name>` exists, or `<name>` while a managed `<name>_previous` is running ([ADR-0009](adr/0009-redeploy-rollback.md), I1) |
| `422` | `Docker image not found in registry` | The image does not exist |
| `502` | `Failed to pull Docker image` | Any other pull failure |
| `500` | `Internal Server Error` | Anything else, including timeouts (except `POST /deploy`, which returns `504` on timeout) |
| `503` | `Docker manager unavailable` | Not expected with the real Controller |

## Routes

| Method | Path | Purpose | Success |
|---|---|---|---|
| `GET` | `/health` | Liveness | `200` |
| `GET` | `/proxy/status` | Proxy sync status | `200` |
| `GET` | `/apps` | List apps | `200` |
| `GET` | `/apps/{id}` | Inspect an app | `200` |
| `GET` | `/apps/{id}/logs` | Recent logs | `200` |
| `POST` | `/deploy` | Deploy, single response | `201` |
| `POST` | `/deploy/stream` | Deploy with NDJSON progress | `200` stream |
| `POST` | `/redeploy/stream` | Replace an app with NDJSON progress | `200` stream |
| `POST` | `/apps/{id}/rollback` | Restore the previous version after an incomplete redeploy | `200` |
| `POST` | `/apps/{id}/stop` | Stop | `200` |
| `POST` | `/apps/{id}/start` | Start | `200` |
| `POST` | `/apps/{id}/restart` | Restart | `200` |
| `DELETE` | `/apps/{id}` | Delete a stopped app (volumes are kept) | `200` |

The timeouts below are the Controller's own limits for each request.

### GET /health

Answers without contacting Docker.

```json
{"service":"atlas-controller","status":"ok"}
```

### GET /proxy/status

The in-memory state of proxy route reconciliation. It never contacts
Docker and resets when the Controller restarts. Details are in
[reconciliation.md](reconciliation.md#where-you-see-the-result).

```json
{
  "syncing": false,
  "last_trigger": "deploy",
  "last_attempt": "2026-11-21T10:00:05Z",
  "last_success": "2026-11-21T10:00:05Z",
  "consecutive_failures": 0,
  "last_error_class": "",
  "routes": 1,
  "skipped": 0,
  "skipped_routes": []
}
```

| Field | Type | Meaning |
|---|---|---|
| `syncing` | bool | A sync is running now |
| `last_trigger` | string | What started the last attempt: `startup`, `periodic`, `deploy`, `redeploy`, `rollback`, `stop`, `start`, `restart` or `delete`; `""` before the first attempt |
| `last_attempt`, `last_success` | string or `null` | RFC 3339 UTC time, `null` if it never happened |
| `consecutive_failures` | int | `0` when healthy |
| `last_error_class` | string | `""`, `docker_unavailable`, `proxy_missing`, `proxy_unmanaged`, `proxy_unavailable`, `timeout` or `sync_failed` |
| `routes` | int | Routes in the last successful sync |
| `skipped` | int | Number of entries in `skipped_routes` |
| `skipped_routes` | array | `{"container":"<12-character ID>","reason":"<reason>"}` for managed containers that got no route; always an array |

### GET /apps

All Atlas-managed containers, running or not, including any
`<name>_previous`. Timeout 5 minutes.

```json
[
  {
    "id": "3f2a9c…",
    "name": "/hello",
    "image": "nginx:stable-alpine",
    "state": "running",
    "status": "Up 2 minutes"
  }
]
```

`name` is the Docker name with its leading `/`; `state` and `status` are
Docker's. An empty list is `[]`. Errors: `500 {"error":"failed to list applications"}`.

### GET /apps/{id}

Timeout 10 seconds.

```json
{
  "id": "3f2a9c…",
  "name": "/hello",
  "image": "nginx:stable-alpine",
  "state": "running",
  "running": true,
  "restart_count": 0,
  "exit_code": 0
}
```

`health` (`starting`, `healthy` or `unhealthy`) is added only when the
image defines a Docker health check. `exit_code` is the last exit code.
Errors: `400 {"error":"invalid container reference"}` for a reference
containing `/`, and the [error mapping](#error-mapping) (`403`, `404`,
`500`).

### GET /apps/{id}/logs

The last 100 log lines, stdout and stderr merged, each prefixed with
Docker's timestamp. At most 1 MiB of raw log data is read. Timeout
15 seconds.

```json
{"app":"hello","logs":"2026-11-21T10:00:01.000000000Z …\n"}
```

`app` is the reference from the path, as given. Errors: `400 {"error":"invalid container reference"}`
for a reference containing `/` (for example an escaped `%2F`), and the
[error mapping](#error-mapping).

### POST /deploy

Body: a [deploy spec](spec.md). Creates and starts a new app; the name
must not exist. Runs the readiness check, then a proxy sync. A not-ready
app is still deployed. Timeout 5 minutes.

```bash
curl -sS -X POST http://127.0.0.1:9000/deploy \
  -H "Content-Type: application/json" \
  --data-binary @hello.json
```

`201`:

```json
{
  "status": "deployed",
  "app": "hello",
  "container_id": "3f2a9c…",
  "proxy_sync": "synced",
  "readiness": "ready",
  "readiness_reason": ""
}
```

Errors:

- `400`: `invalid JSON request`, `request must contain one JSON object`,
  a validation message ([spec.md](spec.md#fields)), or
  `host_port is reserved by Atlas: it is the controller's or the proxy's port; choose another host port`
  when `host_port` is the Controller's listen port (`9000` by default,
  or the port of `ATLAS_CONTROLLER_ADDR`) or the proxy port (`8080` by
  default, or the port of `ATLAS_PROXY_ADDR`). The Controller reads and
  validates `ATLAS_PROXY_ADDR` at startup (refusing an invalid value)
  and reserves its port; when the proxy moves off `8080`, `8080` is no
  longer reserved by this check.
- `504 Gateway Timeout` when deployment times out (the 5-minute limit,
  or any `context.DeadlineExceeded`, including one wrapped in
  `ErrImagePullFailed`). Only `POST /deploy` maps deadlines to `504`;
  other endpoints keep the shared [error mapping](#error-mapping).
- `409 Application operation in progress`, `409 Conflict` (the name
  exists), and the other [mapped errors](#error-mapping): `409` previous
  version or volume, `422`, `502` (an `ErrImagePullFailed` that does not
  wrap `context.DeadlineExceeded`), `500`.

### POST /deploy/stream

Same body, validation and behavior as `POST /deploy`, but progress is
streamed. Send `Accept: application/x-ndjson` (the CLI does; the
Controller does not require it). Timeout 5 minutes for the deploy and
readiness check; the proxy sync runs after it.

Errors before the stream starts are plain JSON responses: `400` (as for
`POST /deploy`), `409 Application operation in progress`, and the
[request checks](#request-checks) (`401`, `403`, `415`). From then on the status is `200` and every result, including a
failure, is an event in the stream. See [NDJSON streams](#ndjson-streams).

### POST /redeploy/stream

Body: a [deploy spec](spec.md) for an app that already exists. Replaces
it with recreate-with-rollback: the current container is renamed to
`<name>_previous` and stopped, the new one is created and started, and
it must pass the readiness check (`ready`) or the previous version is
restored ([runtime.md](runtime.md#redeploying-and-rolling-back),
[ADR-0009](adr/0009-redeploy-rollback.md)). Timeout 5 minutes for the
forward path and readiness gate; commit and rollback run on separate
60 second budgets that do not depend on the client connection.

Errors before the stream starts change nothing and are plain JSON:

| Status | `error` |
|---|---|
| `400` | As for `POST /deploy` |
| `403` | `Forbidden` (the container named `<name>` is not Atlas-managed) |
| `404` | `Not Found` (no container named exactly `<name>`) |
| `409` | `Application operation in progress` |
| `409` | `Application has a previous version from an incomplete redeploy; roll it back or delete it first` |
| `409` | `A container named <name>_previous exists that Atlas does not manage; resolve it manually` (with the real app name) |
| `409` | `Previous version stores data in an anonymous volume; add a named volume for that path before redeploying` |
| `500` | `Internal Server Error` |
| `503` | `Controller is shutting down; retry after it restarts` (the Controller has started a graceful shutdown; nothing was attempted) |

Then the status is `200` and the outcome is in the stream. A Controller
shutdown cancels a redeploy that has not committed as soon as the
shutdown starts: before the current version was touched it ends with
`Redeploy canceled: the controller is shutting down; nothing changed`;
later it rolls back (`Controller is shutting down; rolling back`) and
ends with `rollback: restored` or `failed`
([ADR-0005](adr/0005-graceful-shutdown.md)). A commit already under way
completes. A controller
that predates redeploy answers this path with the plain-text `404`.

### POST /apps/{id}/rollback

Restores `<name>_previous` after an incomplete redeploy (for example a
Controller crash during a redeploy, or a failed automatic rollback).
`{id}` must be the app name itself. No body. Timeout 90 seconds.

It removes the container named `<name>` only if it is Atlas-managed,
belongs to the app and has a different deploy ID than
`<name>_previous`; then it starts `<name>_previous` if it is stopped and
renames it to `<name>`. Volumes are never removed. A successful
redeploy, or an automatic rollback that already restored the previous
version, leaves no `<name>_previous`, so there is nothing to roll back.

`200`:

```json
{
  "status": "rolled_back",
  "container_id": "<restored container ID>",
  "removed_container_id": "<removed container ID, or empty>",
  "proxy_sync": "synced",
  "readiness": "ready",
  "readiness_reason": ""
}
```

Errors:

| Status | `error` |
|---|---|
| `404` | `No previous version to roll back to` (also for any `{id}` that is not a plain app name) |
| `409` | `Application operation in progress` |
| `409` | `A container named <name>_previous exists that Atlas does not manage; resolve it manually` |
| `409` | `The container named <name> is not an Atlas-managed version of this application; nothing changed; resolve it manually` |
| `409` | `The container named <name> has no deploy ID distinct from the previous version; nothing changed; resolve it manually` |
| `409` | `Both versions exist and the previous one is running; nothing changed; resolve it manually` |
| `500` | `Internal Server Error` (containers may have changed; if they did, the proxy is synced anyway) |

### POST /apps/{id}/stop, /start, /restart and DELETE /apps/{id}

No body. Timeouts: stop 15 seconds, start 15 seconds, restart 30
seconds, delete 15 seconds. Start and restart then wait up to 10 seconds
for readiness. Every successful call then runs a proxy sync.

| Call | `200` body |
|---|---|
| `POST /apps/{id}/stop` | `{"status":"stopped","container_id":"<id>","proxy_sync":"…"}` |
| `POST /apps/{id}/start` | `{"status":"running","container_id":"<id>","proxy_sync":"…","readiness":"…","readiness_reason":"…"}` |
| `POST /apps/{id}/restart` | `{"status":"restarted","container_id":"<id>","proxy_sync":"…","readiness":"…","readiness_reason":"…"}` |
| `DELETE /apps/{id}` | `{"status":"deleted","container_id":"<id>","proxy_sync":"…"}` |

`container_id` is the reference from the path, as given (for example
`hello`), not necessarily a container ID.

Delete removes only a stopped container; a running one answers
`409 {"error":"Conflict"}`. Volumes are always kept.

Errors: `400 {"error":"invalid container reference"}` for a reference
containing `/`, and the [error mapping](#error-mapping).

```bash
curl -sS -X POST http://127.0.0.1:9000/apps/hello/stop
curl -sS -X DELETE http://127.0.0.1:9000/apps/hello
```

## NDJSON streams

`POST /deploy/stream` and `POST /redeploy/stream` answer `200` with
`Content-Type: application/x-ndjson` and `Cache-Control: no-cache`. Each
event is one JSON object on its own line, flushed as it happens.

| Field | Present | Meaning |
|---|---|---|
| `type` | always | `progress`, `error` or `success` |
| `stage` | always for events from these endpoints | See the tables below |
| `message` | always | Human-readable text. Final events use fixed messages (some include the app name); progress messages may contain the app, image or volume name or Docker pull status |
| `container_id` | `success`; redeploy `error` with `rollback: restored` | Full container ID of the app now running under `<name>` |
| `previous_container_id` | redeploy `success` | The replaced container; removed unless the stream reported `Warning: previous version kept; …` |
| `readiness`, `readiness_reason` | `success`; redeploy `error` with `rollback: restored` | Readiness of that container; the reason is omitted when ready |
| `rollback` | redeploy `error` after the previous version was taken out of service | `restored` or `failed` |

A stream ends with exactly one `error` or `success` event. If it ends
without one (connection lost, Controller forced to close during
shutdown), the outcome is unknown: check `GET /apps`. Closing the
connection cancels the operation; a canceled redeploy rolls back. A
Controller shutdown cancels a redeploy that has not committed in the
same way, at the start of the shutdown.

### Deploy stream

| Stage | Events |
|---|---|
| `deployment` | `Deployment accepted` (first event); the final `success` or `error` |
| `image` | `Checking image: <image>`, `Using cached image: <image>`, pull progress, `Image ready: <image>` |
| `volume` | `Preparing volume: <volume>` |
| `container` | `Creating container: <name>`, `Container created: <name>`, `Starting container: <name>`, `Container started: <name>` |
| `readiness` | `Waiting for application readiness (timeout <n>s)`, `Still waiting for application readiness (<n>s elapsed)` at most every 10s, then the result, for example `Application is ready` |
| `proxy` | `Proxy routes synchronized`, `Proxy routes already up to date`, `Proxy sync deferred; it will be retried automatically`, `Proxy sync failed; it will be retried automatically` or `Proxy sync unavailable` |

Final events:

- `success`: `Application deployed successfully`, with `container_id`
  and `readiness`. A `not_ready` or `unknown` readiness is still a
  success. A proxy sync failure is a `progress` event, never an `error`.
- `error` (stage `deployment`), one of: `Docker image not found in registry`,
  `Failed to pull Docker image`,
  `Application has a previous version from an incomplete redeploy; roll it back or delete it first`,
  `Application state conflict` (for example the name exists),
  `Volume is not owned by this application`, `Deployment timed out`,
  `Deployment canceled`, `Deployment failed`.

Example:

```text
{"type":"progress","stage":"deployment","message":"Deployment accepted"}
{"type":"progress","stage":"image","message":"Checking image: nginx:stable-alpine"}
{"type":"progress","stage":"image","message":"Using cached image: nginx:stable-alpine"}
{"type":"progress","stage":"volume","message":"Preparing volume: hello-data"}
{"type":"progress","stage":"container","message":"Creating container: hello"}
{"type":"progress","stage":"container","message":"Container created: hello"}
{"type":"progress","stage":"container","message":"Starting container: hello"}
{"type":"progress","stage":"container","message":"Container started: hello"}
{"type":"progress","stage":"readiness","message":"Waiting for application readiness (timeout 30s)"}
{"type":"progress","stage":"readiness","message":"Application is ready"}
{"type":"progress","stage":"proxy","message":"Proxy routes synchronized"}
{"type":"success","stage":"deployment","message":"Application deployed successfully","container_id":"3f2a9c…","readiness":"ready"}
```

### Redeploy stream

Stages `image`, `volume`, `container`, `readiness` and `proxy` are as
above. In addition:

| Stage | Events |
|---|---|
| `redeploy` | `Redeploying application: <name>` (first event), `Keeping current version as <name>_previous`, `Stopping current version: <name>` (only if it was running), then after success `Previous version removed` or `Warning: previous version kept; remove it with: atlas apps delete <name>_previous --yes` |
| `rollback` | `New version did not pass the readiness check; rolling back` (or `Controller is shutting down; rolling back` when a shutdown canceled the readiness gate), `Removing new version: <name>`, `Starting previous version: <name>`, `Restoring container name: <name>`, `Previous version restored: <name>` |
| `readiness` | After a rollback, `Previous version: <readiness message>` |

Final events:

| Event | `rollback` | Meaning | CLI exit code |
|---|---|---|---|
| `success`, stage `redeploy`, `Application redeployed successfully` | (absent) | The new version is ready and running; includes `container_id`, `previous_container_id`, `readiness` | `0` |
| `error`, stage `redeploy` | (absent) | Failed before the current version was taken out of service; nothing changed. Messages: `Docker image not found in registry`, `Failed to pull Docker image`, the `409` messages above, `Application state conflict`, `Redeploy timed out`, `Redeploy canceled`, `Redeploy canceled: the controller is shutting down; nothing changed`, `Redeploy failed` | `1` |
| `error`, stage `rollback`, `Redeploy failed; the previous version was restored` | `restored` | The previous container is `<name>` again, in the state it was in before the redeploy (running, or stopped if it was stopped); includes its `container_id` and `readiness`. Volume data is not rolled back | `1` |
| `error`, stage `rollback`, `Redeploy failed and the previous version was not restored; run: atlas apps rollback <name> --yes` | `failed` | Manual action needed ([incomplete redeploys](runtime.md#redeploying-and-rolling-back)) | `2` |

Example of a redeploy whose new version fails the readiness check:

```text
{"type":"progress","stage":"redeploy","message":"Redeploying application: hello"}
{"type":"progress","stage":"image","message":"Checking image: nginx:stable-alpine"}
{"type":"progress","stage":"image","message":"Using cached image: nginx:stable-alpine"}
{"type":"progress","stage":"volume","message":"Preparing volume: hello-data"}
{"type":"progress","stage":"redeploy","message":"Keeping current version as hello_previous"}
{"type":"progress","stage":"redeploy","message":"Stopping current version: hello"}
{"type":"progress","stage":"container","message":"Creating container: hello"}
{"type":"progress","stage":"container","message":"Container created: hello"}
{"type":"progress","stage":"container","message":"Starting container: hello"}
{"type":"progress","stage":"container","message":"Container started: hello"}
{"type":"progress","stage":"readiness","message":"Waiting for application readiness (timeout 5s)"}
{"type":"progress","stage":"readiness","message":"Application not ready: HTTP status 404"}
{"type":"progress","stage":"rollback","message":"New version did not pass the readiness check; rolling back"}
{"type":"progress","stage":"rollback","message":"Removing new version: hello"}
{"type":"progress","stage":"rollback","message":"Starting previous version: hello"}
{"type":"progress","stage":"rollback","message":"Restoring container name: hello"}
{"type":"progress","stage":"rollback","message":"Previous version restored: hello"}
{"type":"progress","stage":"readiness","message":"Previous version: Application is ready"}
{"type":"progress","stage":"proxy","message":"Proxy routes already up to date"}
{"type":"error","stage":"rollback","message":"Redeploy failed; the previous version was restored","container_id":"3f2a9c…","readiness":"ready","rollback":"restored"}
```

The proxy message after a rollback depends on the routes at that moment.
