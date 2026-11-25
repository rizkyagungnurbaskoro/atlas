# ADR-0010: Version metadata, a reproducible build script, and build-only CI artifacts

- Status: Proposed
- Date: 2026-11-21
- Deciders: repository owner
- Related: MVP milestone M10; [install.md](../install.md);
  [ADR-0002](0002-reboot-safe-runtime.md) (upgrade via `atlas init`),
  [ADR-0006](0006-configuration.md) (configuration rules)

## Context

Before M10:

- Neither binary reports a version. `atlas` has no `version` command
  (`cmd/atlas/main.go` dispatch), and `cmd/controller/main.go` ignores
  its arguments. An operator cannot tell which build is running or
  confirm that an upgrade took effect.
- There is no build script. The only documented build is
  `go build -o atlas-controller ./cmd/controller`
  ([runtime.md](../runtime.md#running-under-systemd)). Nothing produces
  cross-platform binaries or checksums.
- CI (`ci.yml`, `integration.yml`) tests but does not produce binaries.
- Owner constraints: no publishing (releases, tags, registries, public
  binaries) without approval, no new Go dependencies, and existing
  CLI/REST contracts unchanged.

## Decision drivers

- An operator can identify the exact build of both binaries without
  Docker or the Controller.
- Builds are reproducible and verifiable (checksums).
- No new tools or dependencies, and nothing is published.
- Additive contract changes only.

## Options considered

### Option A: ldflags build info, plain `go build` script, build-only workflow (chosen)

- A stdlib-only package `internal/buildinfo` with `Version`, `Commit`
  and `Date` variables, set with `-ldflags -X`. It falls back to Go's VCS
  stamp (`vcs.revision`, `vcs.time`) and sanitizes every printed value
  (printable ASCII, at most 80 characters).
- `scripts/build.sh` cross-builds four targets with `CGO_ENABLED=0`,
  `-trimpath`, `-buildvcs=false` and `-s -w`, and writes
  `dist/SHA256SUMS`. The date comes from `SOURCE_DATE_EPOCH`, by
  default the commit time, never the clock.
- `.github/workflows/build.yml` (pull_request, workflow_dispatch;
  `contents: read`) runs the script, checks the checksums, the native
  version output and that a second build is identical, and uploads
  `dist/` as a workflow run artifact kept for 7 days.
- Pros: no new tools; the same script runs locally and in CI; easy to
  review; nothing leaves the workflow run.
- Cons: we maintain the target list and checksum step ourselves; no
  archives, signing or changelog.
- Contract impact: additive only (`atlas version`, `atlas --version`,
  `atlas-controller --version` / `-version`, one `version:` startup log
  line).

### Option B: GoReleaser (rejected)

- Pros: archives, checksums, signing hooks and changelogs built in.
- Cons: a new tool in the supply chain. It is built around publishing
  (GitHub Releases, tags, registries), which the owner has not approved.
  Its configuration would be much larger than the problem.
- Contract impact: the same version output, if configured that way.

### Option C: `runtime/debug.ReadBuildInfo` only, no ldflags (rejected)

- Pros: no build flags at all.
- Cons: no human-readable version; the VCS stamp is missing with
  `-buildvcs=false`, outside a Git checkout, or with `go install
  module@version`; reproducibility then depends on the checkout state.
  It is kept as the fallback in Option A.

## Decision

Option A, because it gives versioned, reproducible, verifiable binaries
with the standard Go toolchain and publishes nothing.

Names: the Controller binary is `atlas-controller`, matching the
existing systemd example; the CLI stays `atlas`. The output is
`atlas <version> (commit <commit>, built <date>, <go version> <os>/<arch>)`
for both binaries. `GET /version` is not added (REST contract surface;
see follow-ups).

## Consequences

- Positive: `atlas version` and the Controller's `version:` log line
  identify a build, so an upgrade can be confirmed. Anyone can rebuild
  a commit and compare `SHA256SUMS`.
- Negative / accepted risks:
  - Plain `go build` binaries report `dev`.
  - Without tags, `git describe` gives a short commit hash, not a
    semantic version.
  - PR builds describe the GitHub merge commit, not the PR head.
  - Workflow artifacts are zip files without the executable bit.
  - `SHA256SUMS` proves integrity, not origin (no signing).
- Operational impact: the upgrade procedure is in
  [install.md](../install.md#upgrade). It stops the Controller,
  replaces the binaries, re-runs `atlas init` and starts the Controller.
  Containers keep running throughout.
- Follow-up debt: see "Owner decisions pending".

## Failure modes

| Failure | Detection | Recovery |
|---|---|---|
| Hostile or malformed ldflags value (control characters, newline, overlong) | `buildinfo` prints `invalid` for that field; `build.sh` refuses unsafe values (exit 2) | fix the build input |
| No Git / no tags / shallow clone | version `dev` or a short hash; commit or date `unknown` | build from a full clone; workflow uses `fetch-depth: 0` |
| `SOURCE_DATE_EPOCH` not an integer | `build.sh` exits 2 before building | set a valid epoch or unset it |
| Toolchain differs between builds | `SHA256SUMS` differ | pin Go (`go.mod` + `GOTOOLCHAIN=local`, as in CI) |
| Controller started with `--version` by mistake | prints and exits 0 before config or Docker access | start without the flag |
| Upgrade with a broken binary | Controller fails at startup; apps keep running | reinstall the previous binaries |

## Verification / acceptance

- `internal/buildinfo`: table tests for the ldflags/VCS precedence,
  defaults and sanitizing.
- `cmd/atlas`: `isVersionCommand` table test; `printVersion` prints
  `buildinfo.String()` even with an invalid `ATLAS_CONTROLLER_URL` and
  token.
- `cmd/controller`: `handleVersionFlag` table test (only a first
  argument of `--version` or `-version` prints and stops; other
  arguments are still ignored).
- `scripts/build.sh` run twice gives identical `SHA256SUMS`; the
  `build` workflow checks this, `sha256sum --check`, and the native
  binaries' version output with `DOCKER_HOST` set to a nonexistent
  socket.

## Rollback plan

Revert the M10 change set. No runtime state, labels, routes, containers
or volumes depend on it.

## Owner decisions pending

1. **Publishing official releases and binaries:** blocked; needs
   explicit owner approval (tags, GitHub Releases, where to host and the
   version scheme).
2. **Signing and provenance** (for example Sigstore or SLSA build
   provenance attestations): follow-up, after decision 1.
3. **Container image for the Controller:** follow-up. It needs a design
   for Docker socket access and a 90s stop timeout
   ([runtime.md](../runtime.md#stopping-the-controller)).
4. **Binary name `atlas-controller`:** confirm (the source directory is
   `cmd/controller`, and existing local builds are named `controller`).
5. **`GET /version` endpoint:** possible additive follow-up, so the CLI
   can show the Controller's version.

## Amendment (M12, 2026-11): pinned proxy image

Context: `atlas-proxy` used the floating tag `nginx:stable-alpine`, so
two installs (or one install before and after a pull) could run
different Nginx and busybox builds, and an upstream change could alter
the readiness probe (`nc`, ADR-0008) or Nginx behaviour without any
Atlas change.

Decision:

- `atlasProxyImage` (`internal/docker/proxy_validate.go`) is
  `nginx:1.30-alpine@sha256:8eb2b5540eae779603cc3db84b3986a15ecb5308b54303146eee9837c137b51a`:
  the tag documents the version, the multi-arch index digest decides
  what is pulled and run (Docker ignores the tag when a digest is
  present). As of 2026-11-23 both `nginx:stable-alpine` and
  `nginx:1.30-alpine` pointed to this digest on Docker Hub. Image
  inspection and pulls by this reference use the digest, so the cache
  lookup in `ensureImage` works unchanged.
- **Legacy acceptance.** Validation also accepts an existing proxy
  created with an image in `legacyAtlasProxyImages` (today only
  `nginx:stable-alpine`), so an
  upgrade never breaks a running proxy. `atlas init` prints a warning;
  adopting the pin means recreating the proxy
  ([runtime.md](../runtime.md#recreating-the-proxy)). Any other image is
  still refused.
- `scripts/integration-test.sh` and `scripts/e2e-test.sh` use the same
  string (`IMAGE`); `TestProxyImagePinMatchesScripts` fails when they
  differ or when the constant is not `nginx:<version>-alpine@sha256:<64 hex>`.
  The integration workflow records `nginx -v` of the pinned image.

Update procedure:

1. Pick the new tag and read its multi-arch index digest from the
   registry (for example `docker buildx imagetools inspect nginx:<tag>`;
   use the index digest, not a per-platform manifest digest).
2. In **one** pull request, change the tag and digest together in
   `atlasProxyImage` and in both scripts (and the version mentioned in
   this amendment and in `docs/runtime.md`).
3. Merge only after the CI `integration` workflow (isolated + shared
   tiers, including the hardening and readiness tests) and the
   end-to-end test pass with the new digest.
4. Append the previous pin to `legacyAtlasProxyImages`, so existing
   proxies keep validating (with the `atlas init` warning) until their
   operators recreate them. Recreating is a documented manual step that
   needs owner approval; Atlas never does it automatically.

Consequences: reproducible proxy behaviour and reviewable image updates;
security fixes in Nginx/Alpine now require a deliberate pin bump instead
of arriving with the next pull.
