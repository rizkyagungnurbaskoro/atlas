# Proxy reconciliation

Atlas keeps the Nginx routes in `atlas-proxy` in line with the apps that
are actually running. This guide explains when that happens and how to
check it. The design is in [ADR-0004](adr/0004-proxy-reconciliation.md).

## Desired and observed state

- **Desired**: one route per running container that has
  `atlas.managed=true`, is attached to `atlas-network`, and has valid
  `atlas.route.hostname` and `atlas.route.port` labels. Docker labels
  are the only source of truth. Atlas has no database.
- **Observed**: the file `/etc/nginx/conf.d/atlas-routes.conf` inside
  `atlas-proxy`. If the file is missing, it counts as no routes.

When the two match, nothing happens: no write and no Nginx reload. When
they differ, Atlas writes a candidate file, checks it with `nginx -t`,
installs it, and reloads Nginx. If anything fails, the previous file is
restored.

Reconcile never creates, starts, stops, or deletes containers, and it
never creates the proxy. It only rewrites the Atlas routes file, and only
inside a running container named `atlas-proxy` that carries
`atlas.proxy=true`.

## When reconcile runs

| Trigger | Behavior |
|---|---|
| Controller start | Runs in the background, retrying with increasing delay (1s up to 30s) until it succeeds. The API is available immediately |
| Every 30 seconds | Full reconcile |
| After a successful deploy, redeploy, rollback, start, stop, restart, or delete (and after a failed redeploy or rollback that changed containers) | Runs right away. If another reconcile holds the lock for more than 10s, the result is `deferred`, and the current holder runs one extra reconcile when it finishes. A change deferred during that extra reconcile waits for the next periodic run (at most 30s) |

Each attempt is limited to 60 seconds. Changes made outside Atlas, such
as `docker rm` or recreating the proxy, are picked up within about 30
seconds.

## Where you see the result

- **Lifecycle responses** (`POST /deploy`, start, stop, restart,
  delete, rollback) include `"proxy_sync"`, one of `synced`,
  `unchanged`, `failed`, `deferred`, or `unavailable`. The app operation
  itself succeeded even when this field reports `failed` or `deferred`.
- **`atlas apps deploy`** and **`atlas apps redeploy`** (the NDJSON
  streams) print a `[PROXY] ...` progress line before the final result,
  for example `Proxy routes synchronized`.
- **`GET /proxy/status`** returns the status. It requires the API token
  when `ATLAS_API_TOKEN` is set; the header file is created as in
  [security.md](security.md#api-token-authentication):

  ```bash
  curl -H @"$HOME/.config/atlas/auth.header" http://127.0.0.1:9000/proxy/status
  ```

  | Field | Meaning |
  |---|---|
  | `syncing` | A reconcile is running now |
  | `last_trigger` | What started the last attempt: `startup`, `periodic`, `deploy`, `redeploy`, `rollback`, `stop`, `start`, `restart`, or `delete`; `""` before the first attempt |
  | `last_attempt` / `last_success` | RFC3339 UTC times, or `null` if none yet |
  | `consecutive_failures` | `0` is healthy. A rising count means every attempt is failing |
  | `last_error_class` | `""`, `docker_unavailable`, `proxy_missing`, `proxy_unmanaged`, `proxy_unavailable`, `timeout`, or `sync_failed` |
  | `routes` | Routes in the last successful reconcile |
  | `skipped` / `skipped_routes` | Atlas containers left out, as `{"container": "<12-char id>", "reason": "..."}` |

  Status is kept in memory and resets when the controller restarts. Raw
  error details appear only in the controller log.

## Skipped containers

A skipped container gets no route, so its hostname returns `404`. Other
apps are not affected. The reason is one of:

| Reason | Meaning | Fix |
|---|---|---|
| `incomplete route labels` | Only one of the two route labels is set | Redeploy the app with Atlas |
| `invalid route port` | Port is not a number from 1 to 65535 | Fix the port in the spec and redeploy |
| `invalid app name` | Container name is not a valid Atlas name | Redeploy under a valid name |
| `hostname mismatch` | Hostname label is not `<name>.<configured base domain>` (`ATLAS_BASE_DOMAIN`, default `localhost`), for example after the base domain changed | Redeploy with Atlas, or restore the previous base domain; do not edit labels by hand |
| `duplicate hostname` | Two or more containers claim the same hostname; all of them are skipped | Remove the extra containers |

`skipped_routes` identifies the container by its short ID. Use
`docker ps -a --filter id=<id>` to find it. Docker cannot change labels
on an existing container, so the fix is always to delete and redeploy.
Containers with no route labels at all are ignored and are not counted
as skipped.

## Troubleshooting

| Symptom | Check | What to do |
|---|---|---|
| `consecutive_failures` keeps rising, `docker_unavailable` | `docker info` | Start or fix Docker. Routes already in the proxy stay as they were |
| `proxy_missing` | `docker ps -a --filter name=atlas-proxy` | Run `atlas init`. The next reconcile restores the routes |
| `proxy_unavailable` | `docker ps -a --filter name=atlas-proxy` | The proxy is stopped. Start it (or run `atlas init`) |
| `proxy_unmanaged` | `docker inspect atlas-proxy` | A container named `atlas-proxy` that Atlas did not create. Atlas refuses to touch it. Investigate before changing anything |
| `sync_failed` | Controller log; `docker exec atlas-proxy nginx -t` | The live config was not changed if validation failed. Report the log line |
| App hostname returns `404` | `skipped_routes` | See "Skipped containers" |
| App hostname returns `404` right after a deploy | Response said `deferred` | Wait up to 30s |
| App hostname returns `502` | App stopped or crashing | See [runtime.md](runtime.md) |

## Limitations

- Changes made outside Atlas are picked up by polling, not instantly.
- Status is not stored and is lost when the controller restarts.
- Only one controller process may run. The sync lock is per process, but
  a second controller on the same host is refused at startup
  ([ADR-0011](adr/0011-single-controller-lock.md)).
- Leftover `created` containers from an interrupted deploy (ADR-0003) are
  not removed automatically. Remove them with
  `atlas apps delete <name> --yes`.
- Matching file content counts as in sync. Atlas does not check which
  configuration the running Nginx has loaded.
- Not yet verified on a real daemon: startup and periodic timing, and
  the deferred follow-up. They are tested with fakes; the integration
  tests cover drift repair and skipped routes.
