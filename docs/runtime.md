# Atlas runtime behavior after restarts

This guide explains what happens to Atlas apps and the `atlas-proxy`
when a container crashes, the Docker daemon restarts, or the host
reboots. The design and its tradeoffs are in
[ADR-0002](adr/0002-reboot-safe-runtime.md).

## Summary

| Event | Apps | `atlas-proxy` | Routes |
|---|---|---|---|
| App process exits or crashes | Restarted by Docker (back-off starts at 100ms) | Unaffected | Nginx finds the app again at its new IP within 10s |
| Docker daemon restart / host reboot | Running apps come back | Comes back | The last active `atlas-routes.conf` is reused |
| `atlas apps stop <app>` then daemon restart | Stays stopped | Comes back | Requests for the stopped app return `502` |
| Routed app deleted outside Atlas | Gone | Starts normally | That hostname returns `502` until the next proxy sync |

Host reboots are only covered if the Docker service itself starts at
boot. Docker Desktop and Colima start only when you open them (or
enable "start at login").

## Restart policy

Atlas creates app containers and `atlas-proxy` with the Docker restart
policy `unless-stopped`:

- Docker restarts the container whenever its main process exits, with
  any exit code, and after a daemon restart.
- A container stopped intentionally (`atlas apps stop <app>`, which uses
  `docker stop`) stays stopped, including across daemon restarts and
  reboots. Start it again with `atlas apps start <app>`.
- A container that keeps crashing is restarted with an increasing delay
  and shows as `Restarting` in `docker ps`. Check its logs with
  `atlas apps logs <app>`.

Check a container's policy (read-only):

```bash
docker inspect --format '{{.HostConfig.RestartPolicy.Name}} restarts={{.RestartCount}}' <app>
```

## Log rotation

New app containers and a newly created `atlas-proxy` use the `json-file`
log driver with `max-size=10m` and `max-file=3`, so each container keeps
at most about 30 MB of logs. Older lines are discarded. `atlas apps logs` and
`docker logs` only show what is still retained. Atlas sets this driver
explicitly, so it overrides any default `log-driver` configured in the
daemon's `daemon.json` (for example `journald` or `local`) for Atlas
containers.

## Routing when an app is down

Each generated Nginx server block resolves its app at request time
through Docker's embedded DNS (`resolver 127.0.0.11 valid=10s`). Because
of this:

- The proxy starts and reloads even if a routed app is stopped or
  missing.
- A request for a stopped or missing app returns `502 Bad Gateway`
  (after at most 5s if DNS does not answer). Other apps keep working.
- `nginx -t` no longer reports unresolvable app names. A missing app is
  a runtime `502`, not a configuration error. App names, hostnames, and
  ports are still validated before Atlas writes any configuration.

## Application reachability

Each app is served by `atlas-proxy` at `http://<name>.<base domain>`, on
the host address the proxy publishes. Both parts are configurable since
M6 ([ADR-0007](adr/0007-app-reachability.md)); leaving the variables
unset keeps `http://<name>.localhost:8080`. The rules are in
`internal/appaddr`.

| Variable | Used by | Default | Accepted values |
|---|---|---|---|
| `ATLAS_BASE_DOMAIN` | Controller (labels and routing), CLI (printed URL) | `localhost` | Lowercase DNS labels (`a-z`, `0-9`, `-`) separated by single dots, each 1-63 characters without a leading or trailing hyphen, at most 212 characters; not an IP address; not under `.invalid` |
| `ATLAS_PROXY_ADDR` | Controller (reserved `host_port`, read at startup), CLI (`atlas init`, printed URL) | `127.0.0.1:8080` | `host:port` with host exactly `127.0.0.1`, `[::1]` or `localhost` (normalized to `127.0.0.1`) and port `1`-`65535` |

- **Same value everywhere.** Set `ATLAS_BASE_DOMAIN` identically for the
  controller and the CLI, and `ATLAS_PROXY_ADDR` identically for the
  controller, `atlas init`, `atlas apps deploy` and `atlas apps redeploy`.
  The controller reads `ATLAS_PROXY_ADDR` **only at startup** to reserve
  its port against app `host_port` claims (default `8080`); a running
  controller never hot-reloads it, so after changing `ATLAS_PROXY_ADDR`
  you must restart the controller with the new value.
- **Fail closed.** A set but invalid value, including an empty one, is an
  error; nothing falls back to the default and values are not trimmed.
  The controller exits with `configuration error: invalid
  ATLAS_BASE_DOMAIN: …` or `configuration error: invalid
  ATLAS_PROXY_ADDR: …` before contacting Docker; `atlas init` fails
  before contacting Docker; `atlas apps deploy` sends no request.
- **Loopback only.** Serving applications on other interfaces is not
  supported in this release; `0.0.0.0`, LAN and public addresses are
  refused. To reach apps from other machines, put your own TLS reverse
  proxy in front, see
  [Serving apps to other machines](#serving-apps-to-other-machines-first-release).
- **No TLS, no DNS.** Atlas serves plain HTTP and never creates DNS
  records or edits hosts files. `*.localhost` resolves to loopback in
  most browsers and resolvers. For another base, point the names at the
  proxy address yourself, for example in `/etc/hosts`
  (`127.0.0.1 demo.apps.home.arpa`, or `::1 demo.apps.home.arpa` if the
  proxy is published on `[::1]`) or a local DNS server. Prefer
  `localhost`, a `.test` domain or a `home.arpa` subdomain. Do not use
  `.local`: it is reserved for mDNS and resolves unpredictably.
- **Ports below 1024.** `ATLAS_PROXY_ADDR=127.0.0.1:80` gives URLs
  without a port, but the Docker daemon must be allowed to bind
  privileged ports (rootless Docker usually is not).

A successful deploy prints where the app is reached:

```
Container ID: 3f2a…
URL:          http://demo.localhost:8080
```

The port is omitted when it is `80`. The CLI builds this line from its
own environment; it does not ask the controller.

### Changing the base domain

1. Set `ATLAS_BASE_DOMAIN` for the controller and restart it. The
   startup log shows
   `configuration: base_domain=<base> (source=ATLAS_BASE_DOMAIN)`.
2. Set the same value for the CLI.
3. Redeploy each app (`atlas apps redeploy --file <path>`, or
   `atlas apps stop <app>`, `atlas apps delete <app> --yes`, then
   `atlas apps deploy --file <path>`). Until then, apps deployed under the
   old base are skipped as `hostname mismatch` (see
   [reconciliation.md](reconciliation.md#skipped-containers)) and their
   old and new hostnames return `404`; Docker cannot change labels on an
   existing container. Named volumes survive a redeploy.

To undo, restore the previous value and restart the controller: the next
reconcile (within about 30 seconds) routes the old apps again.

### Changing the proxy address

`atlas init` never recreates an existing `atlas-proxy`. If the proxy
publishes a different address than `ATLAS_PROXY_ADDR`, init stops with
`proxy port binding mismatch: expected <want>, got <have>; …` and changes
nothing. To move the proxy (this removes it, so it needs owner
approval):

1. Verify that the container is the Atlas proxy. The output must be the
   container ID followed by `true`; if it is not, stop and do not remove
   the container:

   ```bash
   docker inspect atlas-proxy --format '{{.Id}} {{index .Config.Labels "atlas.proxy"}}'
   ```

   Note the container ID it prints; step 3 removes that exact container.

2. Set the new address, for example `export ATLAS_PROXY_ADDR=127.0.0.1:18080`.
3. Remove only that proxy, by the ID from step 1: `docker rm -f <id>`. Apps, volumes and
   `atlas-network` are not affected; apps are unreachable until step 4
   completes.
4. Run `atlas init` with the same `ATLAS_HOME` as before. It creates the
   proxy on the new address and checks readiness there.
5. **Restart the Controller with the same `ATLAS_PROXY_ADDR`.** The
   reserved proxy port is read from `ATLAS_PROXY_ADDR` **only at
   startup**. Until the Controller restarts, it keeps its old
   reservation: it still refuses the freed old port (`8080` by default)
   and does not refuse the new proxy port, so an app could claim it.
   - **systemd:** add or update `ATLAS_PROXY_ADDR=127.0.0.1:18080` (the
     new address from step 2) in `/etc/atlas/controller.env` (the unit's
     `EnvironmentFile`), then run `sudo systemctl restart
     atlas-controller`. An invalid value stops the unit with
     `configuration error: invalid ATLAS_PROXY_ADDR: …` before it
     contacts Docker.
   - **launchd agent:** set `ATLAS_PROXY_ADDR` to the same value in the
     launchd agent's environment (its plist `EnvironmentVariables` or
     the environment file the agent loads) and restart that launchd
     agent so it starts with the new environment.
6. With the Controller restarted on the new `ATLAS_PROXY_ADDR`, routes
   return within about 30 seconds (the next reconcile rewrites the
   routes file).

Use the same `ATLAS_PROXY_ADDR` in the Controller's environment and for
later `atlas init` and `atlas apps deploy` runs, and restart the
Controller every time `ATLAS_PROXY_ADDR` changes because the reserved
port is read at startup. To go back, repeat the procedure with the old
address (or with the variable unset for `127.0.0.1:8080` in both the
Controller environment and the CLI).

## Serving apps to other machines (first release)

Atlas itself only listens on loopback: `atlas-proxy` publishes
`127.0.0.1:8080` (`ATLAS_PROXY_ADDR` accepts only `127.0.0.1`, `[::1]`
or `localhost`, `internal/appaddr`), every app publishes its
`host_port` on `127.0.0.1` (hard-coded for deploy and redeploy in
`internal/docker/manager.go`), and the controller listens on
`127.0.0.1:9000` and refuses requests whose `Host` is not a loopback
name (`cmd/controller/security.go`). There is no TLS. To serve apps to
other machines in this release:

```text
client --HTTPS--> your reverse proxy on the host (:443, TLS)
                  --HTTP, original Host--> 127.0.0.1:8080 (atlas-proxy)
                  --> <app> on atlas-network
```

1. **Pick a base domain** you control, for example `apps.example.com`,
   so each app is `https://<app>.apps.example.com`. Set
   `ATLAS_BASE_DOMAIN=apps.example.com` in `/etc/atlas/controller.env`
   and in the CLI's environment, restart the controller, and redeploy
   existing apps (see [Changing the base domain](#changing-the-base-domain)).
   Atlas routes only `<app>.<base domain>`; there are no per-app custom
   domains. The `URL:` line the CLI prints stays the loopback address
   (`http://<app>.apps.example.com:8080`), not the public URL.
2. **DNS:** one `A`/`AAAA` record per app hostname
   (`<app>.apps.example.com`), or one wildcard record
   (`*.apps.example.com`), pointing at the host's public address. Atlas
   never creates DNS records.
3. **Run a TLS-terminating reverse proxy on the host** that listens on
   80/443 and forwards to `127.0.0.1:8080` **with the client's original
   `Host` header**. Atlas selects the app by `Host`; any other value
   gets `404`. Never forward to `127.0.0.1:9000` (the API) or to an
   app's `host_port` (that bypasses the routing).
4. **Firewall:** allow only SSH and 80/443 inbound. Never open 9000,
   8080 or any app `host_port`.

**Caddy** (Caddy 2; obtains and renews certificates automatically,
which needs ports 80 and 443 reachable and the DNS records in place):

```caddyfile
# /etc/caddy/Caddyfile: one site address per app hostname.
demo.apps.example.com, api.apps.example.com {
	reverse_proxy 127.0.0.1:8080
}
```

Caddy's `reverse_proxy` passes the incoming `Host` header through
unchanged and sets `X-Forwarded-For` from the client address. List
every app hostname: a wildcard site address (`*.apps.example.com`)
needs a wildcard certificate, which needs the ACME DNS challenge and a
Caddy build with your DNS provider's module.

**nginx** (certificates from your ACME client, for example certbot):

```nginx
# /etc/nginx/conf.d/atlas-front.conf
server {
    listen 80;
    listen [::]:80;
    server_name demo.apps.example.com api.apps.example.com;
    return 301 https://$host$request_uri;
}

server {
    listen 443 ssl;
    listen [::]:443 ssl;
    server_name demo.apps.example.com api.apps.example.com;

    ssl_certificate     /etc/letsencrypt/live/apps.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/apps.example.com/privkey.pem;

    # atlas-proxy rejects bodies above 12m anyway (see Limitations).
    client_max_body_size 12m;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_set_header Host $host;
        # Overwrite, do not append: the client cannot inject entries.
        proxy_set_header X-Forwarded-For $remote_addr;
    }
}
```

If you use certbot's HTTP challenge, keep its `/.well-known/acme-challenge/`
location on port 80 (certbot's nginx plugin adds it).

**Firewall example (ufw).** Allow SSH first, or you lock yourself out:

```bash
sudo ufw allow OpenSSH
sudo ufw allow 80/tcp
sudo ufw allow 443/tcp
sudo ufw enable
sudo ufw status verbose
```

Docker's published ports are normally not filtered by ufw (Docker's
own iptables rules run first). That does not open Atlas ports, because
Atlas publishes nothing on a non-loopback address (see above), so
there is nothing for Docker to expose past ufw. Containers you start
yourself with `-p 8081:80` are a different matter: Docker publishes
those on every interface, past ufw.

**Limitations of the first release** (from the server block Atlas
generates, `internal/docker/proxy.go`):

- `X-Forwarded-Proto` is always `http`. Atlas sets it to `$scheme`, and
  `atlas-proxy` only listens on plain HTTP, so it overwrites the value
  from your front proxy. Apps that build absolute URLs or force HTTPS
  redirects from it can emit `http://` links or redirect in a loop;
  configure the public `https://` URL in the app instead.
- `Host` reaches the app as `$host` (lowercase, without a port).
  `X-Forwarded-For` is appended to (`$proxy_add_x_forwarded_for`), so
  the address your front proxy put first stays first. `X-Real-IP` is
  the address `atlas-proxy` saw, which is not the client.
  `X-Forwarded-Host` is not set.
- **No WebSocket** or other `Upgrade` connections: the template sets no
  `proxy_http_version 1.1` and no `Upgrade`/`Connection` headers, so
  Nginx talks HTTP/1.0 to the app and drops the upgrade. No HTTP/2 or
  gRPC to the app either.
- **Request bodies are limited to 12 MiB.** Every generated server
  block sets `client_max_body_size 12m`
  ([ADR-0013](adr/0013-proxy-upload-limit.md)); larger requests get
  `413` from `atlas-proxy`. The limit is fixed and the same for all
  apps, and apps must enforce their own, smaller limits.
- **Timeouts.** No `proxy_read_timeout` is set, so the Nginx default of 60 seconds without data from the app
  closes long-polling or slow responses. (Checked against the Atlas
  templates. That the image's own `/etc/nginx/nginx.conf` sets neither
  is what the stock image does, but it was not checked for the pinned
  digest.)
- A stopped app returns `502`, an unknown hostname `404`, from
  `atlas-proxy` through your front proxy.

Not verified by Atlas tests: the Caddy and nginx examples above (they
were not run in CI), the exact `X-Real-IP` value (typically the Docker
bridge gateway), and Docker's behaviour toward ports published on
`127.0.0.1` when other machines send packets for them (Docker Engine
28.0 and newer block this, per its release notes). The
`vm-validation` workflow checks that ports 8080, 9000 and an app port
listen only on `127.0.0.1` and are refused on the VM's own
non-loopback address.

## Application readiness

Since M8 ([ADR-0008](adr/0008-readiness.md)), deploy, start and restart
check whether the application actually serves after Docker starts it.
The check only reads: it inspects the container and sends one HTTP
request from `atlas-proxy` to the app's `atlas-network` address with a
fixed `nc` command. It never stops, removes or recreates anything, and
a not-ready app is still deployed (`success` event, HTTP 201, CLI exit
code 0) — the result is a report, not a gate.

An app is **ready** when it is running, has not restarted during the
check, has been up for at least 3 seconds, and either its Docker health
check reports `healthy` or the HTTP probe got a response (any HTTP
status without `readiness.path`; 2xx or 3xx with it). Redirects are not
followed.

| `readiness` | `readiness_reason` | Meaning |
|---|---|---|
| `ready` | (empty) | Running, stable, answered HTTP or reports healthy |
| `not_ready` | `exited` | The container exited; the message includes the exit code |
| `not_ready` | `oom_killed` | The process was killed for exceeding `memory_mb` |
| `not_ready` | `restarting` | Docker restarted it during the check (crash loop) |
| `not_ready` | `unhealthy` | The image's Docker health check reports unhealthy |
| `not_ready` | `timeout` | The probe ran but got no HTTP response before the timeout |
| `not_ready` | `http_status` | `readiness.path` kept answering 4xx/5xx; the message includes the status |
| `unknown` | `proxy_unavailable` | `atlas-proxy` is missing, not labeled `atlas.proxy=true`, stopped, or not attached to `atlas-network` (run `atlas init`) |
| `unknown` | `probe_unavailable` | `nc` is not available in the proxy image |
| `unknown` | `invalid_route_metadata` | The app's route labels are invalid or its port is not exposed |
| `unknown` | `not_on_network` | The app has no usable `atlas-network` address |
| `unknown` | `docker_unavailable` | The Docker Engine did not answer |
| `unknown` | `canceled` | The request was canceled or the container was removed during the check |
| `unknown` | `checker_unavailable` | The controller's manager cannot check readiness (not expected with the real controller) |

**Servers that drop half-closed connections.** The probe keeps its
connection open after sending the request and closes it only once the
status line has arrived (or the probe bound ends). It does not half-close
its write side: servers such as uvicorn (Python/ASGI) treat that FIN as a
disconnect and discard a response that is not yet written, which made
Atlas v0.2.1 report `timeout` for healthy apps. The request carries
`Connection: close`, so a server ends the stream after answering; a server
that never answers is still cut off by the 4-second probe bound. No
Docker `HEALTHCHECK` is needed for readiness (a `healthy` container is
still accepted as ready).

`not_ready` is only reported with positive evidence. A crash is still
detected when the probe cannot run (for example while the proxy is
down). A paused container is never reported ready. Each probe waits at
most 4 seconds and reads only the response's status line, so apps that
stream their body (server-sent events, slow or chunked bodies) are
still recognized as ready.

Timeouts: deploys wait up to 30 seconds by default
(`readiness.timeout_seconds`, 1-120; values below 4 are raised to 4 so
the stability window fits), inside the 5-minute deploy budget. Start
and restart wait up to 10 seconds with the default probe on the app's
route port. Readiness runs before the proxy sync, so a not-ready app's
route is synchronized up to the timeout later (or by the periodic
reconcile).

Spec example:

```json
{
  "name": "web",
  "image": "nginx:stable-alpine",
  "host_port": 8082,
  "container_port": 80,
  "memory_mb": 256,
  "cpus": 0.5,
  "readiness": {
    "path": "/healthz",
    "timeout_seconds": 60
  }
}
```

`readiness.path` must start with `/` and use at most 256 URL path or
query characters (no spaces, control characters or `#`). Omit
`readiness` to accept any HTTP response on `/` within 30 seconds.

Output: the deploy stream prints `[READINESS]` progress lines (a
heartbeat at most every 10 seconds), then `Readiness:` in the result.
For `not_ready` or `unknown` the CLI adds a warning line such as
`Warning: application is not ready (exited); check: atlas apps logs web`.
`atlas apps start|restart` print `Readiness:` the same way, and
`atlas apps inspect` shows `Restarts:` and, when the image defines a
health check, `Health:`.

Debugging a not-ready app:

1. `atlas apps logs <app>` — why the process exited or what it logged.
2. `atlas apps inspect <app>` — `State`, `Restarts`, `Health`.
3. `timeout`: check that the app listens on `container_port` on all
   interfaces (`0.0.0.0`), not only on `127.0.0.1` inside the container.
4. `http_status`: request the path yourself through the proxy, e.g.
   `curl -i http://<app>.localhost:8080/healthz`.
5. `unknown`: check `atlas-proxy` (`docker ps`, `atlas init`) and the
   controller log, which records the detailed cause.

## Redeploying and rolling back

Since M9 ([ADR-0009](adr/0009-redeploy-rollback.md)) an existing app can
be replaced without deleting it first:

```bash
atlas apps redeploy --file web.json   # same JSON as deploy; the name must exist
atlas apps rollback web --yes         # only after an incomplete redeploy
```

The REST equivalents are `POST /redeploy/stream` (NDJSON, the body is an
unchanged deploy spec) and `POST /apps/{name}/rollback`. `POST /deploy`
still answers 409 for an existing name.

**What happens.** Atlas keeps the running version until the new one is
proven:

1. Checks: `<name>` must exist, be Atlas-managed and belong to the app
   (404/403 otherwise); `<name>_previous` must not exist (409); the
   current container must not keep data in anonymous volumes (409, see
   below). Nothing has changed yet, so these are plain HTTP errors.
2. The image, network and named volumes are prepared, as for a deploy.
3. The current container is renamed to `<name>_previous` and stopped.
4. The new version is created as `<name>` with a new deploy ID and the
   same host port, and started.
5. Readiness gate (see [Application readiness](#application-readiness)).
6. **Success:** the previous container is removed (never its volumes),
   the proxy is synchronized, and the CLI prints `Previous:` with the
   replaced container ID.
7. **Failure:** the new container is removed, the previous one is
   started again (if it was running) and renamed back to `<name>`, and
   the proxy is synchronized. The CLI prints `Previous version
   restored.`

**Success conditions.** All of: the new container was created and
started by this redeploy; readiness is `ready`; the request was not
canceled before that. **Any `not_ready` or `unknown` result rolls back**
(for example `probe_unavailable` or `proxy_unavailable`), so an app
that does not answer HTTP needs a Docker `HEALTHCHECK` to be
redeployable. Closing the connection, Ctrl-C in the CLI and the
5-minute budget cancel the redeploy and start a rollback, which can
itself fail (`rollback: failed`, exit 2). A controller shutdown cancels
a redeploy that has not committed as soon as the shutdown starts, so it
rolls back while the controller still waits for it (see
[Stopping the controller](#stopping-the-controller)). Removing the previous
container and the proxy sync are not conditions: if the removal fails
the redeploy still succeeds, with a warning to run
`atlas apps delete <name>_previous --yes`. After that warning, use
`delete`, **not** `atlas apps rollback`: the new version passed the
gate, and a rollback would remove it and bring back the old one. (The
startup hint cannot tell this case from a crash before the gate, so it
lists both commands.)

**Downtime.** There is a short outage: the old version's stop grace
period, the new version's boot, and up to 10 seconds of proxy DNS cache.
A failed redeploy adds the readiness timeout and the rollback. Only one
version runs at a time, because both bind the same host port and
volumes are mounted read-write.

**Exit codes** (`atlas apps redeploy`): `0` success; `1` failed with
nothing changed, or failed and the previous version was restored; `2`
failed and the previous version was **not** restored, or the stream
ended without a result — check `atlas apps list` and run the recovery
below.

**Concurrency.** One operation per app at a time in a controller:
deploy, redeploy, rollback, and stop/start/restart/delete by name (or by
`<name>_previous`) answer 409 `Application operation in progress` while
another one runs. A deploy is also refused with 409 while a managed
`<name>_previous` exists.

**Data rules.**

- Named volumes are kept and mounted by the new version; Atlas never
  removes a volume during redeploy or rollback.
- Redeploy is refused (409, `Previous version stores data in an
  anonymous volume; add a named volume for that path before
  redeploying`) when the current container has volumes declared by its
  image (`VOLUME`) that are not Atlas named volumes: a new container
  would get a new, empty anonymous volume there. See
  [Moving data out of an anonymous volume](#moving-data-out-of-an-anonymous-volume).
- Data in a container's writable layer is not carried over.
- A rollback does not undo schema or data migrations the new version ran.
- The failed version's logs are removed with its container.

#### Moving data out of an anonymous volume

The data lives in the
anonymous volume, not in the container. Deleting the app and deploying
it again with a named volume for that path does **not** move it: the new
container starts with an empty named volume, and the old data stays in
the anonymous volume, which Atlas never deletes (it is left orphaned
until you remove it). To keep the data, copy it first. Run these
yourself; Atlas never does:

1. Find the anonymous volume:
   `docker inspect web --format '{{json .Mounts}}'` and note the `Name`
   of the entry whose `Destination` is the path (for example `/data`).
2. Stop the app so nothing writes during the copy:
   `atlas apps stop web`.
3. Create the named volume with Atlas's owner labels:
   `docker volume create --label atlas.managed=true --label atlas.app=web web-data`.
4. Copy with a temporary helper container that mounts both, then verify:

   ```bash
   docker run --rm -v <anonymous-volume-name>:/from:ro -v web-data:/to \
     nginx:stable-alpine sh -c 'cp -a /from/. /to/ && ls -la /to'
   docker run --rm -v <anonymous-volume-name>:/from:ro -v web-data:/to:ro \
     nginx:stable-alpine sh -c 'diff -r /from /to && echo identical'
   ```
5. Only after the copy is verified: `atlas apps delete web --yes`, add
   `{"name": "web-data", "container_path": "/data"}` to the spec's
   `volumes`, and `atlas apps deploy --file web.json`. Check the app
   and its data.
6. Later, once you no longer need it, remove the old anonymous volume
   manually (`docker volume rm <anonymous-volume-name>`). Keep it until
   you are sure.

Future redeploys of that app are then accepted.

**Incomplete redeploys.** A controller crash or a failed rollback can
leave the app in an intermediate state. Nothing is repaired
automatically. The controller logs a hint at startup, for example:

```
incomplete redeploy of web (state D5): restore the previous version with `atlas apps rollback web --yes`, or keep the new one with `atlas apps delete web_previous --yes`
```

and `web_previous` appears in `atlas apps list`. Then either:

- `atlas apps rollback web --yes` — restores the previous version: it
  removes the container named `web` only if it is Atlas-managed, belongs
  to the app and has a different deploy ID than `web_previous` (otherwise
  it answers 409 and changes nothing), then starts `web_previous` and
  renames it to `web`. The restored version is left running. It answers
  404 when there is no `web_previous`.
- `atlas apps delete web_previous --yes` — keeps the new version. Use
  it **only in state D5** (`web` running) after you have checked `web`,
  or after a successful redeploy that warned the previous version was
  kept. The command checks only that `web_previous` is Atlas-managed and
  stopped (a running one is refused with 409); it does not check `web`.
  In D2, D3, D4 or D6 it would discard the last working version, so the
  startup hint offers only the rollback there. It never removes volumes.

`web_previous` can only be stopped, started, restarted or deleted by
that exact name, never by its container ID or an ID prefix (409). Any
lifecycle call by container ID or ID prefix is first resolved to its
app and takes that app's operation lock, so it gets `409` (busy) while
a deploy or redeploy of the app is running. Starting or restarting
`web_previous` while a container named `web` exists, or `web` while an
Atlas-managed `web_previous` is running, is refused with `409`: use
`atlas apps rollback web --yes` instead.

States (`N` = `web`, `P` = `web_previous`): D2 P running, no N; D3 P
stopped, no N; D4 N created but not started; D5 N running, not
committed; D6 N exited or restarting; D7 changed outside Atlas (for
example both running) — inspect with `docker ps -a` and fix manually.

## Container runtime hardening

Since M12 every container Atlas creates runs with a fixed, restricted
runtime policy. There is no per-app opt-out in the MVP.

| Setting | Apps (deploy and redeploy) | `atlas-proxy` (when created) |
|---|---|---|
| Capabilities | drop `ALL`, add `CHOWN DAC_OVERRIDE FOWNER FSETID KILL NET_BIND_SERVICE SETGID SETUID` | drop `ALL`, add `CHOWN SETGID SETUID NET_BIND_SERVICE KILL` |
| `--security-opt` | `no-new-privileges:true` | `no-new-privileges:true` |
| `--pids-limit` | 1024 | 512 |
| Memory | `memory_mb` from the spec, `--memory-swap` equal (no swap) | 256 MiB, no swap |
| Privileged | explicitly `false` | explicitly `false` |
| Image | from the spec | pinned `nginx:1.30-alpine@sha256:8eb2b554…` ([ADR-0010 amendment](adr/0010-packaging.md#amendment-m12-2026-11-pinned-proxy-image)) |

What this removes compared with Docker's defaults: `NET_RAW`, `MKNOD`,
`SYS_CHROOT`, `SETFCAP`, `SETPCAP` and `AUDIT_WRITE` (the proxy also
loses `DAC_OVERRIDE`, `FOWNER` and `FSETID`), and the ability of
setuid/setgid binaries and file capabilities to raise privileges.

Images that may break, and what you see:

- **Raw sockets / ICMP:** `ping`, `traceroute`, `arping`, DHCP clients,
  packet capture (`tcpdump`). They fail with "Operation not permitted";
  an app whose entrypoint depends on them exits.
- **`chroot`**, creating device nodes (`mknod`), or setting file
  capabilities (`setcap`) at runtime.
- **`sudo`, `su` and other setuid binaries.** Under `no-new-privileges`
  they cannot gain privileges. Images that start as root and drop
  privileges with `su-exec`, `gosu` or `setpriv` (for example the
  official `redis`, `postgres` and `nginx` images) keep working; CI
  verifies `redis:7.4-alpine` with a named volume.
- **More than 1024 tasks** (processes plus threads) in one app, for
  example a large thread pool or a pre-fork server with many workers:
  `fork`/`clone` fails with "Resource temporarily unavailable".
- **Swap:** an app that relied on swapping beyond `memory_mb` is now
  OOM-killed at its limit (it restarts per the restart policy). Raise
  `memory_mb` instead.
- **Proxy configuration permissions:** without `DAC_OVERRIDE`, Nginx
  can only read a world-readable `default.conf`. `atlas init` creates it
  with mode `0644` regardless of the umask, and refuses to create a
  proxy when the existing file is not world-readable:
  `proxy configuration file must be world-readable …; run: chmod 0644 <path>`.
  The file holds no secrets.

How existing installations adopt it:

- **Apps:** nothing changes for running apps. The policy is applied the
  next time an app is deployed or redeployed (`atlas apps redeploy`). A
  redeploy that fails its readiness gate rolls back to the previous
  container, which keeps its old, unhardened settings. **A problem that
  appears only after the redeploy committed** (more than 1024 tasks under
  load, an OOM kill now that swap is off, a setuid binary used later)
  **cannot be rolled back by Atlas**: the previous container is removed
  at commit, and deploying the old image again applies the same policy.
  Before upgrading, try the image under the same policy on a test host:
  `docker run --rm --cap-drop ALL --cap-add CHOWN --cap-add DAC_OVERRIDE
  --cap-add FOWNER --cap-add FSETID --cap-add KILL --cap-add
  NET_BIND_SERVICE --cap-add SETGID --cap-add SETUID --security-opt
  no-new-privileges --pids-limit 1024 --memory <memory_mb>m
  --memory-swap <memory_mb>m <image>`. Apps named `atlas-proxy` or `atlas-network`, or with a
  `host_port` of 8080 or the controller's port, can no longer be
  redeployed (400); deploy them again under another name or port. Check an app (read-only):

  ```bash
  docker inspect <app> --format '{{.HostConfig.CapDrop}} {{.HostConfig.SecurityOpt}} pids={{.HostConfig.PidsLimit}}'
  docker exec <app> grep -E '^(NoNewPrivs|CapEff)' /proc/1/status
  ```

- **Proxy:** an existing `atlas-proxy` is never updated or recreated
  automatically. It still validates, and `atlas init` prints, for
  example:

  ```
  Warning: atlas-proxy was created without runtime hardening (missing: …); recreate it to adopt (see docs/runtime.md, "Recreating the proxy")
  Warning: atlas-proxy uses the legacy image "nginx:stable-alpine", not the pinned "nginx:1.30-alpine@sha256:…"; recreate it to adopt the pin …
  ```

  To adopt the hardening and the pin, recreate it as below.

### Recreating the proxy

This removes the `atlas-proxy` container (only that container), so it
needs the owner's approval. Apps, volumes, `atlas-network` and
`ATLAS_HOME` are not affected. Routing is down from step 3 until step 4
completes (typically seconds); the routes file is rebuilt by the
controller's reconcile.

1. Verify that the container is the Atlas proxy. The output must be the
   container ID followed by `true`; if it is not, stop and do not remove
   it:

   ```bash
   docker inspect atlas-proxy --format '{{.Id}} {{index .Config.Labels "atlas.proxy"}}'
   ```

2. Make sure the configuration is world-readable:
   `chmod 0644 "$ATLAS_HOME/.atlas-local/nginx/default.conf"`.
3. Remove only that proxy, by the ID from step 1: `docker rm -f <id>`.
4. Run `atlas init` as the same user, with the same `ATLAS_HOME` and
   `ATLAS_PROXY_ADDR` as before. It creates a hardened proxy from the
   pinned image and checks readiness. It must print no `Warning:` line.
5. With the controller running, routes return within about 30 seconds
   (the next reconcile rewrites the routes file); or run any lifecycle
   command, for example `atlas apps restart <app>`.

If step 4 fails, read its error (for example an image pull failure)
and run `atlas init` again; there is nothing to restore, because the old
proxy held no state besides the generated routes.

### Replacing an unlabeled proxy

A container named `atlas-proxy` without the `atlas.proxy=true` label was
not created by this Atlas version, for example a hand-made proxy from
an early development setup. The controller reports `proxy_unmanaged`
and does not update its routes, and `atlas init` refuses to replace it.
Keep it, rename it aside, and let `atlas init` create the managed proxy.
Every step can be undone.

1. Check what it is. Stop here if it is not a proxy you recognize:

   ```bash
   docker inspect atlas-proxy --format '{{.Id}} label={{index .Config.Labels "atlas.proxy"}} image={{.Config.Image}} state={{.State.Status}} restart={{.HostConfig.RestartPolicy.Name}} ports={{json .HostConfig.PortBindings}}'
   ```

   Note the restart policy for the undo step.
2. If it is running, it may still serve the hostnames it had. Stopping
   it interrupts that traffic, so get the owner's approval first, then
   `docker stop atlas-proxy`.
3. Rename it by ID, keeping it: `docker rename <id> atlas-proxy-legacy-<date>`.
4. Stop Docker from starting it again after a daemon or host restart,
   where it would compete for the same port:
   `docker update --restart no atlas-proxy-legacy-<date>`.
5. Make sure the configuration is world-readable:
   `chmod 0644 "$ATLAS_HOME/.atlas-local/nginx/default.conf"`.
6. Run `atlas init`. It creates the hardened proxy from the pinned image
   and must print no `Warning:` line. Routes return at the controller's
   next reconcile, within about 30 seconds.
7. To undo: remove only the new labeled proxy (check its label as in
   [Recreating the proxy](#recreating-the-proxy)), then
   `docker rename atlas-proxy-legacy-<date> atlas-proxy`, restore its
   restart policy with `docker update --restart <policy from step 1>`,
   and `docker start atlas-proxy` if it was running before.

### Residual risks

- **No isolation between apps.** All apps share the `atlas-network`
  bridge and can reach each other on any port. Do not co-host mutually
  untrusted apps.
- **Cloud metadata egress.** Containers can reach anything the host can,
  including a cloud provider's instance metadata service. Block it with
  a `DOCKER-USER` rule (iptables; persist it with your distribution's
  firewall tooling):

  ```bash
  sudo iptables -I DOCKER-USER -d 169.254.169.254/32 -j DROP
  ```

- **No disk quotas.** Container writable layers and named volumes share
  the host's disk; only logs are bounded (see
  [Log rotation](#log-rotation)).
- **Root inside containers.** Images that run as root still do, without
  the dropped capabilities; user namespaces are not enabled.

## Upgrading an existing installation

1. Update Atlas and run `atlas init` again. If `atlas-proxy` already
   exists, init validates it, then sets its restart policy to
   `unless-stopped` in place (`docker update`). It does not restart or
   recreate the proxy. Running init again changes nothing. A proxy that
   was set to `always` is also changed to `unless-stopped`, so an
   intentional `docker stop atlas-proxy` survives a reboot.
2. The proxy's routes file switches to the new format on the next proxy
   sync, which runs after any `atlas apps deploy`, `start`, `stop`,
   `restart`, or `delete`. Until then, the proxy keeps the old static
   upstreams and fails to restart if a routed app is down. After
   upgrading, run `atlas init`, then one lifecycle command (for example
   `atlas apps restart <app>`) while every routed app is running, so the
   new routes file is written before the next reboot.
3. Apps deployed before this change are not modified automatically.
   Optionally, enable restarts for each one yourself:

   ```bash
   docker update --restart unless-stopped <app>
   ```

   Only run this on Atlas apps (`docker inspect --format '{{index .Config.Labels "atlas.managed"}}' <app>`
   prints `true`).
4. Docker cannot change the log configuration of an existing container.
   Pre-upgrade apps and a pre-upgrade `atlas-proxy` keep their old,
   unrotated logs until they are recreated: `atlas apps stop <app>`,
   `atlas apps delete <app> --yes`, then `atlas apps deploy --file <path>`
   for an app. Recreating `atlas-proxy` means removing it,
   which needs explicit owner approval. Named volumes survive an app
   redeploy (see [volumes.md](volumes.md)).
5. Since M12, new and redeployed apps and a newly created proxy run with
   [Container runtime hardening](#container-runtime-hardening), and new
   proxies use the pinned image. An existing proxy keeps working with
   `nginx:stable-alpine` and its old settings; `atlas init` prints a
   `Warning:` line until you [recreate it](#recreating-the-proxy).

## Stopping the controller

Stop the controller with `SIGTERM` (`systemctl stop`, `kill <pid>`) or
Ctrl-C (`SIGINT`). It then shuts down gracefully
([ADR-0005](adr/0005-graceful-shutdown.md)):

1. It logs `shutting down` and stops accepting connections. New CLI
   calls fail with "connection refused".
2. Requests already running get up to 60 seconds to finish, including
   their proxy sync.
   A redeploy that has not committed is the exception: the shutdown
   cancels it at once and it rolls back (`[ROLLBACK] Controller is
   shutting down; rolling back`, CLI exit 1 with `Previous version
   restored.`). A redeploy still preparing (for example pulling the
   image) ends with `Redeploy canceled: the controller is shutting down;
   nothing changed`. A new redeploy is refused with `503 Controller is
   shutting down; retry after it restarts`. A commit already under way
   completes, and a manual `atlas apps rollback` drains like any other
   request.
3. Requests still running after 60 seconds, typically long deploys, have
   their connection closed and are canceled. A canceled deploy removes
   the container it created, as it does when the client disconnects. The
   CLI reports `deployment stream ended without a final result`; run
   `atlas apps list` after the restart and deploy again if needed.
4. The background proxy sync stops, the Docker client closes, and the
   controller logs `HTTP server stopped` and exits with status 0.

Stopping the controller during a redeploy is safe in the normal case:
the rollback starts at the beginning of the drain and has the full
shutdown budget (about 85 seconds) to finish within its own 60-second
bound. A rollback can still fail or be cut off, leaving the app in one
of the states above, when the Docker daemon hangs for more than about
60 seconds during the rollback, when the shutdown arrives while the old
version is being stopped and that stop still runs for more than about
25 seconds, or when a second signal, `SIGKILL` or the init system's stop
timeout ends the process. The next start of the controller then reports
the state, and `atlas apps rollback <name> --yes` completes it.

If the rollback itself takes most of its 60 seconds, the readiness
report on the restored version and the proxy sync that follow can still
be running when the drain ends. The stream is then closed before its
final event and the CLI exits 2 (`redeploy stream ended without a final
result`) although the previous version was restored. Check
`atlas apps list` after the restart: if `<name>` runs the previous
version and no `<name>_previous` exists, nothing else is needed.

A full stop takes at most about 85 seconds. Under systemd, keep
`TimeoutStopSec` at 90 seconds or more (90s is the default), or the
service is killed before cleanup finishes. If you ever run the controller
in a container, `docker stop` waits only 10 seconds by default; use
`docker stop -t 90` (or `--stop-timeout 90`). A second Ctrl-C or `SIGTERM`
during the shutdown terminates the controller immediately, without
cleanup; use it only when you accept a possible leftover container.

## Running under systemd

Keep the Controller's configuration in an environment file that only the
service user can read, not in inline `Environment=` lines (they show up
in `systemctl show`). Never commit this file. See
[security.md](security.md) for the variables and
[ADR-0006](adr/0006-configuration.md) for the rules.

Requirements: Docker Engine **28.0 or newer** on the same host (CI
verifies Docker Engine 28.0.4).

Create a dedicated system user and give it Docker access:

```bash
# Safe to re-run: skips the user if it exists (install.md, First run,
# step 1) and never truncates an existing controller.env.
getent passwd atlas >/dev/null ||
  sudo useradd --system --user-group --home-dir /var/lib/atlas --no-create-home \
    --shell /usr/sbin/nologin atlas
sudo usermod -aG docker atlas
sudo install -d -m 0750 -o atlas -g atlas /var/lib/atlas   # ATLAS_HOME
sudo install -d -m 0750 /etc/atlas
sudo test -e /etc/atlas/controller.env ||
  sudo install -m 0600 -o atlas -g atlas /dev/null /etc/atlas/controller.env
```

> **Membership of the `docker` group is equivalent to root on the
> host:** anyone who can act as `atlas` can start a privileged container
> and take over the machine. Use the account only for Atlas, never log
> in as it, and keep `/etc/atlas` and `ATLAS_HOME` restricted. See
> [security.md](security.md).

`/etc/atlas/controller.env` (mode `0600`):

```ini
# The local Docker Engine socket. Never a tcp:// endpoint. Required
# under this unit: without it the controller runs `docker context show`
# (needs the docker CLI and $HOME/.docker). Do not set DOCKER_CONTEXT;
# it takes precedence over DOCKER_HOST (internal/docker/context.go).
DOCKER_HOST=unix:///var/run/docker.sock
# Loopback only; 127.0.0.1, [::1] or localhost. Omit for 127.0.0.1:9000.
ATLAS_CONTROLLER_ADDR=127.0.0.1:9000
# Generate with: openssl rand -hex 32
ATLAS_API_TOKEN=<64 hex characters>
```

`/etc/systemd/system/atlas-controller.service`:

```ini
[Unit]
Description=Atlas controller
After=docker.service
Wants=docker.service

[Service]
Type=simple
User=atlas
Group=atlas
EnvironmentFile=/etc/atlas/controller.env
# The binary built from ./cmd/controller (go build -o atlas-controller ./cmd/controller).
ExecStart=/usr/local/bin/atlas-controller
Restart=on-failure
RestartSec=5
# Graceful shutdown takes at most about 85s (see Stopping the controller).
TimeoutStopSec=90
# /run/atlas, created at the first start and kept until reboot, holds the
# single-instance lock /run/atlas/controller.lock (see One controller
# per host). 0755 lets a manual run by another user find the lock file.
RuntimeDirectory=atlas
RuntimeDirectoryMode=0755
# Never remove /run/atlas (and so never unlink the lock) while the host
# is up; /run is cleared at reboot.
RuntimeDirectoryPreserve=yes

# Sandboxing. Apart from its lock file in /run/atlas (RuntimeDirectory=
# stays writable under ProtectSystem=strict), the controller writes no
# files and never reads ATLAS_HOME: it talks to Docker over the socket
# (proxy routes are copied into atlas-proxy through the Docker API) and
# listens on loopback TCP. atlas init (run separately, see install.md) is what
# writes ATLAS_HOME, and dockerd, not the controller, resolves the
# proxy's bind mount, so no ReadWritePaths= is needed and ProtectHome=
# does not matter even for an ATLAS_HOME under /home. HOME (the service
# user's /var/lib/atlas) is not used while DOCKER_HOST is set.
# Connecting to the Docker socket works on a read-only /run.
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6

[Install]
WantedBy=multi-user.target
```

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now atlas-controller
journalctl -u atlas-controller -n 20
```

`User=atlas` needs access to the Docker socket (the `docker` group
above), or the service fails when it connects to Docker.

The sandbox applies only to the controller. The CLI (`atlas init`,
`atlas apps …`) runs outside it, so `ProtectHome=yes` never affects the
CLI or an `ATLAS_HOME` under `/home`. If you later run `atlas init` from
the unit's environment (for example as `ExecStartPre=`) instead of
`sudo -u atlas`, init must write `ATLAS_HOME`: add
`ReadWritePaths=/var/lib/atlas` (your `ATLAS_HOME`). That works only
outside `/home`, `/root` and `/run/user`: `ProtectHome=yes` makes those
inaccessible, and `ReadWritePaths=` does not reopen them. For an
`ATLAS_HOME` under `/home`, use `ProtectHome=tmpfs` with
`BindPaths=<ATLAS_HOME>` instead.

An invalid value stops the service at startup with
`configuration error: invalid ATLAS_CONTROLLER_ADDR: …` (or
`… ATLAS_API_TOKEN …`) in the journal, before Docker is contacted. A
good start logs
`configuration: listen=127.0.0.1:9000 (source=ATLAS_CONTROLLER_ADDR) auth=enabled`.
If you change the port, set `ATLAS_CONTROLLER_URL` to match for the CLI,
for example `ATLAS_CONTROLLER_URL=http://127.0.0.1:19000`.

### One controller per host

The controller refuses to start while another controller holds its lock
([ADR-0011](adr/0011-single-controller-lock.md)). Under the unit the lock
is `/run/atlas/controller.lock` (from `RuntimeDirectory=atlas`); a
manual run uses that file while the service runs, otherwise
`$XDG_RUNTIME_DIR/atlas/controller.lock` or
`$TMPDIR/atlas-<uid>/controller.lock`. A good start logs
`controller lock: holding <path>`. A refused start exits with status 1,
before Docker is contacted, and logs:

```text
Atlas Controller: another Atlas controller is running: lock /run/atlas/controller.lock is held (pid 1234 according to the lock file); stop it before starting another controller
```

or, for a manual run as a user other than root or the service user,
once the service has started since boot (its lock file stays until
reboot, whether or not the service is running):

```text
Atlas Controller: cannot open controller lock /run/atlas/controller.lock: permission denied; it belongs to the Atlas service user; run the controller as that user, or as root after systemctl stop atlas-controller; other users cannot run a controller on this host until reboot while the service's lock file exists
```

Stop the other controller (`sudo systemctl stop atlas-controller`, or
the process with the logged pid) before starting another; never delete
the lock file (`RuntimeDirectoryPreserve=yes` keeps it so that every
controller locks the same file). For the permission error, run the
controller as the service user, or as root after
`sudo systemctl stop atlas-controller`; any other user cannot run a
controller on this host until the next reboot, even with the service
stopped. The kernel releases the lock whenever the holding process
exits, including a crash or `SIGKILL`, so a leftover file never blocks a
start. Under `Restart=on-failure` a refused service start is retried
every 5 seconds until the other controller stops, including a manual run
as root or the service user that took the lock while the service was
stopped. `atlas init` does not
take the lock, so the upgrade flow (init while the controller runs) is
unchanged. The lock covers controllers on one host (per user for ad-hoc
runs outside the service); it does not stop two hosts from sharing one
Docker daemon.

## Troubleshooting

| Symptom | Likely cause | What to do |
|---|---|---|
| `502 Bad Gateway` for one app | App stopped, crashing, or deleted | `atlas apps inspect <app>` / `docker ps -a`; `atlas apps start <app>` or check `atlas apps logs <app>` |
| `502` right after an app restarted | DNS answer still cached (up to 10s), or app not listening yet | Wait a few seconds and retry |
| `404` for an app hostname | Proxy routes are older than the app, or the app was skipped | Check `GET /proxy/status` (see [reconciliation.md](reconciliation.md)); routes reconcile within about 30s |
| Proxy not running after reboot | Docker not started at boot, or a pre-upgrade proxy with the old policy and static upstreams | Start Docker; run `atlas init`; check `docker logs atlas-proxy` for `host not found in upstream` (old config): start the missing app so the proxy can start (a sync cannot run while the proxy is down) |
| App keeps restarting | The app's process exits | `atlas apps logs <app>`; stop it with `atlas apps stop <app>` to stop the loop |
| Deploy prints `Readiness:    not_ready` or `unknown` | The app crashed, does not answer HTTP, or the check could not run | See [Application readiness](#application-readiness) |
| `atlas init`: `proxy port binding mismatch: expected …, got …` | `ATLAS_PROXY_ADDR` differs from the existing proxy's binding | Unset it or set it to the "got" address, or follow [Changing the proxy address](#changing-the-proxy-address) |
| `atlas init`: `not labeled atlas.proxy=true` | A container named `atlas-proxy` that Atlas did not create | Rename or remove that container yourself after checking what it is; Atlas never touches it |
| `404` for every app after changing `ATLAS_BASE_DOMAIN` | Apps carry the old hostname label | Redeploy them, or restore the old value (see [Changing the base domain](#changing-the-base-domain)) |
| `atlas init`: `Warning: atlas-proxy was created without runtime hardening` or `… uses the legacy image …` | Proxy created by an Atlas version before M12 | Nothing is broken; to adopt, [recreate the proxy](#recreating-the-proxy) |
| `atlas init`: `proxy configuration file must be world-readable` | `default.conf` was created under a restrictive umask | `chmod 0644 <path>`, then run `atlas init` again |
| Controller exits with `another Atlas controller is running: …` or `cannot open controller lock …` | A second controller was started, or a manual run is not the service user | Stop the other controller first, or run as the service user; see [One controller per host](#one-controller-per-host) |
| A deploy is `not_ready`, or a redeploy rolls back, and `atlas apps logs` shows "Operation not permitted" or "Resource temporarily unavailable" | The image needs a dropped capability, a setuid binary, or more than 1024 tasks | See [Container runtime hardening](#container-runtime-hardening). A rolled-back redeploy leaves the previous (unhardened) version running; deploy an image that works without those privileges |

After a daemon restart, the controller reconciles proxy routes on its
own: at startup and then every 30 seconds (see
[reconciliation.md](reconciliation.md)). An app removed outside Atlas
loses its route within about 30 seconds.
