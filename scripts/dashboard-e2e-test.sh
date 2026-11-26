#!/usr/bin/env bash
# Dashboard end-to-end test against a DISPOSABLE daemon: the real
# atlas-controller, real Docker, the built dashboard and Playwright
# (Chromium) driving it (milestone D3).
#
# Usage: scripts/dashboard-e2e-test.sh
#
# Required: ATLAS_TEST_DOCKER_HOST=unix://... naming a daemon whose
# engine labels include exactly atlas.test.disposable=true (the same
# contract and guard as scripts/e2e-test.sh; Docker Desktop is always
# refused). Optional: ATLAS_TEST_TMP_ROOT (default $RUNNER_TEMP, else
# $TMPDIR, else /tmp). NEVER run this against a development daemon. See
# docs/testing-integration.md, "Dashboard end-to-end test".
#
# Prerequisites: dashboard/node_modules (npm ci) and the Playwright
# Chromium browser (npx playwright install --with-deps chromium).
#
# Flow: go build the CLI and the controller from the tree, npm run build
# the dashboard, atlas init with a private ATLAS_HOME, start
# atlas-controller on 127.0.0.1:9000 with a token generated into a 0600
# file, start the dashboard with scripts/start.mjs on its defaults
# ([::1]:3000, host [::1]) with a per-run password hashed by
# npm run hash-password from stdin, then run
# dashboard/playwright.real.config.ts (tests/e2e-real/).
#
# The daemon must start without atlas-proxy, atlas-network or any
# atlas.managed/atlas.proxy resource, and 127.0.0.1:8080,
# 127.0.0.1:9000 and [::1]:3000 must be free. On exit everything this
# script created (recorded by ID, absent from the pre-run snapshot,
# labels re-checked) is removed, after the daemon ID and marker are
# re-verified; anything else new is a leak (exit 4).
#
# Exit codes: 0 ok, 1 a test failed, 2 usage or prerequisite, 3 daemon
# refused or unreachable, 4 daemon not clean or leaked resources, 130
# SIGINT, 143 SIGTERM. A leak (4) takes precedence.
#
# The API token and the dashboard password are never printed or put on
# a command line. The Playwright process never sees the token.
set -euo pipefail
export LC_ALL=C
exec 8>&1 9>&2

readonly MARKER='atlas.test.disposable=true'
# Same pinned image as scripts/e2e-test.sh (internal/docker atlasProxyImage).
readonly IMAGE='nginx:1.30-alpine@sha256:8eb2b5540eae779603cc3db84b3986a15ecb5308b54303146eee9837c137b51a'
readonly PROXY_NAME='atlas-proxy'
readonly NETWORK_NAME='atlas-network'
readonly PROXY_PORT='8080'      # appaddr.DefaultProxyAddr
readonly CONTROLLER_PORT='9000' # controladdr.DefaultAddr
readonly DASHBOARD_PORT='3000'  # scripts/start.mjs default [::1]:3000
readonly DASHBOARD_URL="http://[::1]:$DASHBOARD_PORT"
readonly DOCKER_TIMEOUT=60
readonly KILL_GRACE=10
readonly SHUTDOWN_WAIT=90
readonly PLAYWRIGHT_TIMEOUT=600 # the job's runtime budget for the suite

log() { printf 'atlas-dashboard-e2e: %s\n' "$*"; }
step() { printf '\natlas-dashboard-e2e: ==== %s ====\n' "$*"; }
die() {
	local code=$1
	shift
	printf 'atlas-dashboard-e2e: %s\n' "$*" >&2
	exit "$code"
}
fail() { die 1 "FAIL: $*"; }

# Global state read by the EXIT trap.
CHILD_PID=''  # bounded child currently running
CTRL_PID=''   # background atlas-controller
DASH_PID=''   # background dashboard (node scripts/start.mjs)
STATE=''      # private state dir (empty DOCKER_CONFIG, logs, token file)
RUN_DIR=''    # daemon-visible dir holding ATLAS_HOME
DAEMON_ID=''  # set once the identity guard passed
SNAPSHOT=0    # 1 once the pre-run snapshot exists
APP=''        # application name (random)
PROXY_ID=''   # atlas-proxy container ID created by this run's atlas init
CTRL_LOG=''
DASH_LOG=''
CURRENT_STEP='startup'

kill_tree() {
	local c sig="${2:-TERM}"
	if command -v pgrep >/dev/null 2>&1; then
		for c in $(pgrep -P "$1" 2>/dev/null || true); do kill_tree "$c" "$sig"; done
	fi
	kill -"$sig" "$1" 2>/dev/null || true
}

# with_timeout SECS CMD...: SIGTERM after SECS, then SIGKILL (to the
# whole tree) after KILL_GRACE more seconds. Returns 124 on timeout.
with_timeout() {
	local secs=$1 pid rc=0
	shift
	"$@" &
	pid=$!
	CHILD_PID=$pid
	(
		i=0
		while [ "$i" -lt "$secs" ]; do
			sleep 1
			kill -0 "$pid" 2>/dev/null || exit 0
			i=$((i + 1))
		done
		echo "atlas-dashboard-e2e: timed out after ${secs}s: $*" >&2
		kill_tree "$pid" TERM
		i=0
		while [ "$i" -lt "$KILL_GRACE" ]; do
			sleep 1
			kill -0 "$pid" 2>/dev/null || exit 0
			i=$((i + 1))
		done
		echo "atlas-dashboard-e2e: still running ${KILL_GRACE}s after SIGTERM; sending SIGKILL: $*" >&2
		kill_tree "$pid" KILL
	) </dev/null >/dev/null &
	wait "$pid" || rc=$?
	CHILD_PID=''
	case $rc in 137 | 143) rc=124 ;; esac
	return "$rc"
}

# dk: every docker call is pinned with --host and bounded.
dk() { with_timeout "$DOCKER_TIMEOUT" docker --host "$ATLAS_TEST_DOCKER_HOST" "$@"; }

# ---- 0. Arguments -----------------------------------------------------------
[ "$#" -eq 0 ] || die 2 "usage: $0 (no arguments)"

# ---- 1. Prerequisites, before any docker call -------------------------------
host=${ATLAS_TEST_DOCKER_HOST:-}
[ -n "$host" ] || die 2 "ATLAS_TEST_DOCKER_HOST is not set; point it at a disposable daemon (unix://...), see docs/testing-integration.md"
case $host in
unix:///*) ;;
*) die 2 "ATLAS_TEST_DOCKER_HOST=$host must be a unix:// socket path; refusing tcp/ssh/npipe endpoints" ;;
esac
for tool in go docker curl openssl node npm npx; do
	command -v "$tool" >/dev/null 2>&1 || die 2 "$tool not found in PATH"
done

REPO_ROOT=$(cd "$(dirname "$0")/.." && pwd -P) || die 2 "cannot resolve repository root"
cd "$REPO_ROOT"
[ -f go.mod ] && [ -f dashboard/playwright.real.config.ts ] || die 2 "cannot find go.mod and dashboard/playwright.real.config.ts in $REPO_ROOT"

# ---- 2. Environment isolation -----------------------------------------------
ORIG_TMP=${TMPDIR:-/tmp}
TMP_ROOT=${ATLAS_TEST_TMP_ROOT:-${RUNNER_TEMP:-$ORIG_TMP}}
unset DOCKER_CONTEXT DOCKER_TLS_VERIFY DOCKER_CERT_PATH
unset ATLAS_INTEGRATION_TEST ATLAS_INTEGRATION_SHARED ATLAS_PROXY_CONFIG ATLAS_HOME ATLAS_TEST_DAEMON_ID
# Defaults only: never inherit a caller's addresses, base domain, token
# or dashboard settings.
unset ATLAS_BASE_DOMAIN ATLAS_PROXY_ADDR ATLAS_CONTROLLER_ADDR ATLAS_CONTROLLER_URL ATLAS_API_TOKEN ATLAS_API_AUTH
unset ATLAS_DASHBOARD_ADDR ATLAS_DASHBOARD_HOST ATLAS_DASHBOARD_PASSWORD_HASH
unset ATLAS_E2E_PASSWORD ATLAS_E2E_APP ATLAS_E2E_APP_PORT ATLAS_E2E_IMAGE ATLAS_E2E_DASHBOARD_URL
export ATLAS_TEST_DOCKER_HOST=$host DOCKER_HOST=$host
export NEXT_TELEMETRY_DISABLED=1
# mktemp -d creates STATE with mode 0700; the token file lives there.
STATE=$(mktemp -d "${ORIG_TMP%/}/atlas-dashboard-e2e-state.XXXXXX") || die 2 "cannot create state dir under $ORIG_TMP"
export DOCKER_CONFIG=$STATE/docker-config
mkdir -p "$DOCKER_CONFIG"
CTRL_LOG=$STATE/controller.log
DASH_LOG=$STATE/dashboard.log

# ---- Exit handling (defined before the first docker call) -------------------
stop_child() {
	local i=0
	[ -n "$CHILD_PID" ] || return 0
	kill_tree "$CHILD_PID"
	while kill -0 "$CHILD_PID" 2>/dev/null && [ "$i" -lt 10 ]; do
		sleep 1
		i=$((i + 1))
	done
	kill_tree "$CHILD_PID" KILL
	wait "$CHILD_PID" 2>/dev/null
	CHILD_PID=''
}

# stop_bg_process PID WAIT NAME: SIGTERM, wait up to WAIT, then SIGKILL.
stop_bg_process() {
	local pid=$1 secs=$2 name=$3 i=0
	[ -n "$pid" ] || return 0
	log "stopping $name (pid $pid)"
	kill -TERM "$pid" 2>/dev/null || true
	while kill -0 "$pid" 2>/dev/null && [ "$i" -lt "$secs" ]; do
		sleep 1
		i=$((i + 1))
	done
	if kill -0 "$pid" 2>/dev/null; then
		log "WARNING: $name did not exit within ${secs}s; sending SIGKILL"
		kill_tree "$pid" KILL
	fi
	wait "$pid" 2>/dev/null
}

dump_diagnostics() {
	log "--- diagnostics (read-only), failed step: $CURRENT_STEP ---"
	if [ -f "$CTRL_LOG" ]; then
		log "--- tail of atlas-controller log ---"
		tail -n 150 "$CTRL_LOG"
	fi
	if [ -f "$DASH_LOG" ]; then
		log "--- tail of dashboard log ---"
		tail -n 100 "$DASH_LOG"
	fi
	log "--- docker ps -a --filter label=atlas.managed=true ---"
	dk ps -a --filter label=atlas.managed=true || true
	log "--- docker volume ls --filter label=atlas.managed=true ---"
	dk volume ls --filter label=atlas.managed=true || true
	log "--- docker logs --tail 50 $PROXY_NAME ---"
	dk logs --tail 50 "$PROXY_NAME" 2>&1 || true
}

snapshot() { # FILE; returns non-zero if any listing fails
	{ dk ps -aq --no-trunc | sed 's/^/container /' &&
		dk network ls -q --no-trunc | sed 's/^/network /' &&
		dk volume ls -q | sed 's/^/volume /'; } >"$1.raw" || return 1
	sort -u "$1.raw" >"$1"
}

# new_since_snapshot KIND ID: true when ID was not present before the run.
new_since_snapshot() { ! grep -Fxq "$1 $2" "$STATE/before.txt"; }

# remove_created: remove ONLY resources this run created: looked up by
# exact name, absent from the pre-run snapshot, labels re-checked, and
# removed by ID. The deployed app has no volumes; any volume that
# appears is reported by leak_check, never removed by a filter.
remove_created() {
	local labels ref id lbl
	labels=$(dk info --format '{{.ID}}{{range .Labels}}
{{.}}{{end}}' 2>/dev/null)
	if [ "$(printf '%s\n' "$labels" | sed -n 1p)" != "$DAEMON_ID" ] ||
		! printf '%s\n' "$labels" | grep -Fxq "$MARKER"; then
		log "refusing cleanup: daemon ID/marker changed; nothing removed"
		return
	fi
	if [ -n "$APP" ]; then
		for ref in "$APP" "${APP}_previous"; do
			id=$(dk container inspect --format '{{.Id}}' "$ref" 2>/dev/null) || continue
			lbl=$(dk container inspect --format '{{index .Config.Labels "atlas.managed"}} {{index .Config.Labels "atlas.app"}}' "$id" 2>/dev/null) || lbl=''
			if [ "$lbl" != "true $APP" ] || ! new_since_snapshot container "$id"; then
				log "skip container $ref ($id): not created by this run"
			elif dk rm -f "$id" >/dev/null; then
				log "removed container $ref ($id)"
			else
				log "WARNING: failed to remove container $id"
			fi
		done
	fi
	id=$(dk container inspect --format '{{.Id}}' "$PROXY_NAME" 2>/dev/null) || id=''
	if [ -n "$id" ]; then
		if [ -n "$PROXY_ID" ] && [ "$id" != "$PROXY_ID" ]; then
			log "skip $PROXY_NAME ($id): not the container this run's atlas init created ($PROXY_ID)"
		elif [ "$(dk container inspect --format '{{index .Config.Labels "atlas.proxy"}}' "$id" 2>/dev/null)" != true ] ||
			! new_since_snapshot container "$id"; then
			log "skip $PROXY_NAME ($id): not created by this run"
		elif dk rm -f "$id" >/dev/null; then
			log "removed $PROXY_NAME ($id)"
		else
			log "WARNING: failed to remove $PROXY_NAME ($id)"
		fi
	fi
	id=$(dk network inspect --format '{{.Id}}' "$NETWORK_NAME" 2>/dev/null) || id=''
	if [ -n "$id" ]; then
		if [ "$(dk network inspect --format '{{index .Labels "atlas.managed"}}' "$id" 2>/dev/null)" != true ] ||
			! new_since_snapshot network "$id"; then
			log "skip $NETWORK_NAME ($id): not created by this run"
		elif dk network rm "$id" >/dev/null; then
			log "removed $NETWORK_NAME ($id)"
		else
			log "WARNING: failed to remove $NETWORK_NAME ($id)"
		fi
	fi
}

leak_check() {
	local leaks
	snapshot "$STATE/after.txt" || { log "WARNING: post-run snapshot failed; leak check skipped"; return 0; }
	leaks=$(comm -13 "$STATE/before.txt" "$STATE/after.txt" || true)
	[ -z "$leaks" ] && return 0
	printf 'LEAKED resources (not removed):\n%s\n' "$leaks"
	return 1
}

# shellcheck disable=SC2317 # invoked only via the EXIT trap
cleanup() {
	local rc=$?
	set +e
	trap - EXIT INT TERM
	exec 1>&8 2>&9
	stop_child
	if [ -n "$DAEMON_ID" ] && [ "$rc" -ne 0 ]; then
		dump_diagnostics
	fi
	# The dashboard first: closing its streams lets a live controller
	# roll back an in-flight redeploy before it shuts down.
	stop_bg_process "$DASH_PID" 15 dashboard
	DASH_PID=''
	stop_bg_process "$CTRL_PID" "$SHUTDOWN_WAIT" atlas-controller
	CTRL_PID=''
	if [ -n "$DAEMON_ID" ] && [ "$SNAPSHOT" -eq 1 ]; then
		remove_created
		if ! leak_check; then
			rc=4
		fi
	fi
	if [ -n "$DAEMON_ID" ]; then
		printf '\n==== atlas dashboard end-to-end summary ====\n'
		printf 'daemon:   %s\napp:      %s\n' "$DAEMON_ID" "${APP:-<none>}"
		if [ "$rc" -eq 0 ]; then
			printf 'result:   PASS\n'
		else
			printf 'result:   FAIL (exit %s, step: %s)\n' "$rc" "$CURRENT_STEP"
		fi
	fi
	case $RUN_DIR in */atlas-dashboard-e2e.*) rm -rf "$RUN_DIR" ;; esac
	case $STATE in */atlas-dashboard-e2e-state.*) rm -rf "$STATE" ;; esac
	exit "$rc"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

# ---- 3. Daemon identity guard (one read-only `docker info`) -----------------
info=$(dk info --format '{{.ID}}
{{.Name}}
{{.ServerVersion}}
{{.OperatingSystem}}{{range .Labels}}
{{.}}{{end}}' 2>"$STATE/info.err") || die 3 "refusing: cannot reach daemon at $host: $(cat "$STATE/info.err")"
id=$(printf '%s\n' "$info" | sed -n 1p)
name=$(printf '%s\n' "$info" | sed -n 2p)
os=$(printf '%s\n' "$info" | sed -n 4p)
log "daemon: id=$id name=$name version=$(printf '%s\n' "$info" | sed -n 3p) os=$os host=$host"
[ -n "$id" ] || die 3 "refusing: daemon reported an empty ID"
if [ "$name" = docker-desktop ] || [ "$os" = 'Docker Desktop' ]; then
	die 3 "refusing: $name ($os) is Docker Desktop; end-to-end tests never run against it"
fi
printf '%s\n' "$info" | sed '1,4d' | grep -Fxq "$MARKER" ||
	die 3 "refusing: daemon $name ($id) lacks engine label $MARKER"
DAEMON_ID=$id

# ---- 4. Preflight: clean namespace, free loopback ports ---------------------
CURRENT_STEP='preflight'
pf=$STATE/preflight
{ dk ps -a --format 'container {{.Names}}' &&
	dk network ls --format 'network {{.Name}}'; } >"$pf.names" || die 3 "name listing failed"
grep -Fx -e "container $PROXY_NAME" -e "network $NETWORK_NAME" "$pf.names" >"$pf.txt" || true
for label in atlas.managed atlas.proxy; do
	{ dk ps -a --filter "label=$label" --format "container {{.Names}} ($label)" &&
		dk network ls --filter "label=$label" --format "network {{.Name}} ($label)" &&
		dk volume ls --filter "label=$label" --format "volume {{.Name}} ($label)"; } >>"$pf.txt" ||
		die 3 "label listing failed ($label)"
done
if [ -s "$pf.txt" ]; then
	sort -u "$pf.txt" >&2
	die 4 "daemon is not clean (listed above); the dashboard end-to-end test needs its own atlas init. Nothing was removed."
fi

port_in_use() { with_timeout 3 bash -c "exec 3<>/dev/tcp/$1/$2" >/dev/null 2>&1; }
for hp in "127.0.0.1 $PROXY_PORT" "127.0.0.1 $CONTROLLER_PORT" "::1 $DASHBOARD_PORT"; do
	# shellcheck disable=SC2086 # "host port" split on purpose
	if port_in_use $hp; then
		die 2 "${hp% *}:${hp#* } is already accepting connections; free it first (ss -ltnp / lsof -nP -iTCP:${hp#* } -sTCP:LISTEN)"
	fi
done
APP_PORT=''
for p in 18091 18092 18093 18094 18095 18096 18097 18098 18099; do
	if ! port_in_use 127.0.0.1 "$p"; then
		APP_PORT=$p
		break
	fi
done
[ -n "$APP_PORT" ] || die 2 "no free loopback port in 18091-18099 for the application"
[ -d dashboard/node_modules/@playwright/test ] || die 2 "dashboard/node_modules is missing; run npm ci in dashboard/ first"

snapshot "$STATE/before.txt" || die 3 "resource snapshot failed"
SNAPSHOT=1

# ---- 5. Private run dir, secrets, names -------------------------------------
RUN_DIR=$(mktemp -d "${TMP_ROOT%/}/atlas-dashboard-e2e.XXXXXX") ||
	die 2 "cannot create run dir under $TMP_ROOT (set ATLAS_TEST_TMP_ROOT to an existing, writable, daemon-visible directory)"
RUN_DIR=$(cd "$RUN_DIR" && pwd -P) || die 2 "cannot resolve run dir"
case $RUN_DIR in */atlas-dashboard-e2e.*) ;; *) die 2 "refusing: unexpected run dir '$RUN_DIR'" ;; esac
mkdir -p "$RUN_DIR/home" "$RUN_DIR/tmp"
export ATLAS_HOME=$RUN_DIR/home TMPDIR=$RUN_DIR/tmp

# The token is generated into a 0600 file and read back from it; it is
# exported to the commands below; Playwright, npm run build and
# hash-password run with env -u ATLAS_API_TOKEN.
TOKEN_FILE=$STATE/api-token
(umask 077 && openssl rand -hex 32 >"$TOKEN_FILE") || die 2 "openssl rand failed"
ATLAS_API_TOKEN=$(cat "$TOKEN_FILE")
case $ATLAS_API_TOKEN in
*[!0-9a-f]*) die 2 "generated token is not hex" ;;
esac
[ "${#ATLAS_API_TOKEN}" -eq 64 ] || die 2 "generated token has the wrong length"
export ATLAS_API_TOKEN
ATLAS_E2E_PASSWORD=$(openssl rand -hex 24) || die 2 "openssl rand failed"
export ATLAS_E2E_PASSWORD
if [ "${GITHUB_ACTIONS:-}" = true ]; then
	printf '::add-mask::%s\n' "$ATLAS_API_TOKEN"
	printf '::add-mask::%s\n' "$ATLAS_E2E_PASSWORD"
fi

suffix=$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')
APP="atlas-e2e-$suffix"
export ATLAS_E2E_APP=$APP ATLAS_E2E_APP_PORT=$APP_PORT ATLAS_E2E_IMAGE=$IMAGE ATLAS_E2E_DASHBOARD_URL=$DASHBOARD_URL
log "app=$APP app_port=127.0.0.1:$APP_PORT ATLAS_HOME=$ATLAS_HOME"

# ---- 6. Build ---------------------------------------------------------------
CURRENT_STEP='build'
step "build the CLI, the controller and the dashboard"
BIN=$STATE/bin
mkdir -p "$BIN"
with_timeout 600 go build -o "$BIN/atlas" ./cmd/atlas || die 2 "go build ./cmd/atlas failed"
with_timeout 600 go build -o "$BIN/atlas-controller" ./cmd/controller || die 2 "go build ./cmd/controller failed"
# The dashboard steps run in dashboard/ in this shell (not a subshell),
# so the EXIT trap can stop a running child. The build needs no secret.
cd "$REPO_ROOT/dashboard"
with_timeout 600 env -u ATLAS_API_TOKEN -u ATLAS_E2E_PASSWORD npm run build || die 2 "dashboard npm run build failed"

# Password hash from stdin (never argv), as docs/dashboard.md describes.
PW_FILE=$STATE/dashboard-password
(umask 077 && printf '%s\n' "$ATLAS_E2E_PASSWORD" >"$PW_FILE") || die 2 "cannot write the password file"
with_timeout 60 env -u ATLAS_API_TOKEN -u ATLAS_E2E_PASSWORD sh -c 'exec npm run --silent hash-password <"$1"' sh "$PW_FILE" \
	>"$STATE/hash.out" || die 2 "npm run hash-password failed"
rm -f "$PW_FILE"
cd "$REPO_ROOT"
ATLAS_DASHBOARD_PASSWORD_HASH=$(tail -n 1 "$STATE/hash.out")
case $ATLAS_DASHBOARD_PASSWORD_HASH in
'scrypt$'*) ;;
*) die 2 "npm run hash-password printed no scrypt hash" ;;
esac
export ATLAS_DASHBOARD_PASSWORD_HASH

# ---- 7. Image, atlas init ---------------------------------------------------
CURRENT_STEP='image'
attempt=1
until with_timeout 300 docker --host "$host" pull --quiet "$IMAGE"; do
	[ "$attempt" -ge 3 ] && die 2 "docker pull $IMAGE failed 3 times (Docker Hub rate limit?)"
	sleep $((attempt * 10))
	attempt=$((attempt + 1))
done

CURRENT_STEP='atlas init'
step "atlas init"
with_timeout 180 "$BIN/atlas" init >"$STATE/init.out" 2>&1 || { sed 's/^/    | /' "$STATE/init.out"; fail "atlas init failed"; }
sed 's/^/    | /' "$STATE/init.out"
PROXY_ID=$(dk container inspect --format '{{.Id}}' "$PROXY_NAME") || fail "atlas init did not create $PROXY_NAME"
new_since_snapshot container "$PROXY_ID" || fail "$PROXY_NAME ($PROXY_ID) existed before this run"
log "atlas init created $PROXY_NAME ($PROXY_ID)"

# ---- 8. Controller and dashboard --------------------------------------------
CURRENT_STEP='controller start'
step "start atlas-controller"
"$BIN/atlas-controller" >>"$CTRL_LOG" 2>&1 &
CTRL_PID=$!
ready=0
for _ in $(seq 1 60); do
	kill -0 "$CTRL_PID" 2>/dev/null || fail "atlas-controller exited during startup"
	if with_timeout 20 "$BIN/atlas" apps list >/dev/null 2>&1; then
		ready=1
		break
	fi
	sleep 1
done
[ "$ready" -eq 1 ] || fail "controller not ready within 60s"
log "controller ready (pid $CTRL_PID)"

CURRENT_STEP='dashboard start'
step "start the dashboard (scripts/start.mjs, defaults)"
(cd dashboard && exec node scripts/start.mjs) >>"$DASH_LOG" 2>&1 &
DASH_PID=$!
ready=0
for _ in $(seq 1 60); do
	kill -0 "$DASH_PID" 2>/dev/null || { cat "$DASH_LOG"; fail "dashboard exited during startup"; }
	code=$(curl -q --noproxy '*' -g -sS -o /dev/null -w '%{http_code}' --max-time 5 "$DASHBOARD_URL/login" 2>/dev/null || true)
	if [ "$code" = 200 ]; then
		ready=1
		break
	fi
	sleep 1
done
[ "$ready" -eq 1 ] || fail "dashboard did not answer 200 on $DASHBOARD_URL/login within 60s"
log "dashboard ready (pid $DASH_PID) on $DASHBOARD_URL"

# ---- 9. Playwright ----------------------------------------------------------
CURRENT_STEP='playwright'
step "playwright test -c playwright.real.config.ts"
rc=0
cd "$REPO_ROOT/dashboard"
with_timeout "$PLAYWRIGHT_TIMEOUT" env -u ATLAS_API_TOKEN -u ATLAS_DASHBOARD_PASSWORD_HASH \
	npx playwright test -c playwright.real.config.ts || rc=$?
cd "$REPO_ROOT"
[ "$rc" -eq 0 ] || fail "Playwright exited $rc"

# ---- 10. Daemon state after the suite ---------------------------------------
CURRENT_STEP='after suite'
dk ps -a --format '{{.Names}}' >"$STATE/names.out" || fail "docker ps failed"
if grep -Fx -e "$APP" -e "${APP}_previous" "$STATE/names.out" >/dev/null; then
	fail "a container of $APP still exists after the UI delete"
fi
log "no container of $APP remains"

CURRENT_STEP='cleanup'
exit 0
