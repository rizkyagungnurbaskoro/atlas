# Quick start

From a clean Linux or macOS machine to a deployed, routed app in a few
minutes. Everything stays on loopback: the Controller on
`127.0.0.1:9000`, the proxy on `127.0.0.1:8080`, the app's own port on
`127.0.0.1:8081`. Nothing is exposed to the network.

For a long-running install (service user, systemd), follow
[install.md](install.md) instead.

## Prerequisites

- Linux or macOS on amd64 or arm64.
- Docker Engine and the `docker` CLI, running as your user (Docker
  Desktop or Colima on macOS). Access to the Docker socket is equivalent
  to root on the host ([security.md](security.md)).
- Go `1.27.4` or newer (the version in `go.mod`), Git, `openssl`, `curl`.
- Free host ports `8080`, `9000` and `8081`.

## 1. Build

```bash
git clone https://github.com/rizkyagungnurbaskoro/atlas.git
cd atlas
mkdir -p ~/.atlas/bin
go build -o ~/.atlas/bin/atlas ./cmd/atlas
go build -o ~/.atlas/bin/atlas-controller ./cmd/controller
```

`scripts/build.sh` builds versioned binaries for all platforms into
`dist/` instead ([install.md](install.md#build-from-source)).

## 2. Configure

Create an API token once, in a file only you can read:

```bash
mkdir -p ~/.config/atlas
(umask 077 && printf 'ATLAS_API_TOKEN=%s\n' "$(openssl rand -hex 32)" > ~/.config/atlas/controller.env)
```

Then, **in every terminal you use below**:

```bash
set -a; . ~/.config/atlas/controller.env; set +a
export ATLAS_HOME="$HOME/.atlas"
export PATH="$HOME/.atlas/bin:$PATH"
```

The Controller and the CLI must see the same `ATLAS_API_TOKEN`.
`ATLAS_HOME` holds the proxy configuration that `atlas-proxy`
bind-mounts; keep it fixed. On macOS it must be a directory your Docker
VM can mount; your home directory is shared by default in Docker Desktop
and Colima. All variables are listed in [cli.md](cli.md#environment).

## 3. Initialize and start the Controller

In terminal 1:

```bash
atlas init
```

```text
Initializing Atlas...
✓ Docker network atlas-network is ready
✓ Nginx configuration ready: /home/you/.atlas/.atlas-local/nginx/default.conf
Creating Atlas proxy...
✓ Atlas proxy created: …
✓ Atlas proxy configuration is valid
✓ Atlas proxy is running
✓ Atlas proxy restart policy is unless-stopped
✓ Active Nginx configuration is valid
✓ Atlas proxy HTTP readiness verified
Atlas initialization completed successfully.
```

Then run the Controller in the foreground:

```bash
atlas-controller
```

Its log starts with `version: atlas dev (…)`, then
`configuration: listen=127.0.0.1:9000 (source=default) auth=enabled`,
`configuration: base_domain=localhost (source=default)`,
`API authentication enabled` and
`Atlas Controller listening on 127.0.0.1:9000`. Leave it running.

In terminal 2 (after the three `export` lines from step 2):

```bash
atlas apps list
```

```text
No Atlas-managed applications found.
```

## 4. Deploy an app

Write a minimal [deploy spec](spec.md) with a named volume:

```bash
mkdir -p ~/atlas-demo && cd ~/atlas-demo
cat > hello.json <<'EOF'
{
  "name": "hello",
  "image": "nginx:stable-alpine",
  "host_port": 8081,
  "container_port": 80,
  "memory_mb": 128,
  "cpus": 0.5,
  "volumes": [
    {"name": "hello-data", "container_path": "/data"}
  ]
}
EOF
atlas apps deploy --file hello.json
```

```text
Sending deployment request to Atlas Controller...
Waiting for deployment to complete...
[DEPLOYMENT] Deployment accepted
[IMAGE] Checking image: nginx:stable-alpine
[IMAGE] Using cached image: nginx:stable-alpine
[VOLUME] Preparing volume: hello-data
[CONTAINER] Creating container: hello
[CONTAINER] Container created: hello
[CONTAINER] Starting container: hello
[CONTAINER] Container started: hello
[READINESS] Waiting for application readiness (timeout 30s)
[READINESS] Application is ready
[PROXY] Proxy routes synchronized

Application deployed successfully!
Name:         hello
Status:       deployed
Readiness:    ready
Container ID: …
URL:          http://hello.localhost:8080
```

Open <http://hello.localhost:8080> in a browser (most browsers resolve
`*.localhost` to loopback), or ask the proxy directly:

```bash
curl -sS -o /dev/null -w '%{http_code}\n' -H 'Host: hello.localhost' http://127.0.0.1:8080/
```

This prints `200`. If you get `404`, the route is not synced yet; see
[step 9](#9-proxy-status).

## 5. Inspect and read logs

```bash
atlas apps inspect hello
atlas apps logs hello
```

`inspect` shows the ID, image, `State`, `Running` and `Restarts`. `logs`
shows the last 100 lines with timestamps.

## 6. Redeploy

Change the spec and replace the running version. The old version keeps
its data and stays available until the new one is ready:

```bash
sed 's/"cpus": 0.5/"cpus": 0.5, "env": {"GREETING": "v2"}/' hello.json > hello-v2.json
atlas apps redeploy --file hello-v2.json
```

The result ends with `Status:       redeployed`, the new
`Container ID:` and `Previous:` (the replaced container, now removed).
The `hello-data` volume is mounted by the new version.

## 7. Rollback

A redeploy whose new version is not `ready` rolls back by itself. Try it
with a readiness path that does not exist:

```bash
cat > hello-broken.json <<'EOF'
{
  "name": "hello",
  "image": "nginx:stable-alpine",
  "host_port": 8081,
  "container_port": 80,
  "memory_mb": 128,
  "cpus": 0.5,
  "volumes": [
    {"name": "hello-data", "container_path": "/data"}
  ],
  "readiness": {"path": "/missing", "timeout_seconds": 5}
}
EOF
atlas apps redeploy --file hello-broken.json; echo "exit=$?"
```

```text
…
[READINESS] Application not ready: HTTP status 404
[ROLLBACK] New version did not pass the readiness check; rolling back
…
[ROLLBACK] Previous version restored: hello
[READINESS] Previous version: Application is ready
[PROXY] …

Previous version restored.
Readiness:    ready
Container ID: …
Error: redeploy failed: Redeploy failed; the previous version was restored
exit=1
```

The previous version runs again; `atlas apps list` shows only `hello`.

`atlas apps rollback hello --yes` is the **manual** recovery for a
redeploy that did not finish (for example the Controller crashed in the
middle, `hello_previous` appears in `atlas apps list`, or redeploy exited
with code `2`). Here there is nothing to roll back, so it answers
`Error: rollback failed (HTTP 404): {"error":"No previous version to roll back to"}`.
To go back to an older release after a successful redeploy, redeploy the
older spec: `atlas apps redeploy --file hello.json`.

## 8. Stop, start, restart

```bash
atlas apps stop hello
atlas apps start hello
atlas apps restart hello
```

Each prints `Application:` and `Status:` (`stopped`, `running`,
`restarted`); `start` and `restart` also print `Readiness:`. A stopped
app stays stopped across Docker and host restarts until you start it.

## 9. Proxy status

`curl` reads the token from a header file, so it never appears on the
command line or in the process list. Create the file once:

```bash
(umask 077 && printf 'Authorization: Bearer %s\n' "$ATLAS_API_TOKEN" > ~/.config/atlas/auth.header)
curl -sS -H @"$HOME/.config/atlas/auth.header" http://127.0.0.1:9000/proxy/status
```

`consecutive_failures` `0` and `routes` `1` mean the route for `hello`
is active. Routes are synced after every change and every 30 seconds
([reconciliation.md](reconciliation.md)). The full response is in
[api.md](api.md#get-proxystatus).

## 10. Delete

Delete works only on a stopped app. Its volumes are kept:

```bash
atlas apps stop hello
atlas apps delete hello --yes
docker volume ls --filter label=atlas.app=hello
```

The last command lists `hello-data`. Deploying `hello` again with the
same volume name reuses its data ([volumes.md](volumes.md)).

## 11. Shut down

Press Ctrl-C in terminal 1. The Controller gives running requests up to
60 seconds to finish, then logs `HTTP server stopped` and exits; a full
stop takes at most about 85 seconds
([Stopping the controller](runtime.md#stopping-the-controller)).
`atlas-proxy` and any remaining apps keep running without it; only the
API is gone. Start `atlas-controller` again to continue.

To stop the proxy as well:

```bash
docker stop atlas-proxy
```

It stays stopped across restarts until the next `atlas init`. Removing
Atlas's containers, network or volumes is destructive and never needed
for this guide; if you want to, follow
[Uninstall](install.md#uninstall), which checks each resource first.

## Next steps

- [cli.md](cli.md): every command, its output and exit codes.
- [spec.md](spec.md): all deploy spec fields and limits.
- [api.md](api.md): the REST API and NDJSON streams.
- [runtime.md](runtime.md): restarts, readiness, redeploy, base domain
  and proxy address.
