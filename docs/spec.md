# Deploy spec reference

A deploy spec is the JSON document that `atlas apps deploy --file` and
`atlas apps redeploy --file` send, and the body of `POST /deploy`,
`POST /deploy/stream` and `POST /redeploy/stream`. It is defined by
`DeploySpec` in `internal/docker/spec.go` and checked by
`DeploySpec.Validate` in `internal/docker/validation.go`.

## Document rules

- Exactly one JSON object, at most 1 MiB. The CLI refuses a larger file
  (`deployment file exceeds 1 MiB`) or invalid JSON
  (`deployment file contains invalid JSON`) before it sends anything.
- Unknown fields are rejected. A misspelled field, a value of the wrong
  JSON type (for example a string port, a fractional `memory_mb`, a
  negative or too-large port) or a body over 1 MiB is answered with
  `400 {"error":"invalid JSON request"}`. A second JSON value after
  the object is answered with
  `400 {"error":"request must contain one JSON object"}`.
- Validation stops at the first failing rule, in the order of the table
  below, and answers `400 {"error":"<message>"}` with the message shown.

## Fields

| Field | Type | Required | Rule | Validation message |
|---|---|---|---|---|
| `name` | string | yes | `^[a-z][a-z0-9-]{0,39}$`: 1-40 lowercase letters, digits or hyphens, starting with a letter; not `atlas-proxy` or `atlas-network` | `invalid application name: use 1-40 lowercase letters, numbers, or hyphens; start with a letter` / `invalid application name: <name> is reserved by Atlas` |
| `image` | string | yes | Not empty; no leading or trailing whitespace; no space, tab, CR or LF anywhere | `Docker image cannot be empty` / `Docker image contains invalid whitespace` |
| `host_port` | integer | yes | 1-65535 | `host port must be between 1 and 65535` |
| `container_port` | integer | yes | 1-65535 | `container port must be between 1 and 65535` |
| `memory_mb` | integer | yes | 64-4096 (MiB) | `memory must be between 64 and 4096 MiB` |
| `cpus` | number | yes | 0.1-4.0 | `CPUs must be between 0.1 and 4.0` |
| `env` | object of string to string | no | Keys match `^[A-Za-z_][A-Za-z0-9_]*$`; values must not contain a NUL byte | `invalid environment variable name: "<key>"` / `environment variable "<key>" contains a null byte` |
| `volumes` | array of [volume](#volumes) | no | See below | See below |
| `readiness` | [readiness](#readiness) object | no | See below | See below |

What the fields do:

- **`name`** is the container name and the routed hostname
  `<name>.<base domain>` (`http://<name>.localhost:8080` by default). The
  name `<name>_previous` is used during a redeploy; app names cannot
  contain `_`, so it never clashes with another app.
- **`image`** is used as given. If the image is not present locally it is
  pulled. A missing image fails with `Docker image not found in
  registry`, any other pull failure with `Failed to pull Docker image`.
- **`host_port`** is published on `127.0.0.1:<host_port>` only, in
  addition to the proxy route, so the app is also reachable at
  `http://127.0.0.1:<host_port>`. Pick a port that is free on the host and
  differs from the proxy port (`8080` by default) and the Controller port
  (`9000`); otherwise Docker cannot start the container and the deploy
  fails. The Controller refuses its own listen port and the default
  proxy port `8080` up front with `400` ([api.md](api.md#post-deploy)).
- **`container_port`** is the TCP port the app listens on inside the
  container. The proxy routes to it, and the readiness probe connects to
  it. The app must listen on all interfaces (`0.0.0.0`), not only on
  `127.0.0.1` inside the container.
- **`memory_mb`** and **`cpus`** become the container's memory limit and
  CPU quota.
- **`env`** entries are passed to the container as `KEY=VALUE`. Anyone
  with Docker access can read them with `docker inspect`. Never put
  `ATLAS_API_TOKEN` in `env`.

The container always gets the restart policy `unless-stopped`, rotated
`json-file` logs (`max-size=10m`, `max-file=3`) and the `atlas-network`
bridge network ([runtime.md](runtime.md)). None of these is configurable.

## Volumes

Each entry mounts one Docker named volume.

| Field | Type | Required | Rule | Validation message |
|---|---|---|---|---|
| `name` | string | yes | `^[a-z0-9][a-z0-9_.-]{0,63}$`: 1-64 characters | `invalid volume name: "<name>"` |
| `container_path` | string | yes | Absolute; already clean (`path.Clean` leaves it unchanged, so no trailing `/`, `.` or `..`); not `/`; no space, tab, CR, LF, `\`, `:` or NUL | `volume "<name>" requires an absolute container path` / `invalid container path for volume "<name>"` |
| `read_only` | boolean | no | Default `false` | |

Also rejected:

- Paths that are, or are below, `/proc`, `/sys`, `/dev`, `/run` or
  `/var/run`: `volume "<name>" cannot mount to reserved path "<path>"`.
- Two entries with the same `container_path`:
  `duplicate volume container path: "<path>"`.

Bind mounts (host paths) are not supported.

Ownership ([volumes.md](volumes.md)): a missing volume is created with the
`local` driver and the labels `atlas.managed=true` and
`atlas.app=<name>`. An existing volume is used only if it carries
exactly these labels for this app and uses the `local` driver; any other
volume fails the deploy with `Volume is not owned by this application`
(`409` on `POST /deploy`) before a container is created. Deleting an app
never removes its volumes.

## Readiness

Optional. Configures the read-only check that runs after the container
starts ([runtime.md](runtime.md#application-readiness),
[ADR-0008](adr/0008-readiness.md)).

| Field | Type | Required | Rule | Validation message |
|---|---|---|---|---|
| `path` | string | no | Empty, or `^/[A-Za-z0-9._~!$&'()*+,;=:@%/?-]*$` and at most 256 characters (no spaces, control characters or `#`) | `invalid readiness path: must start with / and use at most 256 URL path or query characters (no spaces, control characters, or #)` |
| `timeout_seconds` | integer | no | 0-120; `0` or omitted selects the default of 30 seconds | `readiness timeout must be between 1 and 120 seconds (0 selects the default)` |

- Without `path`, any HTTP response to `GET /` counts as ready. With
  `path`, the response must be `2xx` or `3xx`. Redirects are not
  followed. A Docker `HEALTHCHECK` that reports `healthy` also counts.
- The app must also be running, without a restart during the check, for
  at least 3 seconds. A timeout below 4 seconds is raised to 4.
- On deploy, a not-ready app is still deployed: the result is reported,
  not enforced. On redeploy, anything other than `ready` rolls back to
  the previous version ([runtime.md](runtime.md#redeploying-and-rolling-back)).
- Start and restart always use the default probe (`/`, any response) with
  a 10 second limit; `readiness` is not stored on the container.

## Examples

Minimal:

```json
{
  "name": "hello",
  "image": "nginx:stable-alpine",
  "host_port": 8081,
  "container_port": 80,
  "memory_mb": 128,
  "cpus": 0.5
}
```

With environment, a named volume and a readiness path:

```json
{
  "name": "web",
  "image": "nginx:stable-alpine",
  "host_port": 8082,
  "container_port": 80,
  "memory_mb": 256,
  "cpus": 0.5,
  "env": {
    "APP_MODE": "demo"
  },
  "volumes": [
    {"name": "web-data", "container_path": "/data"},
    {"name": "web-config", "container_path": "/etc/web", "read_only": true}
  ],
  "readiness": {
    "path": "/",
    "timeout_seconds": 60
  }
}
```

More specs are in [`examples/`](../examples). Some of them are test
fixtures, for example `examples/image-pull-failure.json` is meant to
fail.
