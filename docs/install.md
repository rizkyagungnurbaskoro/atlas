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
- Docker Engine running on the same host. The user who runs
  `atlas init` and the Controller needs access to the Docker socket.
  That access is equivalent to root ([security.md](security.md)).
- For source builds: Go at the version in `go.mod` (`go 1.27.3`) or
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
`SOURCE_DATE_EPOCH` give byte-identical binaries. The script runs only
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

Binaries downloaded from a workflow run artifact arrive in a zip file
without the executable bit. Run `chmod +x` on them after you verify them.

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

1. Pick a fixed directory for `ATLAS_HOME`. `atlas init` writes the
   proxy configuration to `$ATLAS_HOME/.atlas-local/nginx/default.conf`,
   and `atlas-proxy` bind-mounts that file. Running init from another
   directory without `ATLAS_HOME` would use a different file.

   ```bash
   sudo install -d -m 0750 -o atlas -g atlas /var/lib/atlas
   ```

2. Initialize the infrastructure (`atlas-network`, `atlas-proxy`):

   ```bash
   ATLAS_HOME=/var/lib/atlas atlas init
   ```

   Keep `ATLAS_HOME` set the same way for every later `atlas init`.

3. Start the Controller. For a quick test, run `atlas-controller` in a
   terminal. Its first log line is `version: atlas …`, followed by the
   `configuration: …` lines. For a long-running install, run it under
   systemd as described in
   [Running under systemd](runtime.md#running-under-systemd), which
   covers the environment file, the API token and the service user.

4. Check it with `atlas apps list`.

Configuration variables are listed in the README under
[Configuration](../README.md#configuration).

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
4. Run `ATLAS_HOME=/var/lib/atlas atlas init` again. On an existing
   installation it validates `atlas-proxy` and updates its restart
   policy in place, without recreating it. See
   [Upgrading an existing installation](runtime.md#upgrading-an-existing-installation)
   for what changes and what stays unchanged on older installations.
5. Start the Controller again and check that the `version:` line in its
   log shows the new version. Routes reconcile at startup and then every
   30 seconds ([reconciliation.md](reconciliation.md)).

To roll back, repeat the same steps with the previous binaries.

## Uninstall

Removing the binaries does not remove anything in Docker. Atlas never
deletes app containers, `atlas-proxy`, `atlas-network` or volumes on its
own, and uninstalling does not either.

1. Stop and disable the Controller:

   ```bash
   sudo systemctl disable --now atlas-controller
   ```

2. Remove the binaries:

   ```bash
   sudo rm /usr/local/bin/atlas /usr/local/bin/atlas-controller
   ```

3. Optional: remove the Docker resources yourself. Each command is
   destructive. Review what it targets first.

   ```bash
   # What Atlas created:
   docker ps -a --filter label=atlas.managed=true
   docker volume ls --filter label=atlas.managed=true
   docker network ls --filter name=atlas-network
   ```

   - Apps: run `atlas apps stop <name>`, then
     `atlas apps delete <name> --yes`, while the Controller still runs,
     or `docker rm <name>` after you check that its `atlas.managed`
     label is `true`. Deleting an app keeps its volumes.
   - Proxy and network: `docker rm -f atlas-proxy` then
     `docker network rm atlas-network`. All app routing stops.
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
