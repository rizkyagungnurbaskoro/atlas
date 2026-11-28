# Atlas dashboard

The dashboard is a web UI for one operator. It is a Next.js server that
runs on the same host as the Controller and calls the Controller's API
on loopback. The browser talks only to the dashboard and never sees the
API token. The design is in
[ADR-0012](adr/0012-web-dashboard.md).

The dashboard is optional. The Controller and the `atlas` CLI work
without it, and the dashboard changes nothing in the API, the CLI or
Docker.

The dashboard signs in the operator and provides:

- **Views:** Controller health, proxy status, the app list and app
  details (D1).
- **Operations (D2):**
  - deploying with live progress
  - recent logs
  - start, stop, restart and delete; stop and delete ask you to type
    the app name to confirm

Redeploy and rollback come in D3.

### Deploy progress and cancellation

- **Live progress.** A deploy streams its progress into the page.
- **Leaving the page.** Moving to another dashboard page does not
  cancel the deploy: it continues, and the result shows up in the app
  list.
- **Canceling.** **Cancel deploy**, closing the tab, or reloading the
  page closes the connection, and the Controller then cancels the
  deploy. The browser warns before a close or a reload.
- **Unknown outcome.** If the stream ends without a result, the page
  says the outcome is unknown. Check the app list.

### Environment values

- They are entered in masked fields and sent once.
- They are cleared from the form after submit.
- They are never shown again, because the Controller does not return
  them.

## Requirements

- **Node.js 24 LTS** (`dashboard/.nvmrc`; `package.json` requires
  `>=24 <25`). Node is needed to build and to run the dashboard. npm
  is needed only to build.
- A running Controller on the same host, on loopback (default
  `http://127.0.0.1:9000`).
- Chromium or Firefox (see [Browser support](#browser-support)).

The dashboard needs no Docker access, no Docker CLI and no Docker
environment variables.

## Build

From a checkout of the repository:

```bash
cd dashboard
npm ci          # exact versions from package-lock.json
npm run build   # next build, then copies static assets into .next/standalone
```

`npm run build` produces a self-contained server in
`.next/standalone/`: `server.js`, a `package.json`, the traced
`node_modules/` it needs and `.next/` (including `.next/static`, copied
there by `scripts/postbuild.mjs`). The build does not read
`ATLAS_API_TOKEN` or the password hash; configuration is read at
startup.

### Packaging layout

To install the dashboard somewhere other than the source tree, copy the
contents of `.next/standalone/` and add the launcher as
`scripts/start.mjs`:

```text
/opt/atlas-dashboard/
├── server.js
├── package.json
├── node_modules/
├── .next/              # server code, manifests and .next/static
└── scripts/
    └── start.mjs       # copied from dashboard/scripts/start.mjs
```

```bash
# Run from dashboard/ after npm run build. Use a new, empty directory:
# copying over an older install leaves stale files behind.
sudo install -d -m 0755 /opt/atlas-dashboard
sudo cp -R .next/standalone/. /opt/atlas-dashboard/
sudo install -D -m 0644 scripts/start.mjs /opt/atlas-dashboard/scripts/start.mjs
sudo chown -R root:root /opt/atlas-dashboard
```

The files stay owned by root and read-only for the service user. The
launcher looks for the server at `../.next/standalone/server.js` (the
source tree) and then at `../server.js` (this layout), relative to
itself. Do not place `start.mjs` next to `server.js`; it would not find
the server.

`npm run hash-password` is not part of the package. Run it from the
source tree (see below).

## Password hash

The dashboard has a single operator password. It stores only a scrypt
hash, in `ATLAS_DASHBOARD_PASSWORD_HASH`. There is no way to run the
dashboard without one.

```bash
cd dashboard
npm run -s hash-password
```

On a terminal it asks for the password twice, with echo off. When stdin
is not a terminal, it reads the password from stdin (one trailing
newline is removed). It never takes the password as an argument, so the
password stays out of shell history and process lists. The minimum
length is 12 characters. The output is one line:

```text
scrypt$N=131072,r=8,p=1$<salt base64>$<hash base64>
```

The hash is not secret in the way the API token is, but treat it as
sensitive: it allows an offline guessing attack on the password. Keep it
in the `0600` environment file below.

## Configuration

The dashboard reads these environment variables at startup. A set but
invalid value stops it with an error that does not echo the value.

| Variable | Default | Meaning |
|---|---|---|
| `ATLAS_DASHBOARD_ADDR` | `[::1]:3000` | Listen address. Loopback only: host `[::1]`, `127.0.0.1` or `localhost` (bound as `127.0.0.1`), with a port. Must be `[::1]` unless `ATLAS_DASHBOARD_HOST` is a fallback name. Any other host is refused; there is no opt-in for a network bind |
| `ATLAS_DASHBOARD_HOST` | `[::1]` | The host the dashboard answers on (cookie isolation). Keep `[::1]`. Only on hosts without IPv6 loopback, set a name with one label containing `_` followed by `.localhost` (for example `atlas_dashboard.localhost`) and bind `127.0.0.1`; this isolates the cookie less well (see Security) |
| `ATLAS_BASE_DOMAIN` | `localhost` | Used only to build app links (`http://<name>.<base>[:port]`). Set it to the same value as the controller's. Validated like the controller's; an invalid value stops the dashboard at startup |
| `ATLAS_PROXY_ADDR` | `127.0.0.1:8080` | Only its port is used in app links (omitted when `80`). Set it to the same value as for `atlas init`. A loopback `host:port`, validated like the CLI's; an invalid value stops the dashboard at startup |
| `ATLAS_CONTROLLER_URL` | `http://127.0.0.1:9000` | The Controller, same rules as for the CLI: `http://` with a loopback host and an explicit port, nothing else ([ADR-0006](adr/0006-configuration.md)) |
| `ATLAS_API_TOKEN` | none | The Controller's API token, the same value as in the Controller's environment. Required unless `ATLAS_API_AUTH=disabled` |
| `ATLAS_API_AUTH` | unset | Set to `disabled` only when the Controller itself runs with `ATLAS_API_AUTH=disabled`. Then `ATLAS_API_TOKEN` must not be set. Any other value is an error |
| `ATLAS_DASHBOARD_PASSWORD_HASH` | none | Required. The output of `npm run hash-password` |

**App links.** The dashboard builds each app's URL the same way as the CLI
(ADR-0007), from `ATLAS_BASE_DOMAIN` and the port of `ATLAS_PROXY_ADDR`.

- Routing does not depend on them: the controller's base domain decides
  routing. If the dashboard's values differ from the controller's, the
  links are wrong (the proxy answers `404`), but nothing else changes.
- `<name>_previous` versions get no link, because they are not routed.
- Both variables are validated at startup. A dashboard environment that
  had an invalid value, which earlier versions ignored, now refuses to
  start with a configuration error that names the variable but not its
  value.

The launcher sets `HOSTNAME`, `PORT`, `NODE_ENV=production` and
`NEXT_TELEMETRY_DISABLED=1` itself; do not set them.

`ATLAS_API_TOKEN` gives full control of every Atlas-managed container.
Give the dashboard the token only through a `0600` environment file,
never on a command line or in an inline `Environment=` line.

## Running

Always start the dashboard with the launcher:

```bash
node scripts/start.mjs   # from dashboard/ or from the package directory
```

`npm start` runs the same command. **Never use `next start`:** it binds
every network interface by default and skips the launcher's address
check. The launcher validates `ATLAS_DASHBOARD_ADDR` and then loads the
standalone server bound to that address. The launcher is the check
that enforces the loopback bind, and it refuses to start without
`ATLAS_DASHBOARD_PASSWORD_HASH` and `ATLAS_API_TOKEN` (or
`ATLAS_API_AUTH=disabled`). The server checks the bind address and the
full configuration again at startup as a backstop. That second check
runs after the socket is open, so always start the dashboard through
the launcher, never `node server.js` directly.

A good start prints:

```text
▲ Next.js 16.4.6
- Local:         http://[::1]:3000
- Network:       http://[::1]:3000
✓ Ready in 0ms
```

Both lines show the loopback address; "Network" does not mean a network
bind. A configuration error follows these lines as
`atlas-dashboard: configuration error: …` and the process exits with
status 1.

The dashboard runs as a single process. Sessions are kept in memory, so
a restart signs the operator out.

## Running under systemd

Run the dashboard as its own system user. That user must **not** be in
the `docker` group and must not be the Controller's `atlas` user: the
dashboard only needs the API token, never the Docker socket. The
Controller's unit is described in
[Running under systemd](runtime.md#running-under-systemd).

```bash
# Safe to re-run: skips the user if it exists and never truncates an
# existing dashboard.env.
getent passwd atlas-dashboard >/dev/null ||
  sudo useradd --system --user-group --no-create-home --home-dir /nonexistent \
    --shell /usr/sbin/nologin atlas-dashboard
id -nG atlas-dashboard   # must not list docker
sudo install -d -m 0750 /etc/atlas
sudo test -e /etc/atlas/dashboard.env ||
  sudo install -m 0600 -o atlas-dashboard -g atlas-dashboard /dev/null /etc/atlas/dashboard.env
```

`/etc/atlas/dashboard.env` (mode `0600`, owner `atlas-dashboard`):

```ini
# Loopback only. Omit for [::1]:3000.
ATLAS_DASHBOARD_ADDR=[::1]:3000
# The Controller's address. Omit for http://127.0.0.1:9000.
ATLAS_CONTROLLER_URL=http://127.0.0.1:9000
# The same value as ATLAS_API_TOKEN in /etc/atlas/controller.env.
ATLAS_API_TOKEN=<64 hex characters>
# Output of npm run hash-password. Keep the single quotes: the value
# contains $ characters.
ATLAS_DASHBOARD_PASSWORD_HASH='scrypt$N=131072,r=8,p=1$<salt>$<hash>'
```

To copy the token into the file without printing it (then add the
other lines with an editor, and keep only one `ATLAS_API_TOKEN=` line):

```bash
sudo grep '^ATLAS_API_TOKEN=' /etc/atlas/controller.env |
  sudo tee -a /etc/atlas/dashboard.env >/dev/null
```

`/etc/systemd/system/atlas-dashboard.service`:

```ini
[Unit]
Description=Atlas dashboard
After=network.target atlas-controller.service
Wants=atlas-controller.service

[Service]
Type=simple
User=atlas-dashboard
Group=atlas-dashboard
EnvironmentFile=/etc/atlas/dashboard.env
# The package directory from Packaging layout. Adjust the node path
# (command -v node) to your Node 24 install.
WorkingDirectory=/opt/atlas-dashboard
ExecStart=/usr/bin/node /opt/atlas-dashboard/scripts/start.mjs
Restart=on-failure
RestartSec=5

# Sandboxing. The dashboard writes no files: sessions are in memory
# and every page is rendered on demand.
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
# Loopback traffic only: the browser (via an SSH tunnel) and the
# Controller.
IPAddressAllow=localhost
IPAddressDeny=any
# Each login runs one scrypt (about 128 MiB) at a time.
MemoryMax=512M

[Install]
WantedBy=multi-user.target
```

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now atlas-dashboard
journalctl -u atlas-dashboard -n 20
```

`Wants=` and `After=` only order the start. The dashboard starts even
when the Controller is down and shows the error on its pages.

To upgrade, build the new version, install it into a new, empty
directory as in [Packaging layout](#packaging-layout), point
`WorkingDirectory=` and `ExecStart=` at it, then
`sudo systemctl daemon-reload` and
`sudo systemctl restart atlas-dashboard`. A restart signs the operator
out and has no effect on the Controller, the proxy or running apps. To
roll back, point the unit at the previous directory again.

## Remote access over SSH

The dashboard never listens on a network interface, and there is no TLS.
To use it from another machine, forward a local port over SSH:

```bash
ssh -N -L 3000:[::1]:3000 user@host
```

Then open `http://[::1]:3000` in Chromium or Firefox on your machine.
Another local port works too, for example
`ssh -N -L 13000:[::1]:3000 user@host` and `http://[::1]:13000`.

- The dashboard answers only on its host, `[::1]`, on any port.
  - A page opened as `http://localhost:<port>` or
    `http://127.0.0.1:<port>` shows a link to the right URL (`421`).
  - API requests on other names, and any other host name, are refused
    with `403` (the Host check against DNS rebinding).
- **Forward app ports with an explicit IPv4 bind.** Write
  `ssh -L 127.0.0.1:5000:127.0.0.1:5000 user@host`, never
  `ssh -L 5000:…`. Without a bind address, OpenSSH also listens on your
  machine's `[::1]:5000`. An app page could then send your browser to
  `http://[::1]:5000/`, which is the dashboard's host, so its own
  requests would carry the session cookie (ADR-0012, R1). Forwarding
  the proxy port (8080) is safe either way: requests with
  `Host: [::1]` reach only Nginx's default `404` server.
- Never use `-g`, `GatewayPorts`, `0.0.0.0` or `*` for the local end:
  that exposes the dashboard, in clear text, to your network. Write
  `-L '[::1]:3000:[::1]:3000'` to make the local bind explicit.
- The same rules apply as for the Controller tunnel in
  [Remote management via SSH tunnel](security.md#remote-management-via-ssh-tunnel).

## Browser support

| Browser | Supported | Notes |
|---|---|---|
| Chromium (Chrome, Edge, Brave) | Yes | Tested in CI with Playwright |
| Firefox | Yes | Tested in CI with Playwright |
| Safari and other WebKit browsers | No | See below |

The session cookie is `__Host-atlas_session` with `Secure`. Chromium
and Firefox treat `http://[::1]` (and the other loopback names) as a
secure context and keep the cookie. WebKit drops a `Secure` cookie set over
plain HTTP, even on loopback, so in Safari no session is kept and the
dashboard keeps returning to the login page. This was verified with
Playwright's WebKit; the owner decided to declare Safari unsupported
over plain HTTP (decision O2 in ADR-0012). To check again, run
`E2E_WEBKIT=1 npm run test:e2e` after `npx playwright install webkit`.

## Known limitations (v0.2.1)

- App links come from the dashboard's own `ATLAS_BASE_DOMAIN` and
  `ATLAS_PROXY_ADDR`. Keep them equal to the Controller's, or the links
  point to the wrong place (routing is unaffected).
- No TLS, so Safari is unsupported (see above).
- One operator password; sessions live in memory and end on restart.

## Security notes

- **The token stays on the server.** Only the dashboard process holds
  `ATLAS_API_TOKEN`. It is never sent to the browser. CI builds with a
  canary token and fails if it appears in the build output.
- **Loopback only.** The launcher refuses any non-loopback address, the
  server re-checks it as a backstop, and there is no non-loopback
  option. Remote access is an SSH tunnel.
- **No Docker access.** The service user is not in the `docker` group,
  and the dashboard reaches Docker only through the Controller's API.
  Anyone who controls the dashboard process can still do everything the
  API allows, because it holds the token.
- **Sign-in.** A session ends after 30 minutes idle or 12 hours in
  total, on logout, and on a restart. Open pages refresh themselves
  only while the tab is visible and for 10 minutes after the last click
  or key press, so an unattended tab lets the session expire. After 5 failed logins in a row,
  further logins are delayed, up to 60 seconds (`429` with
  `Retry-After`). The limit is global, because every client comes from
  loopback.
- **Cookie isolation (risk R1).** Browsers send a cookie to every port
  of the host it was set on. Atlas publishes apps only on `127.0.0.1`,
  and the session cookie belongs to `[::1]`. So no app ever receives
  it, not even an app that navigates your browser to `[::1]` on its own
  port: nothing answers there.
  - Remaining risk: another program on your machine that listens on
    `[::1]` or `[::]`, opened in the same browser. Sign out when you are
    done.
  - With a fallback `_` name the isolation is weaker. An app can send
    the browser to that name on its own port and read the cookie there.
- **Logs.** The dashboard writes no request log, only startup
  messages. It never logs request bodies, headers or the token
  (ADR-0012 allows at most `method route status duration` per request).
- **CSRF.** Every state-changing request must come from the dashboard's
  own origin and carry the session's CSRF token.

More detail is in the threat model of
[ADR-0012](adr/0012-web-dashboard.md#security-boundaries-and-threat-model)
and in [security.md](security.md).

## Troubleshooting

| Symptom | Cause and fix |
|---|---|
| `502 {"error":"controller unreachable"}`, or the pages show that the Controller is unreachable | The Controller is not running, or `ATLAS_CONTROLLER_URL` has the wrong port. Check `systemctl status atlas-controller` and its `configuration: listen=…` log line, and compare with `ATLAS_CONTROLLER_URL` |
| `502 {"error":"dashboard is not authorized by the controller"}` | The Controller answered `401`: `ATLAS_API_TOKEN` differs from the Controller's, or the dashboard has `ATLAS_API_AUTH=disabled` while the Controller requires a token. Copy the token again (see above) and restart the dashboard. Signing in again does not help |
| `502 {"error":"controller does not support this operation"}` | The Controller is older than the dashboard. Upgrade the Controller |
| `504` | The Controller did not answer in time. Check the Controller's log |
| A page saying "The Atlas dashboard is served at …" (`421`) | You opened `localhost` or `127.0.0.1`. Follow the link to `http://[::1]:<port>` |
| `403 {"error":"forbidden"}` | The request used a host other than `[::1]` (or your fallback name), or a reverse proxy changed `Host` or `Origin`. Use the SSH tunnel and `http://[::1]:<port>` |
| The correct password is accepted, but the login page appears again | Safari or another WebKit browser (see [Browser support](#browser-support)). Use Chromium or Firefox |
| Signed out unexpectedly | The session expired (30 minutes idle, 12 hours total) or the dashboard restarted |
| `429` on login | Too many failed logins in a row. Wait for the time in `Retry-After` |
| `atlas-dashboard: invalid ATLAS_DASHBOARD_ADDR: …` at startup | The listen host is not loopback, or the port is missing or out of range |
| `atlas-dashboard: configuration error: …` at startup | The message names the variable: a missing or invalid `ATLAS_API_TOKEN`, `ATLAS_CONTROLLER_URL`, `ATLAS_API_AUTH` or `ATLAS_DASHBOARD_PASSWORD_HASH`. For the hash, check that the value in the environment file is in single quotes |
| `atlas-dashboard: standalone server not found; run npm run build first` | No build in the source tree, or in a package `start.mjs` is not at `scripts/start.mjs` below the directory that holds `server.js` (see [Packaging layout](#packaging-layout)) |

## Continuous integration

`.github/workflows/dashboard.yml` runs on pull requests that touch
`dashboard/`, `api/openapi.json` or the workflow, and on pushes to
`main`. It runs, in `dashboard/`: `npm ci`, the OpenAPI types drift
check (`npm run check:api`; it fails when `api/openapi.json` is missing
or the checked-in `src/lib/api/schema.d.ts` differs), lint, typecheck,
unit tests, the build with a canary `ATLAS_API_TOKEN` and a search of
`.next/static` and `.next/standalone` for it, an informational
`npm audit --omit=dev --audit-level=high`, and the Playwright end-to-end
tests in Chromium and Firefox against a fake Controller. On failure it
uploads the Playwright report for 7 days.

A second suite, `tests/e2e-real/` with `playwright.real.config.ts`,
runs the dashboard against the real Controller and Docker in the
`dashboard-e2e` job of `.github/workflows/integration.yml`, through
`scripts/dashboard-e2e-test.sh` on the runner's disposable daemon
(Chromium only; login, deploy, logs, restart, redeploy success and
rollback, manual rollback 404, stop, delete, logout). It is not part of
`npm run test:e2e` and must not be run on a development machine; see
[testing-integration.md](testing-integration.md#dashboard-end-to-end-test).
Locally, only `npx playwright test -c playwright.real.config.ts --list`
is safe.

To run the same checks locally:

```bash
cd dashboard
npm ci
npm run lint && npm run typecheck && npm test
npm run build
npx playwright install chromium firefox   # once
npm run test:e2e
```
