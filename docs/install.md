# Installing Atlas

Atlas has two binaries:

| Binary | Built from | Role |
|---|---|---|
| `atlas` | `./cmd/atlas` | CLI: `atlas init`, `atlas apps …`, `atlas version` |
| `atlas-controller` | `./cmd/controller` | REST Controller on loopback (`127.0.0.1:9000` by default) |

> **There are no official published Atlas binaries yet.** Publishing
> releases needs the repository owner's approval
> ([ADR-0010](adr/0010-packaging.md)). Build Atlas yourself from source as
> shown below. The `build` workflow keeps binaries only as short-lived
> workflow run artifacts for review. They are not releases.

## Prerequisites

- Linux or macOS on amd64 or arm64.
- Docker Engine **28.0 or newer** running on the same host (CI verifies
  Docker Engine 28.0.4). The user who runs `atlas init` and the
  Controller needs access to the Docker socket. That access is
  equivalent to root ([security.md](security.md)). On Ubuntu, install
  it from Docker's official apt repository
  ([docs.docker.com/engine/install/ubuntu](https://docs.docker.com/engine/install/ubuntu/)):
  the `docker-ce` package creates the `docker` group used below and
  enables `docker.service` at boot, which reboot recovery needs
  ([runtime.md](runtime.md#summary)). The `vm-validation` workflow
  installs it this way and records the version it got.
- Network access to Docker Hub for the first `atlas init`, which pulls
  the pinned proxy image
  `nginx:1.30-alpine@sha256:8eb2b5540eae779603cc3db84b3986a15ecb5308b54303146eee9837c137b51a`.
- For source builds: Go at the version in `go.mod` (`go 1.27.4`) or
  newer, and Git. No C toolchain is needed (`CGO_ENABLED=0`).

## Build from source

Quick build for the current machine:

```bash
go build -o atlas ./cmd/atlas
go build -o atlas-controller ./cmd/controller
```

These binaries report `dev` as their version. Commit and date come from
Go's VCS stamp when it is available, otherwise `unknown`.

Versioned, reproducible cross-build:

```bash
scripts/build.sh
```

It deletes and recreates `dist/`, then writes:

```text
dist/
  darwin_amd64/{atlas,atlas-controller}
  darwin_arm64/{atlas,atlas-controller}
  linux_amd64/{atlas,atlas-controller}
  linux_arm64/{atlas,atlas-controller}
  SHA256SUMS
```

The version is `git describe --tags --always --dirty` (for example
`2ca9af6` or `2ca9af6-dirty` while no tags exist), the commit is
`git rev-parse HEAD`, and the build date is `SOURCE_DATE_EPOCH`, by
default the commit time of `HEAD`. The same commit, Go version and
`SOURCE_DATE_EPOCH` give byte-identical binaries. The script pins
`GOAMD64=v1` and `GOARM64=v8.0` and unsets `GOEXPERIMENT`. Your Go
toolchain and `GOFLAGS` still change the output, so pin them when you
compare builds (CI uses `GOTOOLCHAIN=local` and `GOFLAGS=-mod=readonly`).
The script refuses to run outside the Atlas repository, so it never
deletes another `dist/`. It is not offline: `go build` may download
modules that are not in the module cache yet. The script runs only
`go build` and read-only Git commands. It never touches Docker and never
publishes anything. `dist/` is ignored by Git.

## Verify the checksums

```bash
cd dist
sha256sum --check SHA256SUMS      # Linux
shasum -a 256 -c SHA256SUMS       # macOS
```

Every line must say `OK`. A checksum file that comes from the same place
as the binaries only detects corruption. It does not prove who built
them. Binaries are not signed yet (see ADR-0010).

Workflow run artifacts are unofficial review builds. Only use artifacts
from runs on this repository's own branches, never from pull requests
opened from forks. They arrive in a zip file without the executable bit.
Run `chmod +x` on them after you verify them.

## Install

```bash
sudo install -m 0755 dist/linux_amd64/atlas /usr/local/bin/atlas
sudo install -m 0755 dist/linux_amd64/atlas-controller /usr/local/bin/atlas-controller
atlas version
atlas-controller --version
```

Use the directory that matches your platform (`darwin_arm64` on Apple
silicon, and so on). Both commands print one line, for example
`atlas 2ca9af6 (commit 2ca9af6…, built 2026-11-21T04:57:48Z, go1.27.4 linux/amd64)`,
and exit 0. Neither contacts the Controller or Docker. `atlas --version`
and `atlas-controller -version` do the same.

## First run

1. Create the `atlas` service user (a system account in the `docker`
   group, which is root-equivalent) as shown in
   [Running under systemd](runtime.md#running-under-systemd), and pick a
   fixed directory for `ATLAS_HOME`. `atlas init` writes the
   proxy configuration to `$ATLAS_HOME/.atlas-local/nginx/default.conf`
   (mode `0644`: the hardened proxy reads it without `DAC_OVERRIDE`),
   and `atlas-proxy` bind-mounts that file. Running init from another
   directory without `ATLAS_HOME` would use a different file.

   ```bash
   getent passwd atlas >/dev/null ||
     sudo useradd --system --user-group --home-dir /var/lib/atlas --no-create-home \
       --shell /usr/sbin/nologin atlas
   sudo usermod -aG docker atlas
   sudo install -d -m 0750 -o atlas -g atlas /var/lib/atlas
   ```

2. Initialize the infrastructure (`atlas-network`, `atlas-proxy`). Run
   init as the service user that owns `ATLAS_HOME`. Run as yourself, it
   fails with "permission denied" when it creates `.atlas-local`. The
   `atlas` user needs Docker socket access (see
   [Running under systemd](runtime.md#running-under-systemd)):

   ```bash
   sudo -u atlas env ATLAS_HOME=/var/lib/atlas DOCKER_HOST=unix:///var/run/docker.sock \
     /usr/local/bin/atlas init
   ```

   Use the same user, `ATLAS_HOME` and `DOCKER_HOST` for every later
   `atlas init`. Set `DOCKER_HOST` to the same socket as in
   `/etc/atlas/controller.env`. Without `DOCKER_HOST` (and without
   `DOCKER_CONTEXT`), Atlas runs `docker context show` and
   `docker context inspect` to find the daemon
   (`internal/docker/context.go`). That needs the `docker` CLI, and it
   reads the Docker CLI configuration under `$HOME/.docker`. Depending
   on the sudo policy, `$HOME` may still be the calling user's home, so
   init could pick a different context (for example a rootless or
   Desktop daemon) than the controller. `DOCKER_CONTEXT` takes
   precedence over `DOCKER_HOST`, so do not set it here.

3. Start the Controller. For a quick test, run `atlas-controller` in a
   terminal. Its first log line is `version: atlas …`, followed by the
   `configuration: …` lines. For a long-running install, run it under
   systemd as described in
   [Running under systemd](runtime.md#running-under-systemd), which
   covers the environment file, the API token and the service user.

4. Check it with `atlas apps list`. If the Controller has an API token,
   the CLI needs the same `ATLAS_API_TOKEN`. Load it into your shell from
   the `0600` environment file without printing it:

   ```bash
   export ATLAS_API_TOKEN="$(sudo sed -n 's/^ATLAS_API_TOKEN=//p' /etc/atlas/controller.env)"
   atlas apps list
   ```

   See [security.md](security.md) for how to handle the token.

Configuration variables are listed in the README under
[Configuration](../README.md#configuration).

Apps are served on `127.0.0.1` only. To reach them from other machines,
run your own TLS reverse proxy on the host, as described in
[Serving apps to other machines](runtime.md#serving-apps-to-other-machines-first-release).

## Upgrade

1. Build and verify the new binaries as above.
2. Stop the Controller: `sudo systemctl stop atlas-controller` (the
   unit name used in these examples), or Ctrl-C.
   It shuts down gracefully
   ([Stopping the controller](runtime.md#stopping-the-controller)).
   App containers and `atlas-proxy` keep running and keep serving
   traffic. Only the API is unavailable.
3. Replace the binaries with `sudo install -m 0755 …` as in
   [Install](#install).
4. Run
   `sudo -u atlas env ATLAS_HOME=/var/lib/atlas DOCKER_HOST=unix:///var/run/docker.sock /usr/local/bin/atlas init`
   again. On an existing
   installation it validates `atlas-proxy` and updates its restart
   policy in place, without recreating it. A proxy created before M12
   still validates, and init prints a `Warning:` line that it lacks
   runtime hardening and uses the legacy `nginx:stable-alpine` image;
   adopting both means
   [recreating the proxy](runtime.md#recreating-the-proxy) (owner
   approval needed). Apps adopt the hardening on their next deploy or
   redeploy. See
   [Upgrading an existing installation](runtime.md#upgrading-an-existing-installation)
   for what changes and what stays unchanged on older installations.
5. Start the Controller again and check that the `version:` line in its
   log shows the new version. Routes reconcile at startup and then every
   30 seconds ([reconciliation.md](reconciliation.md)).

To roll back, repeat the same steps with the previous binaries.

## Uninstall

Removing the binaries does not remove anything in Docker. Atlas never
removes volumes, `atlas-proxy`, `atlas-network` or containers it did not
create. It removes its own app containers only as part of an operation:
`atlas apps delete`, a committed redeploy (the previous version), a
rollback (the failed candidate), or a failed or canceled deploy (the
container it just created). Uninstalling removes nothing.

1. Stop and disable the Controller:

   ```bash
   sudo systemctl disable --now atlas-controller
   ```

2. Remove the binaries:

   ```bash
   sudo rm /usr/local/bin/atlas /usr/local/bin/atlas-controller
   ```

3. Optional: remove the Docker resources yourself. Each command is
   destructive. Review what it targets first, and remove only by the
   IDs you checked, never by name alone.

   ```bash
   # What Atlas created:
   docker ps -a --filter label=atlas.managed=true   # apps
   docker ps -a --filter label=atlas.proxy=true     # atlas-proxy
   docker volume ls --filter label=atlas.managed=true
   docker network ls --filter label=atlas.managed=true
   ```

   - Apps: check that the container is an Atlas app. The output must be
     its ID followed by `true`:

     ```bash
     docker inspect <name> --format '{{.Id}} {{index .Config.Labels "atlas.managed"}}'
     docker stop <id>
     docker rm <id>
     ```

     Alternatively, before step 1, while the Controller still runs:
     `atlas apps stop <name>` then `atlas apps delete <name> --yes`.
     Removing an app container keeps its volumes.
   - Proxy: all app routing stops. Check it first, as in
     [Changing the proxy address](runtime.md#changing-the-proxy-address).
     If the output does not end in `true`, stop and do not remove it:

     ```bash
     docker inspect atlas-proxy --format '{{.Id}} {{index .Config.Labels "atlas.proxy"}}'
     docker rm -f <id>   # the ID printed above
     ```

   - Network: remove it after the proxy and all apps are gone. If the
     output does not end in `true`, do not remove it:

     ```bash
     docker network inspect atlas-network --format '{{.Id}} {{index .Labels "atlas.managed"}}'
     docker network rm <id>   # the ID printed above
     ```

   - Volumes hold your applications' data. **Back up every volume before
     you remove it.** Removal cannot be undone:

     ```bash
     docker run --rm -v <volume>:/from:ro -v "$PWD":/backup \
       alpine tar -C /from -czf /backup/<volume>.tar.gz .
     # Check the archive, then, only if you no longer need the data:
     docker volume rm <volume>
     ```

   Never run `docker volume prune` or `docker system prune` for this.
   They also remove volumes and resources that are not Atlas's.
4. Remove `ATLAS_HOME` (for example `/var/lib/atlas`) and
   `/etc/atlas/controller.env`, but only after `atlas-proxy` has been
   removed, because the proxy bind-mounts its configuration from
   `ATLAS_HOME`.
