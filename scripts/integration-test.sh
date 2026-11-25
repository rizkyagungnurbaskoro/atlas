#!/usr/bin/env bash
# Run Atlas Docker/Nginx integration tests against a DISPOSABLE daemon.
#
# Usage: scripts/integration-test.sh [isolated|shared|all] [--keep]
#
#   isolated  ATLAS_INTEGRATION_TEST=1 only; shared-tier tests must SKIP
#             via their shared-tier gate.
#   shared    `atlas init`, then both gates; every listed test must PASS.
#   all       isolated phase, then shared phase (default).
#   --keep    leave RUN_DIR and the init-created proxy/network in place.
#
# Required: ATLAS_TEST_DOCKER_HOST=unix://... naming a daemon whose
# engine labels include exactly atlas.test.disposable=true. Docker
# Desktop is always refused. Optional: ATLAS_TEST_TMP_ROOT, a directory
# the daemon can bind-mount from. See docs/testing-integration.md.
#
# Exit codes: 0 ok, 1 tests failed or vacuous, 2 usage/prerequisite,
# 3 daemon refused/unreachable, 4 leftover or leaked resources,
# 130 SIGINT, 143 SIGTERM. A leak (4) takes precedence over everything.
#
# Bash 3.2 compatible (macOS /bin/bash): no associative arrays, mapfile,
# or jq. Nothing is ever removed by name or label filter, only by the
# IDs this script recorded from its own `atlas init`.
set -euo pipefail
export LC_ALL=C # stable sort/comm collation
# Keep the original stdout/stderr: a signal can arrive while a redirected
# command (go test > log) runs, and the trap must still print to them.
exec 8>&1 9>&2

readonly MARKER='atlas.test.disposable=true'
readonly IMAGE='nginx:1.30-alpine@sha256:8eb2b5540eae779603cc3db84b3986a15ecb5308b54303146eee9837c137b51a' # internal/docker atlasProxyImage
readonly COMPAT_IMAGE='redis:7.4-alpine' # internal/docker hardeningCompatImage
readonly PROXY_NAME='atlas-proxy'
readonly NETWORK_NAME='atlas-network'
readonly PROXY_HOST='127.0.0.1'
readonly PROXY_PORT='8080' # appaddr.DefaultProxyAddr; ATLAS_PROXY_ADDR is unset below
readonly PKGS='./internal/docker/... ./cmd/atlas/...'
readonly DOCKER_TIMEOUT=60
readonly SHARED_GATE_MSG='ATLAS_INTEGRATION_SHARED=1' # in requireSharedAtlasEnv's Skipf

log() { printf 'atlas-it: %s\n' "$*"; }
die() {
	local code=$1
	shift
	printf 'atlas-it: %s\n' "$*" >&2
	exit "$code"
}

# Global state read by the EXIT trap.
CHILD_PID=''     # bounded child currently running (killed on exit)
TAIL_PID=''      # live log follower during go test
STATE=''         # empty DOCKER_CONFIG + bookkeeping
RUN_DIR=''       # per-run dir visible to the daemon
DAEMON_ID=''     # set once the identity guard passed
SNAPSHOT=0       # 1 once the pre-run ID snapshot exists
INIT_STARTED=0   # 1 from just before `atlas init` runs
INIT_RECORDED=0  # 1 once record_init_ids completed
INIT_IDS=''      # lines "container <id>" / "network <id>" created by atlas init
SUMMARY=''       # per-phase result lines
TIER=all
KEEP=0
name=''

# kill_tree PID [SIGNAL]: signal PID and its descendants (children
# first). SIGNAL defaults to TERM.
kill_tree() {
	local c sig="${2:-TERM}"
	if command -v pgrep >/dev/null 2>&1; then
		for c in $(pgrep -P "$1" 2>/dev/null || true); do kill_tree "$c" "$sig"; done
	fi
	kill -"$sig" "$1" 2>/dev/null || true
}

# with_timeout SECS CMD...: run CMD in the background (recorded in
# CHILD_PID so an interrupt can stop it), TERM it after SECS. Portable
# replacement for timeout(1), which macOS lacks. Returns 124 on timeout.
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
		kill -TERM "$pid" 2>/dev/null && echo "atlas-it: timed out after ${secs}s: $*" >&2
	) </dev/null >/dev/null &
	# The watcher is neither killed nor waited for: it exits by itself
	# within 1s of CMD finishing (killing it makes bash print job notices).
	wait "$pid" || rc=$?
	CHILD_PID=''
	if [ "$rc" -eq 143 ]; then rc=124; fi
	return "$rc"
}

# dk: every docker call is pinned with --host and bounded.
dk() { with_timeout "$DOCKER_TIMEOUT" docker --host "$ATLAS_TEST_DOCKER_HOST" "$@"; }

# ---- 0. Arguments ---------------------------------------------------------
for arg in "$@"; do
	case $arg in
	isolated | shared | all) TIER=$arg ;;
	--keep) KEEP=1 ;;
	*) die 2 "usage: $0 [isolated|shared|all] [--keep] (unknown argument: $arg)" ;;
	esac
done

# ---- 1. Prerequisites, before any docker call -----------------------------
host=${ATLAS_TEST_DOCKER_HOST:-}
[ -n "$host" ] || die 2 "ATLAS_TEST_DOCKER_HOST is not set; point it at a disposable daemon (unix://...), see docs/testing-integration.md"
case $host in
unix:///*) ;;
*) die 2 "ATLAS_TEST_DOCKER_HOST=$host must be a unix:// socket path; refusing tcp/ssh/npipe endpoints" ;;
esac
command -v go >/dev/null 2>&1 || die 2 "go CLI not found in PATH"
command -v docker >/dev/null 2>&1 || die 2 "docker CLI not found in PATH"

REPO_ROOT=$(cd "$(dirname "$0")/.." && pwd -P) || die 2 "cannot resolve repository root"
cd "$REPO_ROOT"
[ -f go.mod ] || die 2 "cannot find go.mod in $REPO_ROOT"

# ---- 2. Environment isolation ----------------------------------------------
ORIG_TMP=${TMPDIR:-/tmp}
TMP_ROOT=${ATLAS_TEST_TMP_ROOT:-$ORIG_TMP}
unset DOCKER_CONTEXT DOCKER_TLS_VERIFY DOCKER_CERT_PATH
unset ATLAS_INTEGRATION_TEST ATLAS_INTEGRATION_SHARED ATLAS_PROXY_CONFIG ATLAS_HOME ATLAS_TEST_DAEMON_ID
# atlas init and the shared tier use the default base domain and the
# fixed proxy address below; never inherit custom values from the caller.
unset ATLAS_BASE_DOMAIN ATLAS_PROXY_ADDR
export ATLAS_TEST_DOCKER_HOST=$host DOCKER_HOST=$host
# STATE exists before the first docker call so the CLI never reads ~/.docker.
STATE=$(mktemp -d "${ORIG_TMP%/}/atlas-it-state.XXXXXX") || die 2 "cannot create state dir under $ORIG_TMP"
export DOCKER_CONFIG=$STATE/docker-config
mkdir -p "$DOCKER_CONFIG"

# ---- 13. Exit handling (defined early so every exit path cleans up) -------
dump_diagnostics() {
	local id f
	log "--- diagnostics (read-only) ---"
	dk ps -a || true
	dk network ls || true
	for id in $(printf '%s\n' "$INIT_IDS" | sed -n 's/^container //p'); do
		dk logs --tail 100 "$id" 2>&1 || true
	done
	for f in "$RUN_DIR"/test-*.log; do
		[ -f "$f" ] && { log "--- tail of $f ---"; tail -n 60 "$f"; }
	done
}

# stop_child: TERM the running child tree, wait up to 10s, then KILL.
stop_child() {
	local i=0
	if [ -n "$TAIL_PID" ]; then kill "$TAIL_PID" 2>/dev/null; wait "$TAIL_PID" 2>/dev/null; fi
	TAIL_PID=''
	[ -n "$CHILD_PID" ] || return 0
	log "stopping child process $CHILD_PID"
	kill_tree "$CHILD_PID"
	while kill -0 "$CHILD_PID" 2>/dev/null && [ "$i" -lt 10 ]; do
		sleep 1
		i=$((i + 1))
	done
	kill_tree "$CHILD_PID" KILL
	wait "$CHILD_PID" 2>/dev/null
	CHILD_PID=''
}

# remove_init_ids: remove ONLY recorded init IDs, after re-verifying the
# daemon. Label check is defence in depth: atlas-proxy carries
# atlas.proxy=true (internal/docker/proxy_init.go), atlas-network
# atlas.managed=true. Container first (it is attached to the network).
remove_init_ids() {
	local id labels
	labels=$(dk info --format '{{.ID}}{{range .Labels}}
{{.}}{{end}}' 2>/dev/null)
	if [ "$(printf '%s\n' "$labels" | sed -n 1p)" != "$DAEMON_ID" ] ||
		! printf '%s\n' "$labels" | grep -Fxq "$MARKER"; then
		log "refusing cleanup: daemon ID/marker changed; NOT removing: $(ids_inline)"
		return
	fi
	for id in $(printf '%s\n' "$INIT_IDS" | sed -n 's/^container //p'); do
		if [ "$(dk container inspect --format '{{index .Config.Labels "atlas.proxy"}}' "$id" 2>/dev/null)" != true ]; then
			log "skip container $id: not labeled atlas.proxy=true"
		elif dk rm -f "$id" >/dev/null; then
			log "removed container $id"
		else
			log "WARNING: failed to remove container $id"
		fi
	done
	for id in $(printf '%s\n' "$INIT_IDS" | sed -n 's/^network //p'); do
		if [ "$(dk network inspect --format '{{index .Labels "atlas.managed"}}' "$id" 2>/dev/null)" != true ]; then
			log "skip network $id: not labeled atlas.managed=true"
		elif dk network rm "$id" >/dev/null; then
			log "removed network $id"
		else
			log "WARNING: failed to remove network $id"
		fi
	done
}

# leak_check: print new IDs (after - before - init IDs); return 1 if any.
leak_check() {
	local leaks
	snapshot "$STATE/after.txt" || return 0
	# '#none#' keeps the pattern file non-empty.
	{ printf '%s' "$INIT_IDS"; echo '#none#'; } >"$STATE/init.txt"
	leaks=$(comm -13 "$STATE/before.txt" "$STATE/after.txt" | grep -Fxv -f "$STATE/init.txt" || true)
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
	# An interrupted or failed init may have created resources before
	# its IDs were recorded; record them now (only IDs absent from the
	# pre-run snapshot).
	if [ "$INIT_STARTED" -eq 1 ] && [ "$INIT_RECORDED" -eq 0 ] && [ "$SNAPSHOT" -eq 1 ]; then
		record_init_ids
	fi
	if [ -n "$DAEMON_ID" ]; then
		printf '\n==== atlas integration summary ====\n'
		printf 'daemon:   %s (%s)\ntier:     %s\n' "$DAEMON_ID" "$name" "$TIER"
		printf '%s' "$SUMMARY"
		if [ "$SNAPSHOT" -eq 1 ] && ! leak_check; then
			rc=4
			printf 'result:   FAIL (leak, exit 4)\n'
		elif [ "$rc" -eq 0 ]; then
			printf 'result:   PASS\n'
		else
			printf 'result:   FAIL (exit %s)\n' "$rc"
		fi
		[ "$rc" -ne 0 ] && dump_diagnostics
	fi
	if [ "$KEEP" -eq 1 ]; then
		log "--keep: left RUN_DIR=${RUN_DIR:-<none>} STATE=$STATE"
		[ -n "$INIT_IDS" ] && log "--keep: left init resources:" && printf '%s' "$INIT_IDS"
		exit "$rc"
	fi
	[ -n "$INIT_IDS" ] && [ -n "$DAEMON_ID" ] && remove_init_ids
	case $RUN_DIR in */atlas-it.*) rm -rf "$RUN_DIR" ;; esac
	case $STATE in */atlas-it-state.*) rm -rf "$STATE" ;; esac
	exit "$rc"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

ids_inline() { printf '%s' "$INIT_IDS" | tr '\n' ' '; }

# ---- 3. Daemon identity guard (one read-only `docker info`) ---------------
info=$(dk info --format '{{.ID}}
{{.Name}}
{{.ServerVersion}}
{{.OperatingSystem}}{{range .Labels}}
{{.}}{{end}}' 2>"$STATE/info.err") || die 3 "refusing: cannot reach daemon at $host: $(cat "$STATE/info.err")"
id=$(printf '%s\n' "$info" | sed -n 1p)
name=$(printf '%s\n' "$info" | sed -n 2p)
version=$(printf '%s\n' "$info" | sed -n 3p)
os=$(printf '%s\n' "$info" | sed -n 4p)
log "daemon: id=$id name=$name version=$version os=$os host=$host"
[ -n "$id" ] || die 3 "refusing: daemon reported an empty ID"
if [ "$name" = docker-desktop ] || [ "$os" = 'Docker Desktop' ]; then
	die 3 "refusing: $name ($os) is Docker Desktop; integration tests never run against it"
fi
printf '%s\n' "$info" | sed '1,4d' | grep -Fxq "$MARKER" ||
	die 3 "refusing: daemon $name ($id) lacks engine label $MARKER"
DAEMON_ID=$id
export ATLAS_TEST_DAEMON_ID=$id
dk version --format 'docker CLI {{.Client.Version}} (API {{.Client.APIVersion}}), server {{.Server.Version}} (API {{.Server.APIVersion}})' || true

# ---- 4. Namespace preflight: a disposable daemon must start clean ---------
# Every query is checked: a failed listing must not look like "clean".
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
	die 4 "daemon is not clean (listed above); recreate the disposable daemon. Nothing was removed."
fi

# ---- 5. Snapshot (containers, networks, volumes; not images) --------------
snapshot() { # FILE; returns non-zero if any listing fails
	{ dk ps -aq --no-trunc | sed 's/^/container /' &&
		dk network ls -q --no-trunc | sed 's/^/network /' &&
		dk volume ls -q | sed 's/^/volume /'; } >"$1.raw" || return 1
	sort -u "$1.raw" >"$1"
}
snapshot "$STATE/before.txt" || die 3 "resource snapshot failed"
SNAPSHOT=1

# ---- 6. Per-run directories visible to the daemon -------------------------
RUN_DIR=$(mktemp -d "${TMP_ROOT%/}/atlas-it.XXXXXX") ||
	die 2 "cannot create run dir under $TMP_ROOT (ATLAS_TEST_TMP_ROOT must be an existing, writable directory)"
RUN_DIR=$(cd "$RUN_DIR" && pwd -P) || die 2 "cannot resolve run dir $RUN_DIR"
case $RUN_DIR in
*/atlas-it.*) ;;
*) die 2 "refusing: unexpected run dir '$RUN_DIR'" ;;
esac
mkdir -p "$RUN_DIR/tmp" "$RUN_DIR/home" "$RUN_DIR/probe"
export TMPDIR=$RUN_DIR/tmp ATLAS_HOME=$RUN_DIR/home
log "RUN_DIR=$RUN_DIR tier=$TIER"

# ---- 7. Image prerequisite --------------------------------------------------
for img in "$IMAGE" "$COMPAT_IMAGE"; do
	attempt=1
	until with_timeout 300 docker --host "$host" pull --quiet "$img"; do
		[ "$attempt" -ge 3 ] && die 2 "docker pull $img failed 3 times (Docker Hub rate limit? see docs)"
		log "pull failed, retrying in $((attempt * 10))s"
		sleep $((attempt * 10))
		attempt=$((attempt + 1))
	done
	log "image: $(dk image inspect --format '{{index .RepoDigests 0}}' "$img" || echo unknown)"
done

# ---- 8. Bind-mount probe: the daemon must see host paths under RUN_DIR ----
token=$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')
printf '%s' "$token" >"$RUN_DIR/probe/token"
got=$(with_timeout 120 docker --host "$host" run --rm --pull never --network none \
	-v "$RUN_DIR/probe:/p:ro" "$IMAGE" cat /p/token 2>&1) || true
[ "$got" = "$token" ] ||
	die 2 "bind-mount probe failed (got: $got); set ATLAS_TEST_TMP_ROOT under a path shared with the daemon"

# ---- 9. Shared-tier setup: atlas init on the disposable daemon ------------
# record_init_ids: (re)build INIT_IDS from the fixed names, keeping only
# IDs absent from the pre-run snapshot. Read-only.
record_init_ids() {
	local cid nid ids=''
	cid=$(dk container inspect --format '{{.Id}}' "$PROXY_NAME" 2>/dev/null) || cid=''
	nid=$(dk network inspect --format '{{.Id}}' "$NETWORK_NAME" 2>/dev/null) || nid=''
	if [ -n "$cid" ] && ! grep -Fxq "container $cid" "$STATE/before.txt"; then
		ids="${ids}container $cid
"
	fi
	if [ -n "$nid" ] && ! grep -Fxq "network $nid" "$STATE/before.txt"; then
		ids="${ids}network $nid
"
	fi
	INIT_IDS=$ids
	INIT_RECORDED=1
}

# atlas init binds the fixed port; if something already listens there
# (e.g. a dev atlas-proxy forwarded by Colima), readiness tests could hit
# the wrong proxy. Read-only TCP connect, bounded.
check_proxy_port_free() {
	if with_timeout 3 bash -c "exec 3<>/dev/tcp/$PROXY_HOST/$PROXY_PORT" >/dev/null 2>&1; then
		die 2 "$PROXY_HOST:$PROXY_PORT is already accepting connections (dev atlas-proxy?); free it first (lsof -nP -iTCP:$PROXY_PORT -sTCP:LISTEN or ss -ltnp)"
	fi
}

setup_shared() {
	local rc=0
	check_proxy_port_free # again: something may have bound it meanwhile
	go build -o "$RUN_DIR/atlas" ./cmd/atlas || die 2 "go build ./cmd/atlas failed"
	INIT_STARTED=1 # from here on, cleanup records whatever init created
	with_timeout 180 "$RUN_DIR/atlas" init || rc=$?
	record_init_ids
	[ "$rc" -eq 0 ] || die 2 "atlas init failed (exit $rc)"
	ATLAS_PROXY_CONFIG=$ATLAS_HOME/.atlas-local/nginx/default.conf
	[ -f "$ATLAS_PROXY_CONFIG" ] || die 2 "atlas init did not create $ATLAS_PROXY_CONFIG"
	log "init resources: $(ids_inline)"
}

# ---- 10/11. Run a phase and prove it was not vacuous ----------------------
# results FILE: "pkg.TestName STATUS" per top-level test in go test -v
# output. STATUS is PASS, FAIL, SKIP (skip message names the shared-tier
# gate) or SKIPX (any other skip). The skip message is printed indented
# between "=== RUN" and "--- SKIP:" (current Go) or just after it (old Go).
results() {
	awk -v gate="$SHARED_GATE_MSG" 'BEGIN { n = 0; cur = "" }
	     /^=== (RUN|CONT|NAME) / { cur = ($3 ~ /\//) ? "" : $3; next }
	     /^--- (PASS|FAIL|SKIP): / { st[n] = substr($2, 1, length($2) - 1); nm[n] = $3; n++; cur = $3; next }
	     /^[ \t]/ && cur != "" && index($0, gate) > 0 { gated[cur] = 1; next }
	     /^(ok|FAIL)[ \t]+[^ \t]+/ {
	         for (i = 0; i < n; i++) {
	             s = st[i]
	             if (s == "SKIP" && !(nm[i] in gated)) s = "SKIPX"
	             print $2 "." nm[i], s
	         }
	         n = 0; cur = ""; split("", gated)
	     }' "$1"
}

LISTED=''
list_tests() {
	(unset ATLAS_INTEGRATION_TEST ATLAS_INTEGRATION_SHARED ATLAS_PROXY_CONFIG
		# shellcheck disable=SC2086 # PKGS is a list of package patterns
		go test -count=1 -list 'Integration$' $PKGS) >"$RUN_DIR/list.log" 2>&1 ||
		{ cat "$RUN_DIR/list.log" >&2; die 1 "go test -list failed"; }
	awk 'BEGIN { n = 0 }
	     /^Test[^ \t]*$/ { nm[n] = $1; n++; next }
	     /^(ok|FAIL)[ \t]+[^ \t]+/ { for (i = 0; i < n; i++) print $2 "." nm[i]; n = 0 }' \
		"$RUN_DIR/list.log" | sort -u >"$RUN_DIR/listed.txt"
	[ -s "$RUN_DIR/listed.txt" ] || die 1 "go test -list found no integration tests"
	LISTED=$RUN_DIR/listed.txt
}

# run_phase NAME RULE ENV...: RULE is "isolated" or "all" (see header).
# go test runs as a recorded background child (so an interrupt can stop
# it) writing to the log, which is followed live with tail.
run_phase() {
	local phase=$1 rule=$2 rc=0 out
	shift 2
	out=$RUN_DIR/test-$phase.log
	log "phase $phase: $*"
	: >"$out"
	tail -n +1 -f "$out" &
	TAIL_PID=$!
	# shellcheck disable=SC2086 # PKGS is a list of package patterns
	with_timeout 1000 env "$@" go test -count=1 -p 1 -timeout 15m -v -run 'Integration$' $PKGS >"$out" 2>&1 || rc=$?
	sleep 1 # let tail catch up
	kill "$TAIL_PID" 2>/dev/null || true
	wait "$TAIL_PID" 2>/dev/null || true
	TAIL_PID=''
	results "$out" >"$out.res"
	sed -n 's/ PASS$//p' "$out.res" | sort -u >"$out.pass"
	sed -n 's/ SKIPX\{0,1\}$//p' "$out.res" | sort -u >"$out.skip"
	sed -n 's/ SKIPX$//p' "$out.res" | sort -u >"$out.skipx"
	sed -n 's/ FAIL$//p' "$out.res" | sort -u >"$out.fail"
	SUMMARY="${SUMMARY}phase $phase: go test exit $rc, PASS $(wc -l <"$out.pass" | tr -d ' '), SKIP $(wc -l <"$out.skip" | tr -d ' '), FAIL $(wc -l <"$out.fail" | tr -d ' '), listed $(wc -l <"$LISTED" | tr -d ' ')
"
	[ "$rc" -eq 0 ] || { log "phase $phase: go test failed (exit $rc)"; return 1; }
	[ -s "$out.fail" ] && { log "phase $phase: FAIL lines present"; return 1; }
	if [ "$rule" = all ]; then
		[ -s "$out.skip" ] && { log "phase $phase: unexpected SKIP:"; cat "$out.skip"; return 1; }
		diff -u "$LISTED" "$out.pass" >"$out.diff" || {
			log "phase $phase: PASS set != listed set:"
			cat "$out.diff"
			return 1
		}
	else
		[ -s "$out.pass" ] || { log "phase $phase: zero PASS (vacuous run)"; return 1; }
		[ -s "$out.skipx" ] && {
			log "phase $phase: SKIP not caused by the shared-tier gate ($SHARED_GATE_MSG):"
			cat "$out.skipx"
			return 1
		}
		sort -u "$out.pass" "$out.skip" | diff -u "$LISTED" - >"$out.diff" || {
			log "phase $phase: PASS+SKIP set != listed set:"
			cat "$out.diff"
			return 1
		}
	fi
	return 0
}

# ---- Main ------------------------------------------------------------------
TESTS_OK=1
[ "$TIER" = isolated ] || check_proxy_port_free # fail fast, before any test
list_tests
if [ "$TIER" = isolated ] || [ "$TIER" = all ]; then
	run_phase isolated isolated ATLAS_INTEGRATION_TEST=1 || TESTS_OK=0
fi
if [ "$TESTS_OK" -eq 1 ] && { [ "$TIER" = shared ] || [ "$TIER" = all ]; }; then
	setup_shared
	run_phase shared all ATLAS_INTEGRATION_TEST=1 ATLAS_INTEGRATION_SHARED=1 \
		"ATLAS_PROXY_CONFIG=$ATLAS_PROXY_CONFIG" || TESTS_OK=0
fi

# ---- 12. Leak check and summary run in cleanup (also on early exits) ------
[ "$TESTS_OK" -eq 1 ] || exit 1
exit 0
