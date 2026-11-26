#!/usr/bin/env bash
# Atlas end-to-end test against a DISPOSABLE daemon: real binaries, a
# real Controller and the real CLI.
#
# Usage: scripts/e2e-test.sh
#
# Required: ATLAS_TEST_DOCKER_HOST=unix://... naming a daemon whose
# engine labels include exactly atlas.test.disposable=true (the same
# contract as scripts/integration-test.sh; Docker Desktop is always
# refused). Optional: ATLAS_TEST_TMP_ROOT, a directory the daemon can
# bind-mount from (default $RUNNER_TEMP, else $TMPDIR, else /tmp).
# NEVER run this against a development daemon. See
# docs/testing-integration.md, "End-to-end test".
#
# Flow: build with scripts/build.sh (recreates dist/), atlas init with a
# private ATLAS_HOME, start atlas-controller with a random API token,
# then deploy, route, stop/start/restart, redeploy (success and
# rollback), an interrupted redeploy (controller SIGKILLed in the
# readiness gate, restarted, incomplete-redeploy hint, atlas apps
# rollback), a SIGTERM during a redeploy (canceled at drain start, rolled back),
# delete, /proxy/status, auth/Host negatives and a graceful SIGTERM
# shutdown.
#
# The daemon must start without atlas-proxy, atlas-network or any
# atlas.managed/atlas.proxy resource (scripts/integration-test.sh
# removes what it created before it exits), and 127.0.0.1:8080,
# 127.0.0.1:9000 and 127.0.0.1:9001 must be free. On exit everything this script created
# (recorded by ID, absent from the pre-run snapshot, labels re-checked)
# is removed, after the daemon ID and marker are re-verified.
#
# Exit codes: 0 ok, 1 an end-to-end assertion failed, 2 usage or
# prerequisite, 3 daemon refused or unreachable, 4 daemon not clean or
# leaked resources, 130 SIGINT, 143 SIGTERM. A leak (4) takes precedence.
#
# Bash 3.2 compatible. The API token is never printed or put on a
# command line (curl reads it from a 0600 header file).
set -euo pipefail
export LC_ALL=C
exec 8>&1 9>&2

readonly MARKER='atlas.test.disposable=true'
readonly IMAGE='nginx:1.30-alpine@sha256:8eb2b5540eae779603cc3db84b3986a15ecb5308b54303146eee9837c137b51a' # internal/docker atlasProxyImage
# IMAGE as a literal ERE (its '.' must not match any character).
IMAGE_RE=$(printf '%s' "$IMAGE" | sed 's/[].[\*^$+?(){}|]/\\&/g')
readonly IMAGE_RE
readonly PROXY_NAME='atlas-proxy'
readonly NETWORK_NAME='atlas-network'
readonly PROXY_HOST='127.0.0.1'
readonly PROXY_PORT='8080'      # appaddr.DefaultProxyAddr
readonly CONTROLLER_PORT='9000' # controladdr.DefaultAddr
readonly CONTROLLER_URL="http://127.0.0.1:$CONTROLLER_PORT"
readonly SECOND_CONTROLLER_PORT='9001' # must stay unused: the second controller is refused
readonly DOCKER_TIMEOUT=60
readonly KILL_GRACE=10 # with_timeout: seconds between SIGTERM and SIGKILL
readonly SHUTDOWN_WAIT=90 # cmd/controller/shutdown.go worst case is about 85s
# A redeploy in its readiness gate is canceled at drain start and rolls
# back at once, so the controller exits well inside the 60s drain.
readonly REDEPLOY_SHUTDOWN_WAIT=45
readonly VOLUME_PATH='/data'
readonly MARKER_FILE="$VOLUME_PATH/atlas-e2e-marker"

log() { printf 'atlas-e2e: %s\n' "$*"; }
step() { printf '\natlas-e2e: ==== %s ====\n' "$*"; }
die() {
	local code=$1
	shift
	printf 'atlas-e2e: %s\n' "$*" >&2
	exit "$code"
}
fail() { die 1 "FAIL: $*"; }

# Global state read by the EXIT trap.
CHILD_PID=''     # bounded child currently running
CTRL_PID=''      # background atlas-controller
STATE=''         # private state dir (empty DOCKER_CONFIG, logs, token header)
RUN_DIR=''       # daemon-visible dir holding ATLAS_HOME
DAEMON_ID=''     # set once the identity guard passed
SNAPSHOT=0       # 1 once the pre-run snapshot exists
APP=''           # application name (random)
VOLUME=''        # named volume (random)
CTRL_LOG=''      # one file for every controller instance (appended)
CTRL_LOG_OFFSET=0 # lines of CTRL_LOG written before the current instance
BG_PID=''        # background (bounded) CLI started by start_bg_cli
PROXY_ID=''      # atlas-proxy container ID created by this run's atlas init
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
		kill -TERM "$pid" 2>/dev/null || exit 0
		echo "atlas-e2e: timed out after ${secs}s: $*" >&2
		i=0
		while [ "$i" -lt "$KILL_GRACE" ]; do
			sleep 1
			kill -0 "$pid" 2>/dev/null || exit 0
			i=$((i + 1))
		done
		echo "atlas-e2e: still running ${KILL_GRACE}s after SIGTERM; sending SIGKILL: $*" >&2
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
for tool in go docker curl openssl; do
	command -v "$tool" >/dev/null 2>&1 || die 2 "$tool not found in PATH"
done

REPO_ROOT=$(cd "$(dirname "$0")/.." && pwd -P) || die 2 "cannot resolve repository root"
cd "$REPO_ROOT"
[ -f go.mod ] && [ -x scripts/build.sh ] || die 2 "cannot find go.mod and scripts/build.sh in $REPO_ROOT"

# ---- 2. Environment isolation -----------------------------------------------
ORIG_TMP=${TMPDIR:-/tmp}
TMP_ROOT=${ATLAS_TEST_TMP_ROOT:-${RUNNER_TEMP:-$ORIG_TMP}}
unset DOCKER_CONTEXT DOCKER_TLS_VERIFY DOCKER_CERT_PATH
unset ATLAS_INTEGRATION_TEST ATLAS_INTEGRATION_SHARED ATLAS_PROXY_CONFIG ATLAS_HOME ATLAS_TEST_DAEMON_ID
# Defaults only: never inherit a caller's addresses, base domain or token.
unset ATLAS_BASE_DOMAIN ATLAS_PROXY_ADDR ATLAS_CONTROLLER_ADDR ATLAS_CONTROLLER_URL ATLAS_API_TOKEN
export ATLAS_TEST_DOCKER_HOST=$host DOCKER_HOST=$host
# mktemp -d creates STATE with mode 0700; the token header lives there.
STATE=$(mktemp -d "${ORIG_TMP%/}/atlas-e2e-state.XXXXXX") || die 2 "cannot create state dir under $ORIG_TMP"
export DOCKER_CONFIG=$STATE/docker-config
mkdir -p "$DOCKER_CONFIG"
CTRL_LOG=$STATE/controller.log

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

# stop_bg: stop the background CLI (and its with_timeout watcher).
stop_bg() {
	local i=0
	[ -n "$BG_PID" ] || return 0
	kill_tree "$BG_PID"
	while kill -0 "$BG_PID" 2>/dev/null && [ "$i" -lt 10 ]; do
		sleep 1
		i=$((i + 1))
	done
	kill_tree "$BG_PID" KILL
	wait "$BG_PID" 2>/dev/null
	BG_PID=''
}

# stop_controller: SIGTERM, wait up to SHUTDOWN_WAIT, then SIGKILL.
stop_controller() {
	local i=0
	[ -n "$CTRL_PID" ] || return 0
	log "stopping atlas-controller (pid $CTRL_PID)"
	kill -TERM "$CTRL_PID" 2>/dev/null || true
	while kill -0 "$CTRL_PID" 2>/dev/null && [ "$i" -lt "$SHUTDOWN_WAIT" ]; do
		sleep 1
		i=$((i + 1))
	done
	if kill -0 "$CTRL_PID" 2>/dev/null; then
		log "WARNING: atlas-controller did not exit within ${SHUTDOWN_WAIT}s; sending SIGKILL"
		kill -KILL "$CTRL_PID" 2>/dev/null || true
	fi
	wait "$CTRL_PID" 2>/dev/null
	CTRL_PID=''
}

dump_diagnostics() {
	log "--- diagnostics (read-only), failed step: $CURRENT_STEP ---"
	if [ -f "$CTRL_LOG" ]; then
		log "--- tail of atlas-controller log ---"
		tail -n 150 "$CTRL_LOG"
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

# remove_created: remove ONLY resources this run created: listed by
# exact name, absent from the pre-run snapshot, labels re-checked, and
# removed by ID. Containers before the volume and the network.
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
	if [ -n "$VOLUME" ] && dk volume inspect "$VOLUME" >/dev/null 2>&1; then
		lbl=$(dk volume inspect --format '{{index .Labels "atlas.managed"}} {{index .Labels "atlas.app"}}' "$VOLUME" 2>/dev/null) || lbl=''
		if [ "$lbl" != "true $APP" ] || ! new_since_snapshot volume "$VOLUME"; then
			log "skip volume $VOLUME: not created by this run"
		elif dk volume rm "$VOLUME" >/dev/null; then
			log "removed volume $VOLUME"
		else
			log "WARNING: failed to remove volume $VOLUME"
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
	stop_bg
	if [ -n "$DAEMON_ID" ] && [ "$rc" -ne 0 ]; then
		dump_diagnostics
	fi
	stop_controller
	if [ -n "$DAEMON_ID" ] && [ "$SNAPSHOT" -eq 1 ]; then
		remove_created
		if ! leak_check; then
			rc=4
		fi
	fi
	if [ -n "$DAEMON_ID" ]; then
		printf '\n==== atlas end-to-end summary ====\n'
		printf 'daemon:   %s\napp:      %s\n' "$DAEMON_ID" "${APP:-<none>}"
		if [ "$rc" -eq 0 ]; then
			printf 'result:   PASS\n'
		else
			printf 'result:   FAIL (exit %s, step: %s)\n' "$rc" "$CURRENT_STEP"
		fi
	fi
	case $RUN_DIR in */atlas-e2e.*) rm -rf "$RUN_DIR" ;; esac
	case $STATE in */atlas-e2e-state.*) rm -rf "$STATE" ;; esac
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
	die 4 "daemon is not clean (listed above); the end-to-end test needs its own atlas init. Nothing was removed."
fi

port_in_use() { with_timeout 3 bash -c "exec 3<>/dev/tcp/127.0.0.1/$1" >/dev/null 2>&1; }
for p in "$PROXY_PORT" "$CONTROLLER_PORT" "$SECOND_CONTROLLER_PORT"; do
	if port_in_use "$p"; then
		die 2 "127.0.0.1:$p is already accepting connections; free it first (ss -ltnp / lsof -nP -iTCP:$p -sTCP:LISTEN)"
	fi
done
APP_PORT=''
for p in 18081 18082 18083 18084 18085 18086 18087 18088 18089; do
	if ! port_in_use "$p"; then
		APP_PORT=$p
		break
	fi
done
[ -n "$APP_PORT" ] || die 2 "no free loopback port in 18081-18089 for the application"

snapshot "$STATE/before.txt" || die 3 "resource snapshot failed"
SNAPSHOT=1

# ---- 5. Private run dir, token, names ---------------------------------------
RUN_DIR=$(mktemp -d "${TMP_ROOT%/}/atlas-e2e.XXXXXX") ||
	die 2 "cannot create run dir under $TMP_ROOT (set ATLAS_TEST_TMP_ROOT to an existing, writable, daemon-visible directory)"
RUN_DIR=$(cd "$RUN_DIR" && pwd -P) || die 2 "cannot resolve run dir"
case $RUN_DIR in */atlas-e2e.*) ;; *) die 2 "refusing: unexpected run dir '$RUN_DIR'" ;; esac
mkdir -p "$RUN_DIR/home" "$RUN_DIR/tmp"
export ATLAS_HOME=$RUN_DIR/home TMPDIR=$RUN_DIR/tmp

ATLAS_API_TOKEN=$(openssl rand -hex 32) || die 2 "openssl rand failed"
case $ATLAS_API_TOKEN in
*[!0-9a-f]*) die 2 "generated token is not hex" ;;
esac
[ "${#ATLAS_API_TOKEN}" -eq 64 ] || die 2 "generated token has the wrong length"
export ATLAS_API_TOKEN
if [ "${GITHUB_ACTIONS:-}" = true ]; then
	printf '::add-mask::%s\n' "$ATLAS_API_TOKEN"
fi
AUTH_HEADER=$STATE/auth.header
(umask 077 && printf 'Authorization: Bearer %s\n' "$ATLAS_API_TOKEN" >"$AUTH_HEADER") ||
	die 2 "cannot write the token header file"

suffix=$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')
APP="atlas-e2e-$suffix"
VOLUME="atlas-e2e-$suffix-data"
HOSTNAME_APP="$APP.localhost"
log "app=$APP volume=$VOLUME app_port=127.0.0.1:$APP_PORT ATLAS_HOME=$ATLAS_HOME"

# ---- Helpers ------------------------------------------------------------------
# run_cli LABEL SECS ARGS...: run the atlas CLI, output to $STATE/LABEL.out
# (and echoed). Returns the CLI exit code.
run_cli() {
	local label=$1 secs=$2 rc=0
	shift 2
	with_timeout "$secs" "$BIN/atlas" "$@" >"$STATE/$label.out" 2>&1 || rc=$?
	sed 's/^/    | /' "$STATE/$label.out"
	return "$rc"
}

expect_line() { # LABEL ERE
	grep -Eq "$2" "$STATE/$1.out" || fail "output of '$1' lacks a line matching: $2"
}

# http_code HOST: status of GET / through the proxy with Host HOST
# ("000" when the connection fails). Every curl call starts with -q (no
# ~/.curlrc) and --noproxy '*' (no HTTP(S)_PROXY): loopback only.
http_code() {
	curl -q --noproxy '*' -sS -o /dev/null -w '%{http_code}' --max-time 5 -H "Host: $1" \
		"http://$PROXY_HOST:$PROXY_PORT/" 2>/dev/null || true
}

# wait_http WANT HOST SECS: poll until the proxy answers WANT.
wait_http() {
	local want=$1 h=$2 secs=$3 i=0 got=''
	while [ "$i" -lt "$secs" ]; do
		got=$(http_code "$h")
		if [ "$got" = "$want" ]; then
			log "proxy: Host $h -> $got"
			return 0
		fi
		sleep 1
		i=$((i + 1))
	done
	fail "proxy: Host $h answered '$got' for ${secs}s, want $want"
}

# controller_code PATH [CURL ARGS...]: HTTP status from the Controller.
controller_code() {
	local path=$1
	shift
	curl -q --noproxy '*' -sS -o "$STATE/body.out" -w '%{http_code}' --max-time 10 "$@" \
		"$CONTROLLER_URL$path" 2>/dev/null || true
}

# app_id: ID of the container named APP; checks the Atlas labels.
app_id() {
	local cid lbl
	cid=$(dk container inspect --format '{{.Id}}' "$APP") || fail "container $APP not found"
	lbl=$(dk container inspect --format '{{index .Config.Labels "atlas.managed"}} {{index .Config.Labels "atlas.app"}}' "$cid") || fail "inspect $cid failed"
	[ "$lbl" = "true $APP" ] || fail "container $APP is not labeled atlas.managed=true atlas.app=$APP"
	printf '%s\n' "$cid"
}

# app_exec ID CMD...: read-only exec inside the application container.
app_exec() {
	local cid=$1
	shift
	dk exec "$cid" "$@"
}

assert_no_previous() {
	dk ps -a --format '{{.Names}}' >"$STATE/names.out" || fail "docker ps failed"
	if grep -Fxq "${APP}_previous" "$STATE/names.out"; then
		fail "${APP}_previous still exists"
	fi
	log "no ${APP}_previous container"
}

assert_marker() { # ID
	local got
	got=$(app_exec "$1" cat "$MARKER_FILE" 2>&1) || fail "marker file missing in $1: $got"
	[ "$got" = "$MARKER_VALUE" ] || fail "marker file changed in $1"
	log "marker file present in the volume"
}

assert_env_version() { # ID WANT
	local got
	got=$(app_exec "$1" printenv E2E_VERSION 2>&1) || got=''
	[ "$got" = "$2" ] || fail "container $1 has E2E_VERSION='$got', want $2"
}

write_spec() { # FILE CONTAINER_PORT VERSION TIMEOUT
	cat >"$1" <<EOF
{
  "name": "$APP",
  "image": "$IMAGE",
  "host_port": $APP_PORT,
  "container_port": $2,
  "memory_mb": 128,
  "cpus": 0.5,
  "env": {"E2E_VERSION": "$3"},
  "volumes": [
    {"name": "$VOLUME", "container_path": "$VOLUME_PATH"}
  ],
  "readiness": {"path": "/", "timeout_seconds": $4}
}
EOF
}

container_id_from() { # LABEL [FIELD]; FIELD defaults to "Container ID"
	sed -n "s/^${2:-Container ID}: *\\([0-9a-f]\\{12,64\\}\\)\$/\\1/p" "$STATE/$1.out" | head -n 1
}

# same_id A B: true when both are container IDs (12+ hex) and one is a
# prefix of the other (the CLI may print short or full IDs).
same_id() {
	[ "${#1}" -ge 12 ] && [ "${#2}" -ge 12 ] || return 1
	case $1 in "$2"*) return 0 ;; esac
	case $2 in "$1"*) return 0 ;; esac
	return 1
}

# start_controller: start atlas-controller in the background (same
# environment and token every time), appending to CTRL_LOG, and poll
# with `atlas apps list` until it answers (60 tries).
start_controller() {
	local ready=0
	[ -z "$CTRL_PID" ] || fail "start_controller: atlas-controller (pid $CTRL_PID) is still running"
	CTRL_LOG_OFFSET=0
	if [ -f "$CTRL_LOG" ]; then
		CTRL_LOG_OFFSET=$(($(wc -l <"$CTRL_LOG")))
	fi
	"$BIN/atlas-controller" >>"$CTRL_LOG" 2>&1 &
	CTRL_PID=$!
	log "atlas-controller pid $CTRL_PID, log $CTRL_LOG (from line $((CTRL_LOG_OFFSET + 1)))"
	for _ in $(seq 1 60); do
		kill -0 "$CTRL_PID" 2>/dev/null || fail "atlas-controller exited during startup"
		if with_timeout 20 "$BIN/atlas" apps list >"$STATE/list0.out" 2>&1; then
			ready=1
			break
		fi
		sleep 1
	done
	[ "$ready" -eq 1 ] || fail "controller not ready within 60s"
	log "controller ready"
}

# ctrl_log_has STRING: the current controller instance logged STRING
# (fixed string). Reads a copy, so grep -q cannot SIGPIPE a pipeline.
ctrl_log_has() {
	tail -n "+$((CTRL_LOG_OFFSET + 1))" "$CTRL_LOG" >"$STATE/ctrl-current.log" 2>/dev/null || return 1
	grep -Fq -- "$1" "$STATE/ctrl-current.log"
}

# start_bg_cli LABEL SECS ARGS...: run the atlas CLI in the background,
# bounded by with_timeout, output to $STATE/LABEL.out. Sets BG_PID.
start_bg_cli() {
	local label=$1 secs=$2
	shift 2
	[ -z "$BG_PID" ] || fail "start_bg_cli: a background CLI (pid $BG_PID) is still running"
	(with_timeout "$secs" "$BIN/atlas" "$@") >"$STATE/$label.out" 2>&1 </dev/null &
	BG_PID=$!
	log "background atlas $* (pid $BG_PID, output $STATE/$label.out)"
}

# wait_bg LABEL SECS: wait up to SECS for the background CLI to exit,
# echo its output and set BG_RC to its exit code.
wait_bg() {
	local label=$1 secs=$2 i=0
	BG_RC=0
	while kill -0 "$BG_PID" 2>/dev/null && [ "$i" -lt "$secs" ]; do
		sleep 1
		i=$((i + 1))
	done
	if kill -0 "$BG_PID" 2>/dev/null; then
		fail "background CLI ($label) still running after ${secs}s"
	fi
	wait "$BG_PID" || BG_RC=$?
	BG_PID=''
	sed 's/^/    | /' "$STATE/$label.out"
}

# wait_candidate SECS: poll until the redeploy is past F3/F4 and F5/F6:
# APP_previous is ID2 and a different container named APP is running.
# Fails if the background CLI exits first. Sets CAND_ID.
wait_candidate() {
	local secs=$1 i=0 prev='' cand=''
	CAND_ID=''
	while [ "$i" -lt "$secs" ]; do
		kill -0 "$BG_PID" 2>/dev/null || fail "redeploy CLI exited before the candidate was running"
		prev=$(dk container inspect --format '{{.Id}}' "${APP}_previous" 2>/dev/null) || prev=''
		cand=$(dk container inspect --format '{{.Id}} {{.State.Status}}' "$APP" 2>/dev/null) || cand=''
		if [ "$prev" = "$ID2" ] && [ -n "$cand" ] && [ "${cand%% *}" != "$ID2" ] && [ "${cand#* }" = running ]; then
			CAND_ID=${cand%% *}
			log "redeploy in the readiness gate: ${APP}_previous=$prev, candidate $APP=$CAND_ID (${i}s)"
			return 0
		fi
		sleep 1
		i=$((i + 1))
	done
	fail "no ${APP}_previous=$ID2 plus a running candidate $APP within ${secs}s (last: previous='$prev', $APP='$cand')"
}

# assert_gone ID: no container with this full ID exists.
assert_gone() {
	dk ps -aq --no-trunc >"$STATE/ids.out" || fail "docker ps failed"
	if grep -Fxq "$1" "$STATE/ids.out"; then
		fail "container $1 still exists"
	fi
	log "container $1 is gone"
}

# ---- 1. Build ---------------------------------------------------------------
CURRENT_STEP='build'
step "build (scripts/build.sh)"
with_timeout 900 scripts/build.sh || die 2 "scripts/build.sh failed"
BIN="$REPO_ROOT/dist/$(go env GOOS)_$(go env GOARCH)"
[ -x "$BIN/atlas" ] && [ -x "$BIN/atlas-controller" ] || die 2 "binaries missing in $BIN"
cli_version=$("$BIN/atlas" version) || fail "atlas version failed"
ctrl_version=$("$BIN/atlas-controller" --version) || fail "atlas-controller --version failed"
log "atlas version: $cli_version"
log "atlas-controller --version: $ctrl_version"
[ "$cli_version" = "$ctrl_version" ] || fail "CLI and controller versions differ"

# ---- Image ------------------------------------------------------------------
CURRENT_STEP='image'
attempt=1
until with_timeout 300 docker --host "$host" pull --quiet "$IMAGE"; do
	[ "$attempt" -ge 3 ] && die 2 "docker pull $IMAGE failed 3 times (Docker Hub rate limit?)"
	sleep $((attempt * 10))
	attempt=$((attempt + 1))
done

# ---- 2/3. atlas init and the controller -------------------------------------
CURRENT_STEP='atlas init'
step "atlas init"
run_cli init 180 init || fail "atlas init failed"
PROXY_ID=$(dk container inspect --format '{{.Id}}' "$PROXY_NAME") || fail "atlas init did not create $PROXY_NAME"
new_since_snapshot container "$PROXY_ID" || fail "$PROXY_NAME ($PROXY_ID) existed before this run"
log "atlas init created $PROXY_NAME ($PROXY_ID)"
run_cli init-again 180 init || fail "second atlas init (idempotency) failed"
expect_line init-again 'Existing Atlas proxy detected$'
id=$(dk container inspect --format '{{.Id}}' "$PROXY_NAME") || fail "$PROXY_NAME missing after the second atlas init"
[ "$id" = "$PROXY_ID" ] || fail "second atlas init replaced $PROXY_NAME ($PROXY_ID -> $id)"
wait_http 404 "unknown-host.localhost" 30

CURRENT_STEP='controller start'
step "start atlas-controller"
start_controller
ctrl_log_has 'API authentication enabled' || fail "controller did not report API authentication enabled"
ctrl_log_has 'controller lock: holding ' || fail "controller did not report holding the controller lock"

# A second controller (same environment, other port) must be refused by
# the controller lock before it contacts Docker or listens
# (docs/adr/0011-single-controller-lock.md).
CURRENT_STEP='second controller refused'
step "second atlas-controller is refused"
rc=0
with_timeout 10 env ATLAS_CONTROLLER_ADDR="127.0.0.1:$SECOND_CONTROLLER_PORT" "$BIN/atlas-controller" >"$STATE/second-controller.out" 2>&1 || rc=$?
sed 's/^/    | /' "$STATE/second-controller.out"
[ "$rc" -eq 1 ] || fail "second atlas-controller exited $rc, want 1 (refused by the controller lock)"
grep -Fq 'another Atlas controller is running' "$STATE/second-controller.out" ||
	fail "second atlas-controller output lacks 'another Atlas controller is running'"
if grep -Fq 'listening on' "$STATE/second-controller.out"; then
	fail "second atlas-controller reported listening"
fi
if port_in_use "$SECOND_CONTROLLER_PORT"; then
	fail "127.0.0.1:$SECOND_CONTROLLER_PORT is accepting connections after the refused second controller"
fi
kill -0 "$CTRL_PID" 2>/dev/null || fail "first atlas-controller exited after the second was refused"
run_cli list-after-second 30 apps list || fail "first atlas-controller stopped answering after the second was refused"

# ---- 4. Deploy ----------------------------------------------------------------
CURRENT_STEP='deploy'
step "deploy $APP"
write_spec "$STATE/spec1.json" 80 1 30
run_cli deploy 500 apps deploy --file "$STATE/spec1.json" || fail "atlas apps deploy exited non-zero"
expect_line deploy '^Readiness:    ready$'
expect_line deploy "^URL: +http://$HOSTNAME_APP:$PROXY_PORT\$"
ID1=$(container_id_from deploy)
[ -n "$ID1" ] || fail "deploy output has no container ID"
wait_http 200 "$HOSTNAME_APP" 30
run_cli list1 30 apps list || fail "atlas apps list failed"
grep -Eq "^${APP}[[:space:]]+${IMAGE_RE}[[:space:]]+running" "$STATE/list1.out" || fail "apps list does not show $APP running"
run_cli inspect1 30 apps inspect "$APP" || fail "atlas apps inspect failed"
expect_line inspect1 '^State: +running$'
expect_line inspect1 '^Running: true$'
expect_line inspect1 '^Restarts: [0-9]+$'
# The pinned nginx alpine image defines no HEALTHCHECK, so Health is
# normally absent.
if grep -q '^Health:' "$STATE/inspect1.out"; then
	expect_line inspect1 '^Health: +healthy$'
fi
# Runtime hardening (docs/runtime.md): PID 1 of the app cannot gain
# privileges. Read-only exec.
nnp=$(app_exec "$ID1" grep '^NoNewPrivs:' /proc/1/status 2>&1) || fail "cannot read /proc/1/status in $APP: $nnp"
printf '%s\n' "$nnp" | grep -Eq '^NoNewPrivs:[[:space:]]+1$' || fail "$APP PID 1 has '$nnp', want NoNewPrivs: 1"
log "app PID 1 runs with NoNewPrivs: 1"
# atlas apps logs: the 200s above were served by nginx, which writes an
# access-log line per request to stdout (the container log).
run_cli logs1 30 apps logs "$APP" || fail "atlas apps logs failed"
expect_line logs1 '"GET / HTTP/1\.[01]" 200 '
log "atlas apps logs shows the app's access log"

# ---- 5. Lifecycle -------------------------------------------------------------
CURRENT_STEP='stop'
step "stop"
run_cli stop 270 apps stop "$APP" || fail "atlas apps stop failed"
expect_line stop '^Status: +stopped$'
# A stopped app is not discovered, so the next sync removes its server
# block and the default server answers 404 (502 only before the sync).
wait_http 404 "$HOSTNAME_APP" 30

CURRENT_STEP='start'
step "start"
run_cli start 270 apps start "$APP" || fail "atlas apps start failed"
expect_line start '^Status: +running$'
expect_line start '^Readiness: +ready$'
wait_http 200 "$HOSTNAME_APP" 30

CURRENT_STEP='restart'
step "restart"
run_cli restart 270 apps restart "$APP" || fail "atlas apps restart failed"
expect_line restart '^Status: +restarted$'
expect_line restart '^Readiness: +ready$'
wait_http 200 "$HOSTNAME_APP" 30

# ---- 6. Successful redeploy keeps the volume ---------------------------------
CURRENT_STEP='redeploy'
step "write marker, redeploy with changed env"
MARKER_VALUE="atlas-e2e-$suffix-$(od -An -N8 -tx1 /dev/urandom | tr -d ' \n')"
cur=$(app_id)
same_id "$cur" "$ID1" || fail "container ID of $APP changed unexpectedly"
ID1=$cur
app_exec "$ID1" sh -c 'printf %s "$1" >"$2"' sh "$MARKER_VALUE" "$MARKER_FILE" || fail "cannot write marker file"
assert_marker "$ID1"
write_spec "$STATE/spec2.json" 80 2 30
run_cli redeploy2 660 apps redeploy --file "$STATE/spec2.json" || fail "atlas apps redeploy exited non-zero"
expect_line redeploy2 '^Readiness:    ready$'
prev=$(container_id_from redeploy2 Previous)
same_id "$prev" "$ID1" || fail "redeploy 'Previous:' is '$prev', want $ID1"
ID2=$(container_id_from redeploy2)
[ -n "$ID2" ] || fail "redeploy did not report a container ID"
same_id "$ID2" "$ID1" && fail "redeploy reported the old container ID"
cur=$(app_id)
same_id "$cur" "$ID2" || fail "$APP is not the redeployed container"
ID2=$cur
assert_env_version "$ID2" 2
wait_http 200 "$HOSTNAME_APP" 30
assert_marker "$ID2"
assert_no_previous

# ---- 7. Failing redeploy rolls back ------------------------------------------
CURRENT_STEP='redeploy rollback'
step "redeploy a candidate that never becomes ready"
write_spec "$STATE/spec3.json" 81 3 4
rc=0
run_cli redeploy3 660 apps redeploy --file "$STATE/spec3.json" || rc=$?
[ "$rc" -eq 1 ] || fail "failing redeploy exited $rc, want 1 (2 means the previous version was NOT restored)"
expect_line redeploy3 '^Previous version restored\.$'
cur=$(app_id)
same_id "$cur" "$ID2" || fail "rollback did not restore container $ID2 (found $cur)"
assert_env_version "$ID2" 2
wait_http 200 "$HOSTNAME_APP" 30
assert_marker "$ID2"
assert_no_previous

# ---- 7b. Interrupted redeploy: controller SIGKILLed in the readiness gate --
# ADR-0009 Recovery. BeginRedeploy (internal/docker/redeploy.go) renames
# the running ID2 to APP_previous (F3), stops it (F4), creates and starts
# the candidate as APP (F5/F6); the controller then waits in the
# readiness gate (F7, 60s: port 81 has no listener). A SIGKILL there
# leaves state D5 (previous stopped, candidate running with a distinct
# atlas.deploy.id). Nothing in the controller changes it on restart; it
# only logs a hint (cmd/controller/redeploy.go logIncompleteRedeploys).
CURRENT_STEP='interrupted redeploy'
step "SIGKILL atlas-controller during a redeploy, restart, atlas apps rollback"
cur=$(app_id)
same_id "$cur" "$ID2" || fail "$APP is not $ID2 before the interrupted redeploy (found $cur)"
MARKER_VALUE="atlas-e2e-$suffix-$(od -An -N8 -tx1 /dev/urandom | tr -d ' \n')"
app_exec "$ID2" sh -c 'printf %s "$1" >"$2"' sh "$MARKER_VALUE" "$MARKER_FILE" || fail "cannot write marker file"
assert_marker "$ID2"
prev_nonce=$(dk container inspect --format '{{index .Config.Labels "atlas.deploy.id"}}' "$ID2") || fail "inspect $ID2 failed"
[ -n "$prev_nonce" ] || fail "$ID2 has no atlas.deploy.id label"
write_spec "$STATE/spec4.json" 81 4 60
start_bg_cli redeploy4 660 apps redeploy --file "$STATE/spec4.json"
wait_candidate 120
KILLED_CAND=$CAND_ID
kill -0 "$CTRL_PID" 2>/dev/null || fail "atlas-controller exited during the redeploy"
log "sending SIGKILL to atlas-controller (pid $CTRL_PID)"
kill -KILL "$CTRL_PID"
rc=0
wait "$CTRL_PID" || rc=$?
CTRL_PID=''
[ "$rc" -eq 137 ] || fail "atlas-controller exited $rc, want 137 (SIGKILL)"
# The stream ends without a final event: exit 2 (exitManualAction) and
# the manual hint (cmd/atlas/redeploy.go readRedeployStream).
wait_bg redeploy4 60
[ "$BG_RC" -eq 2 ] || fail "interrupted redeploy CLI exited $BG_RC, want 2 (outcome unknown)"
expect_line redeploy4 "if ${APP}_previous exists, run: atlas apps rollback $APP --yes\$"

# D5 on the daemon (redeployState): previous = ID2, stopped, same nonce;
# candidate = a different, running, Atlas-managed container of APP.
got=$(dk container inspect --format '{{.Id}} {{.State.Running}} {{index .Config.Labels "atlas.managed"}} {{index .Config.Labels "atlas.app"}} {{index .Config.Labels "atlas.deploy.id"}}' "${APP}_previous") ||
	fail "${APP}_previous missing after the SIGKILL"
[ "$got" = "$ID2 false true $APP $prev_nonce" ] ||
	fail "${APP}_previous is '$got', want '$ID2 false true $APP $prev_nonce'"
got=$(dk container inspect --format '{{.Id}} {{.State.Running}} {{index .Config.Labels "atlas.managed"}} {{index .Config.Labels "atlas.app"}}' "$APP") ||
	fail "candidate $APP missing after the SIGKILL"
[ "$got" = "$KILLED_CAND true true $APP" ] ||
	fail "candidate $APP is '$got', want '$KILLED_CAND true true $APP'"
cand_nonce=$(dk container inspect --format '{{index .Config.Labels "atlas.deploy.id"}}' "$KILLED_CAND") || fail "inspect $KILLED_CAND failed"
[ -n "$cand_nonce" ] && [ "$cand_nonce" != "$prev_nonce" ] ||
	fail "candidate atlas.deploy.id '$cand_nonce' is empty or equals the previous one"
assert_env_version "$KILLED_CAND" 4
log "daemon is in state D5: ${APP}_previous=$ID2 (stopped), candidate $KILLED_CAND (running)"

start_controller
hint="incomplete redeploy of $APP (state D5): restore the previous version with \`atlas apps rollback $APP --yes\`, or keep the new one with \`atlas apps delete ${APP}_previous --yes\`"
ok=0
for _ in $(seq 1 40); do # incompleteRedeployScanTimeout is 30s
	if ctrl_log_has "$hint"; then
		ok=1
		break
	fi
	sleep 1
done
[ "$ok" -eq 1 ] || fail "restarted controller did not log: $hint"
log "restarted controller logged the incomplete-redeploy hint"

run_cli rollback4 270 apps rollback "$APP" --yes || fail "atlas apps rollback exited non-zero"
expect_line rollback4 "^Application: +$APP\$"
expect_line rollback4 '^Status: +rolled_back$'
expect_line rollback4 '^Readiness: +ready$'
got=$(container_id_from rollback4)
same_id "$got" "$ID2" || fail "rollback 'Container ID:' is '$got', want $ID2"
got=$(container_id_from rollback4 Removed)
same_id "$got" "$KILLED_CAND" || fail "rollback 'Removed:' is '$got', want $KILLED_CAND"
cur=$(app_id)
same_id "$cur" "$ID2" || fail "rollback did not restore container $ID2 as $APP (found $cur)"
assert_env_version "$ID2" 2
assert_marker "$ID2"
assert_no_previous
assert_gone "$KILLED_CAND"
wait_http 200 "$HOSTNAME_APP" 30

# ---- 7c. SIGTERM during a redeploy: drain start cancels it ------------------
# cmd/controller/shutdown.go: SIGTERM closes the listener and starts a
# drain of up to 60s; the drain start cancels every redeploy that has not
# committed (ADR-0005, ADR-0009 SC3). The candidate's 120s readiness gate
# is longer than the drain, so only that cancellation can end it in time:
# the redeploy rolls back at once and streams its final event (CLI exit
# 1, "Previous version restored."), and the controller exits 0 within
# REDEPLOY_SHUTDOWN_WAIT, well before the drain would expire. (A rollback
# that outlives the shutdown bounds is covered by the unit test
# TestRunServerShutdownBoundsSlowRedeployRollback.)
CURRENT_STEP='SIGTERM during redeploy'
step "SIGTERM atlas-controller during a redeploy"
write_spec "$STATE/spec5.json" 81 5 120
start_bg_cli redeploy5 660 apps redeploy --file "$STATE/spec5.json"
wait_candidate 120
TERM_CAND=$CAND_ID
kill -0 "$BG_PID" 2>/dev/null || fail "redeploy CLI exited before the SIGTERM"
pid=$CTRL_PID
log "sending SIGTERM to atlas-controller (pid $pid) while the redeploy is in flight"
kill -TERM "$pid"
i=0
while kill -0 "$pid" 2>/dev/null && [ "$i" -lt "$REDEPLOY_SHUTDOWN_WAIT" ]; do
	sleep 1
	i=$((i + 1))
done
if kill -0 "$pid" 2>/dev/null; then
	fail "atlas-controller still running ${REDEPLOY_SHUTDOWN_WAIT}s after SIGTERM: the redeploy was not canceled at drain start"
fi
rc=0
wait "$pid" || rc=$?
CTRL_PID=''
[ "$rc" -eq 0 ] || fail "atlas-controller exited $rc after SIGTERM during a redeploy, want 0"
ctrl_log_has 'shutting down: draining in-flight requests' || fail "controller log lacks the drain message"
ctrl_log_has "redeploy of $APP canceled by controller shutdown; rolling back" ||
	fail "controller log lacks 'canceled by controller shutdown; rolling back'"
ctrl_log_has 'HTTP server stopped' || fail "controller log lacks 'HTTP server stopped'"
log "controller exited 0 after ${i}s"
wait_bg redeploy5 30
[ "$BG_RC" -eq 1 ] || fail "redeploy during SIGTERM exited $BG_RC, want 1 (2 means no final result or not restored)"
expect_line redeploy5 '^Previous version restored\.$'
cur=$(app_id)
same_id "$cur" "$ID2" || fail "rollback at drain start did not restore $ID2 (found $cur)"
assert_env_version "$ID2" 2
assert_marker "$ID2"
assert_no_previous
assert_gone "$TERM_CAND"
# The proxy keeps serving the app while no controller runs.
wait_http 200 "$HOSTNAME_APP" 30
start_controller
wait_http 200 "$HOSTNAME_APP" 30

# ---- 8. Delete keeps the named volume ----------------------------------------
CURRENT_STEP='delete'
step "stop and delete"
run_cli stop2 270 apps stop "$APP" || fail "atlas apps stop failed"
run_cli delete 270 apps delete "$APP" --yes || fail "atlas apps delete failed"
expect_line delete '^Status: +deleted$'
run_cli list2 30 apps list || fail "atlas apps list failed"
if grep -Eq "^${APP}[[:space:]]" "$STATE/list2.out"; then fail "$APP still listed after delete"; fi
dk ps -a --format '{{.Names}}' >"$STATE/names.out" || fail "docker ps failed"
if grep -Fx -e "$APP" -e "${APP}_previous" "$STATE/names.out" >/dev/null; then
	fail "a container of $APP still exists after delete"
fi
wait_http 404 "$HOSTNAME_APP" 30
vol_labels=$(dk volume inspect --format '{{index .Labels "atlas.managed"}} {{index .Labels "atlas.app"}}' "$VOLUME") ||
	fail "named volume $VOLUME was removed by delete"
[ "$vol_labels" = "true $APP" ] || fail "volume $VOLUME labels are '$vol_labels', want 'true $APP'"
log "named volume $VOLUME survived delete"
new_since_snapshot volume "$VOLUME" || fail "volume $VOLUME existed before this run"
dk volume rm "$VOLUME" >/dev/null || fail "cannot remove test volume $VOLUME"
log "removed test volume $VOLUME"

# ---- 9. Proxy status -----------------------------------------------------------
CURRENT_STEP='proxy status'
step "GET /proxy/status"
ok=0
for _ in $(seq 1 30); do
	code=$(controller_code /proxy/status -H "@$AUTH_HEADER")
	if [ "$code" = 200 ] && grep -Eq '"consecutive_failures":0[,}]' "$STATE/body.out" &&
		grep -Eq '"syncing":false' "$STATE/body.out"; then
		ok=1
		break
	fi
	sleep 1
done
log "proxy status: HTTP $code $(cat "$STATE/body.out")"
[ "$ok" -eq 1 ] || fail "proxy status not healthy (want HTTP 200, consecutive_failures 0, syncing false)"

# ---- 10. Negative checks ----------------------------------------------------------
CURRENT_STEP='negative checks'
step "authentication and Host checks"
code=$(controller_code /apps)
[ "$code" = 401 ] || fail "request without token answered $code, want 401"
log "no token -> 401"
printf 'Authorization: Bearer %s\n' "$(openssl rand -hex 32)" >"$STATE/wrong.header"
code=$(controller_code /apps -H "@$STATE/wrong.header")
[ "$code" = 401 ] || fail "request with a wrong token answered $code, want 401"
log "wrong token -> 401"
# requireLocalRequest runs before authentication (cmd/controller/security.go).
code=$(controller_code /apps -H "@$AUTH_HEADER" -H 'Host: atlas.example.com')
[ "$code" = 403 ] || fail "non-loopback Host answered $code, want 403"
log "non-loopback Host (valid token) -> 403"

# ---- 11. Graceful shutdown -------------------------------------------------------
CURRENT_STEP='graceful shutdown'
step "SIGTERM atlas-controller"
pid=$CTRL_PID
kill -TERM "$pid"
i=0
while kill -0 "$pid" 2>/dev/null && [ "$i" -lt "$SHUTDOWN_WAIT" ]; do
	sleep 1
	i=$((i + 1))
done
if kill -0 "$pid" 2>/dev/null; then
	fail "atlas-controller still running ${SHUTDOWN_WAIT}s after SIGTERM"
fi
rc=0
wait "$pid" || rc=$?
CTRL_PID=''
[ "$rc" -eq 0 ] || fail "atlas-controller exited $rc after SIGTERM, want 0"
ctrl_log_has 'HTTP server stopped' || fail "controller log lacks 'HTTP server stopped'"
log "controller exited 0 after ${i}s and logged 'HTTP server stopped'"

CURRENT_STEP='cleanup'
exit 0
