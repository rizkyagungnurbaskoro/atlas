# Atlas security audit (MVP release)

Audited commit: `ee40f70` (the M1–M11 stack). Fixes are on
`mvp/m12-release-hardening` (draft PR #19). Sources:

- the `go-engineer` audit (controller, CLI, Go code paths);
- the `platform-engineer` audit (Docker, Nginx, CI, packaging);
- the `architect` audit (trust model);
- the lead engineer's own checks, including `govulncheck`.

Every finding was read against the source. The independent `reviewer`
pass on the fixes is recorded in
[release-readiness.md](release-readiness.md#independent-review).

## Trust model (unchanged by M12)

- **Single host, single operator.** The controller listens on loopback
  only (re-checked before the server starts, `cmd/controller/security.go`).
  App ports and the proxy are published on `127.0.0.1` only.
- **Docker access is root-equivalent.** Whoever runs `atlas init` or the
  controller (docker group) is effectively root on the host. Atlas never
  mounts the Docker socket into a container.
- **The API is local-only.** Checks run in this order:
  1. `Host` allowlist;
  2. browser refusal (`Origin`, `Sec-Fetch-Site`);
  3. JSON `Content-Type`;
  4. bearer token, compared in constant time over SHA-256 digests.

  Bodies are capped at 1 MiB, and `ReadHeaderTimeout` is 5s.
- **Apps are owner-supplied images.** They are not trusted to be
  well-behaved, so M12 confines them at runtime.

## Findings and resolutions

Severity: P0 blocks release (security or data loss), P1 must be fixed
before anyone other than the owner runs it, P2 should be fixed or
documented, P3 is minor.

| ID | Sev | Finding | Exploitability and scope | Resolution (M12 unless noted) | Tests |
|---|---|---|---|---|---|
| S-1 | P1 | API auth failed open: with no token set, the controller ran unauthenticated and only logged a warning | Any local user or process, a container on Docker Desktop (via `host.docker.internal`), or a `--network host` container gets full control of the controller. That includes deploying an image over another app's named volumes. Browsers are blocked by the Host and Origin checks | The controller exits 1 without `ATLAS_API_TOKEN` unless `ATLAS_API_AUTH=disabled`. A token together with `disabled` is an error. The error message is actionable and never echoes values. ADR-0006 amended | `TestLoadAuthConfig` (table), `TestRunRefusesMissingTokenBeforeDocker`; the binary was checked by hand (exit 1, Docker never contacted) |
| S-2 | P1 | App containers ran with Docker's default capabilities (including `NET_RAW`), with no `no-new-privileges` and no PID limit | A hostile image can spoof ARP on the shared bridge to intercept proxy-to-app HTTP, escalate through setuid binaries, or fork-bomb the host | `CapDrop ALL`, then add back `CHOWN DAC_OVERRIDE FOWNER FSETID KILL NET_BIND_SERVICE SETGID SETUID`; `no-new-privileges:true`; `PidsLimit` 1024; `MemorySwap` = `Memory`; `Privileged=false`. Applies to deploys and redeploy candidates. No per-app opt-out | `TestDeployCreateBodyHasRuntimeHardening`, `TestRedeployCandidateHasRuntimeHardening`; integration: `TestAppContainerHardeningIntegration`, `TestAppHardeningCompatibilityIntegration` (redis); e2e `NoNewPrivs` assertion |
| S-3 | P1 | `atlas-proxy` was not hardened and had no memory limit | It is the HTTP parser on the network shared with every app | New proxies: `CapDrop ALL`, then add back `CHOWN SETGID SETUID NET_BIND_SERVICE KILL`; `no-new-privileges`; `PidsLimit` 512; 256 MiB. Existing proxies still validate, and `atlas init` warns. `default.conf` must be world-readable (refused before create) | `TestCreateProxyBodyHasRuntimeHardening`, `TestValidateLegacyUnhardenedProxyWarns`, `TestCreateProxyRefusesUnreadableConfig`; integration: `TestProxyHardeningIntegration` |
| S-4 | P1 | The proxy image `nginx:stable-alpine` was a mutable tag, fetched cache-first. Readiness and route activation depend on its busybox `nc`/`sh` | Different hosts run different builds, upstream drift can silently break readiness, and the tag is a supply-chain exposure | Pinned to `nginx:1.30-alpine@sha256:8eb2b554…` (multi-arch index; the digest CI pulled on 2026-11-25). The legacy tag is still accepted with a warning. The update procedure is in ADR-0010 | `TestProxyImagePinMatchesScripts`, `TestValidateProxyRefusesOtherImage`; CI records `nginx -v` |
| S-5 | P1 | No dependency vulnerability scan. GO-2026-6974 (reachable via `logs.go` and `proxy_apply.go`) and GO-2026-6975 in OpenTelemetry v1.35.0 | Low practical impact (Atlas exports no telemetry), but unscanned dependencies are a release blocker | `govulncheck@v1.9.0` CI step; OpenTelemetry raised to v1.47.0 | Local: `No vulnerabilities found.`; the CI step |
| S-6 | P2 | Lifecycle calls by container ID or ID prefix skipped the per-app lock | A delete by ID could race a redeploy's rename and remove the version kept for rollback | IDs are resolved to their app, which is locked before the call | `TestLifecycleByIDTakesAppLock`, `TestLifecycleByIDActsOnResolvedID` |
| S-7 | P2 | `start <app>_previous` could run two versions on the same volumes | Two writers on one database volume (data integrity) | Refused with 409 in both directions. ADR-0009 I1 amended | `TestStartRefusesSecondRunningVersion` (18 cases) |
| S-8 | P2 | `host_port` could claim the controller or proxy port | It blocks the controller after a reboot. With `userland-proxy: false` it might capture the CLI's token (not verified) | 400 for the controller's listen port and 8080. 8080 is hard-coded: the controller does not read `ATLAS_PROXY_ADDR`, so a custom proxy port is not reserved (R-19) | `TestDeployRejectsReservedHostPorts` |
| S-9 | P2 | No isolation between apps: one flat bridge, and egress to cloud metadata is open | Apps can reach each other on any port, and on cloud VMs they can reach 169.254.169.254 | **Documented residual risk** with a `DOCKER-USER` example (`runtime.md`). Real isolation (a network per app) needs an ADR | — |
| S-10 | P2 | No disk quotas | One app can fill `/var/lib/docker` and stop every app | **Documented residual risk** | — |
| S-11 | P2 | Docker before 28.0 lets machines on the LAN route directly to container IPs (from Docker release notes, not verified here) | Bypasses the loopback-only publishing | **Documented:** Docker Engine 28.0 minimum (CI runs 28.0.4) | — |
| S-12 | P3 | `GET /apps/{id}` did not reject `/` or `..` | A read-only request to another Engine endpoint; ended in 500 | Rejected like the other `{id}` routes | `TestLifecycleRejectsSlashInReference` |
| S-13 | P3 | Request paths were logged unquoted (`%0A` could forge log lines). The first fix missed manager errors that embedded the raw reference (reviewer F3) | Misleading logs | `%q` with truncation in handlers; manager errors quote caller-supplied references | `TestLifecycleLogQuotesReference`, `TestLifecycleLogQuotesManagerError`, `TestNotFoundErrorsQuoteTheReference` (real manager, fake engine) |
| S-20 | P2 | A hex-only app name that matches no container fell back to a Docker ID-prefix match, so stop/start/restart/delete/inspect/logs could act on another app (reviewer F1; predates M12) | Wrong app stopped or deleted (volumes kept); 1–3 character names collide easily | Names under 12 hex characters resolve only to `<name>`/`<name>_previous`, otherwise 404. 12+ characters stay ID prefixes (Docker short-ID length), by design: a deliberately chosen 12+ character hex-only app name could still match another container ID prefix after its own container is gone (probability about N/16^12) | `TestHexAppNameNeverResolvesToAnotherApp` (24 cases; 19 fail on the old code), `TestHexReferencesThatStillResolve` |
| S-21 | P3 | CLI printed list, inspect and logs-header fields raw (reviewer F4) | Terminal escapes from a hostile listener | `terminalSafe` on those fields; log content passed through by design | `TestListAppsEscapesControllerText`, `TestInspectAppEscapesControllerText`, `TestGetAppLogsEscapesHeaderButNotContent` |
| S-14 | P3 | The CLI followed redirects, and printed server text raw (terminal escapes) | Only matters against a hostile listener squatting the port | Controller requests never follow redirects (the `atlas init` proxy readiness probe still does; it sends no token); control characters escaped | `TestCLIDoesNotFollowRedirects`, `TestTerminalSafe`, stream tests |
| S-15 | P3 | App names `atlas-proxy`/`atlas-network` were allowed | Could block `atlas init` | Reserved | `TestDeploySpecReservedNames` |
| S-16 | P3 | Integration job relied only on the runner label | A self-hosted runner could be reconfigured | `RUNNER_ENVIRONMENT=github-hosted` guard as the first step | CI |
| S-17 | P3 | Loopback port squatting: with the controller down, another local user can bind 127.0.0.1:9000 and collect the CLI's token | Needs a second local user | **Backlog:** a 0600 Unix socket for the API. Documented: single-operator hosts only | — |
| S-18 | P3 | Server has no `ReadTimeout`/body deadline | Slow-body connections from local clients | **Backlog** (less relevant now that auth fails closed) | — |
| S-19 | P3 | Release checksums are unsigned; no provenance | Integrity only, not origin | **Owner decision** (publishing and signing are blocked in ADR-0010) | — |

No P0 finding was raised by any agent or the lead.

## Compatibility consequences of M12

- A controller started without a token exits 1. No release has been
  published, so no installs need migrating.
- A new or redeployed app that needs raw sockets (`ping`, `tcpdump`),
  `chroot`, `mknod`, `setcap`, setuid binaries under a non-root user, or
  more than 1024 tasks fails to start. Running apps keep their old
  settings until their next redeploy. A failed redeploy rolls back to
  the old container.
- `host_port` 8080 or the controller's port, and the app names
  `atlas-proxy`/`atlas-network`, are rejected with 400.
- Existing proxies keep working. Adopting the pin and the hardening
  needs the documented manual recreate (runtime.md, "Recreating the
  proxy"), which is the owner's decision.

## Not verified

- On a real daemon, the effect of the hardening on images other than
  nginx and redis.
- The `userland-proxy: false` token-capture scenario (S-8) and the
  pre-28.0 LAN routing (S-11). Both come from reasoning and Docker
  release notes.
- Whether containers on Docker Desktop can reach the controller through
  `host.docker.internal` (S-1). Docker was deliberately not run on the
  owner's development machine.
