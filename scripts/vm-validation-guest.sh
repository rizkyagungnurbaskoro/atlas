#!/usr/bin/env bash
# Atlas full-VM validation, GUEST side (release-readiness R-2).
#
# Runs INSIDE the disposable QEMU guest that scripts/vm-validation.sh
# boots on a GitHub-hosted runner, as the cloud image's default user
# (passwordless sudo). It installs Docker, creates the atlas service
# user, installs Atlas under systemd, deploys and deletes apps. NEVER
# run it on a real host or a development machine; it refuses to run
# unless systemd-detect-virt reports a VM and the host driver's marker
# file exists.
#
# Usage: vm-validation-guest.sh PHASE
#   install           Docker Engine, binaries, atlas user, controller.env,
#                     systemd unit, atlas init, enable --now
#   pre-reboot        deploy two apps (named volumes), marker, stop app 2
#   post-reboot       after `systemctl reboot`: everything came back
#   failure-recovery  failed redeploy, SIGKILL during a redeploy, rollback,
#                     graceful systemctl stop, logs
#   cleanup           delete the apps; volumes are kept
#   collect           write artifacts.tar.gz (never fails)
#
# Layout under $HOME/atlas-vm (copied in by the host driver):
#   dist/                     scripts/build.sh output and SHA256SUMS
#   docs/install.md, docs/runtime.md   the documents under test
#   scripts/                  this script
#   private/token             API token (0600); install moves it into
#                             /etc/atlas/controller.env and removes it
#   config.env                DOCKER_APT_VERSION=, TIME_FACTOR=
#   .disposable-vm            marker written by the host driver
#
# The commands under test are EXTRACTED from docs/install.md and
# docs/runtime.md (fenced blocks after fixed anchor lines) and executed
# as written, so documentation drift fails this run.
#
# Output: RESULT|PASS|<id>|<detail>, RESULT|INFO|... and, on the first
# failure, RESULT|FAIL|<id>|<detail> followed by exit 1. The host driver
# turns these lines into the summary table. The API token is never
# printed and never put on a command line (curl reads it from a 0600
# header file, controller.env is written with the printf builtin).
set -euo pipefail
export LC_ALL=C
umask 022

readonly BASE="$HOME/atlas-vm"
readonly DOCS="$BASE/docs"
readonly PRIV="$BASE/private"
readonly OUT="$BASE/out"
readonly STATE_FILE="$BASE/state.env"
readonly IMAGE='nginx:1.30-alpine@sha256:8eb2b5540eae779603cc3db84b3986a15ecb5308b54303146eee9837c137b51a' # internal/docker atlasProxyImage
readonly APP1='vmweb'
readonly APP2='vmstopped'
readonly VOL1='vmweb-data'
readonly VOL2='vmstopped-data'
readonly PORT1=18081
readonly PORT2=18082
readonly PROXY_URL='http://127.0.0.1:8080'
readonly CONTROLLER_URL='http://127.0.0.1:9000'
readonly MARKER_FILE='/data/atlas-vm-marker'
readonly UNIT='atlas-controller.service'
readonly TIMEOUT_STOP_SEC=90 # the documented unit's TimeoutStopSec
# Docker's Ubuntu apt repository signing key
# (https://docs.docker.com/engine/install/ubuntu/).
readonly DOCKER_GPG_FPR='9DC858229FC7DD38854AE2D88D81803C0EBFCD88'
readonly MIN_DOCKER_MAJOR=28

# Anchors: the line after which the Nth fenced block is the command
# under test. Changing these lines in the docs fails the run loudly.
readonly A_CHECKSUMS='## Verify the checksums'
readonly A_INSTALL='## Install'
readonly A_USER_INSTALL='1. Create the `atlas` service user'
readonly A_INIT='2. Initialize the infrastructure'
readonly A_TOKEN='4. Check it with `atlas apps list`'
readonly A_USER_RUNTIME='Create a dedicated system user and give it Docker access:'
readonly A_ENV='`/etc/atlas/controller.env` (mode `0600`):'
readonly A_UNIT='`/etc/systemd/system/atlas-controller.service`:'
readonly TOKEN_PLACEHOLDER='ATLAS_API_TOKEN=<64 hex characters>'

log() { printf 'vm-guest: %s\n' "$*"; }
step() { printf '\nvm-guest: ==== %s ====\n' "$*"; }
clean() { printf '%s' "$*" | tr '|\n' '/ '; }
pass() { printf 'RESULT|PASS|%s|%s\n' "$1" "$(clean "$2")"; }
info() { printf 'RESULT|INFO|%s|%s\n' "$1" "$(clean "$2")"; }
fail() {
	printf 'RESULT|FAIL|%s|%s\n' "$1" "$(clean "$2")"
	exit 1
}
die() {
	printf 'vm-guest: error: %s\n' "$*" >&2
	exit 2
}

# root: every privileged command (non-interactive sudo).
root() { sudo -n "$@"; }
# dk: read-only diagnosis and assertions through the docker CLI, bounded.
dk() { timeout --kill-after=10 120 sudo -n docker "$@"; }

# ---- Guards -------------------------------------------------------------------
[ "$#" -eq 1 ] || die "usage: $0 install|pre-reboot|post-reboot|failure-recovery|cleanup|collect"
PHASE=$1
[ -f "$BASE/.disposable-vm" ] || die "refusing: $BASE/.disposable-vm is missing; this script only runs in the VM booted by scripts/vm-validation.sh"
virt=$(systemd-detect-virt --vm 2>/dev/null || true)
case $virt in
'' | none) die "refusing: systemd-detect-virt --vm reports '${virt:-none}'; this script only runs inside a disposable VM" ;;
esac
mkdir -p "$OUT"
(umask 077 && mkdir -p "$PRIV")

DOCKER_APT_VERSION=$(sed -n 's/^DOCKER_APT_VERSION=//p' "$BASE/config.env" 2>/dev/null | tail -n 1)
TIME_FACTOR=$(sed -n 's/^TIME_FACTOR=//p' "$BASE/config.env" 2>/dev/null | tail -n 1)
case $TIME_FACTOR in '' | *[!0-9]*) TIME_FACTOR=1 ;; esac
case $DOCKER_APT_VERSION in *[!0-9A-Za-z.:~+-]*) die "invalid DOCKER_APT_VERSION" ;; esac
# t SECS: a wait bound scaled for slow (TCG) guests.
t() { printf '%s' $(($1 * TIME_FACTOR)); }

# ---- State shared between phases (no secrets) ----------------------------------
state_set() { printf '%s=%s\n' "$1" "$2" >>"$STATE_FILE"; }
state_get() {
	local v
	v=$(sed -n "s/^$1=//p" "$STATE_FILE" 2>/dev/null | tail -n 1)
	if [ -z "$v" ]; then
		# Called in $(...): report on stderr, not into the variable.
		printf 'RESULT|FAIL|state|no %s recorded by an earlier phase\n' "$1" >&2
		exit 1
	fi
	printf '%s' "$v"
}

# ---- Documentation blocks --------------------------------------------------------
# extract_block FILE ANCHOR N: print the Nth fenced code block after the
# first line containing ANCHOR (fixed string), without the fence lines
# and with the fence's indentation removed (blocks inside list items).
extract_block() {
	awk -v anchor="$2" -v want="$3" '
		!found { if (index($0, anchor) > 0) found = 1; next }
		{
			line = $0
			sub(/^[ \t]+/, "", line)
			if (!fence && line ~ /^```/) {
				n++; fence = 1
				match($0, /^[ \t]*/); ind = RLENGTH
				next
			}
			if (fence && line ~ /^```[ \t]*$/) {
				fence = 0
				if (n == want) exit
				next
			}
			if (fence && n == want) print substr($0, ind + 1)
		}' "$1"
}

# doc_block NAME FILE ANCHOR N [EXCLUDE_ERE]: extract a block into
# $OUT/doc-NAME.sh (optionally dropping lines matching EXCLUDE_ERE) and
# print it. Fails when the block is missing or empty.
doc_block() {
	local name=$1 file=$2 anchor=$3 n=$4 exclude=${5:-}
	extract_block "$file" "$anchor" "$n" >"$OUT/doc-$name.raw"
	if [ -n "$exclude" ]; then
		grep -Ev -- "$exclude" "$OUT/doc-$name.raw" >"$OUT/doc-$name.sh" || true
	else
		cp "$OUT/doc-$name.raw" "$OUT/doc-$name.sh"
	fi
	grep -q '[^[:space:]]' "$OUT/doc-$name.sh" ||
		fail "doc-$name" "no fenced block $n after '$anchor' in ${file#"$BASE"/}"
	log "commands from ${file#"$BASE"/} (block $n after '$anchor'):"
	sed 's/^/    doc> /' "$OUT/doc-$name.sh"
}

# run_doc NAME SECS: run $OUT/doc-NAME.sh with bash -euo pipefail in the
# current directory, output to $OUT/doc-NAME.out (and echoed).
run_doc() {
	local name=$1 secs=$2 rc=0
	timeout --kill-after=10 "$secs" bash -euo pipefail "$OUT/doc-$name.sh" >"$OUT/doc-$name.out" 2>&1 || rc=$?
	sed 's/^/    | /' "$OUT/doc-$name.out"
	return "$rc"
}

# load_token: install.md First run step 4, sourced as written (it
# exports ATLAS_API_TOKEN from the 0600 env file and runs
# `atlas apps list`). Writes the curl header file.
load_token() {
	doc_block token "$DOCS/install.md" "$A_TOKEN" 1
	# shellcheck source=/dev/null
	. "$OUT/doc-token.sh" >"$OUT/doc-token.out" 2>&1 || true
	sed 's/^/    | /' "$OUT/doc-token.out"
	case ${ATLAS_API_TOKEN:-} in
	*[!0-9a-f]* | '') fail token "install.md step 4 did not export a hex ATLAS_API_TOKEN" ;;
	esac
	[ "${#ATLAS_API_TOKEN}" -eq 64 ] || fail token "ATLAS_API_TOKEN from controller.env is not 64 characters"
	(umask 077 && printf 'Authorization: Bearer %s\n' "$ATLAS_API_TOKEN" >"$PRIV/auth.header")
}

# ---- CLI and HTTP helpers --------------------------------------------------------
# cli LABEL SECS ARGS...: run the atlas CLI; output in $OUT/LABEL.out.
cli() {
	local label=$1 secs=$2 rc=0
	shift 2
	timeout --kill-after=10 "$secs" /usr/local/bin/atlas "$@" >"$OUT/$label.out" 2>&1 || rc=$?
	sed 's/^/    | /' "$OUT/$label.out"
	return "$rc"
}

expect() { # LABEL ERE ID
	grep -Eq -- "$2" "$OUT/$1.out" || fail "$3" "output of '$1' lacks a line matching: $2"
}

container_id_from() { # LABEL [FIELD]
	sed -n "s/^${2:-Container ID}: *\\([0-9a-f]\\{12,64\\}\\)\$/\\1/p" "$OUT/$1.out" | head -n 1
}

same_id() {
	[ "${#1}" -ge 12 ] && [ "${#2}" -ge 12 ] || return 1
	case $1 in "$2"*) return 0 ;; esac
	case $2 in "$1"*) return 0 ;; esac
	return 1
}

# http_code HOST: GET / through atlas-proxy with Host HOST ("000" when
# the connection fails). Loopback only, no curlrc, no HTTP proxy.
http_code() {
	curl -q --noproxy '*' -sS -o /dev/null -w '%{http_code}' --max-time 5 -H "Host: $1" \
		"$PROXY_URL/" 2>/dev/null || true
}

wait_http() { # WANT HOST SECS ID
	local i=0 got=''
	while [ "$i" -lt "$3" ]; do
		got=$(http_code "$2")
		if [ "$got" = "$1" ]; then
			log "proxy: Host $2 -> $got (${i}s)"
			return 0
		fi
		sleep 1
		i=$((i + 1))
	done
	fail "$4" "proxy: Host $2 answered '$got' for $3s, want $1"
}

# controller_code PATH [CURL ARGS...]: HTTP status from the Controller;
# body in $OUT/body.out.
controller_code() {
	local path=$1
	shift
	curl -q --noproxy '*' -sS -o "$OUT/body.out" -w '%{http_code}' --max-time 10 "$@" \
		"$CONTROLLER_URL$path" 2>/dev/null || true
}

# wait_controller SECS ID: the Controller listens and enforces auth
# (401 without a token).
wait_controller() {
	local i=0 code=''
	while [ "$i" -lt "$1" ]; do
		code=$(controller_code /apps)
		if [ "$code" = 401 ]; then
			log "controller answers (401 without a token) after ${i}s"
			return 0
		fi
		sleep 1
		i=$((i + 1))
	done
	fail "$2" "controller did not answer on $CONTROLLER_URL within $1s (last HTTP '$code')"
}

unit_prop() { systemctl show -p "$2" --value "$1"; }

journal_since() { # EPOCH: controller journal since EPOCH, message only
	root journalctl -u "$UNIT" --since "@$1" -o cat --no-pager 2>/dev/null || true
}

app_full_id() { # NAME: full ID; fails unless labeled atlas.managed=true atlas.app=NAME
	local cid lbl
	cid=$(dk container inspect --format '{{.Id}}' "$1" 2>/dev/null) || cid=''
	[ -n "$cid" ] || return 1
	lbl=$(dk container inspect --format '{{index .Config.Labels "atlas.managed"}} {{index .Config.Labels "atlas.app"}}' "$cid") || return 1
	[ "$lbl" = "true $1" ] || return 1
	printf '%s' "$cid"
}

read_marker() { # CONTAINER
	dk exec "$1" cat "$MARKER_FILE" 2>/dev/null || true
}

write_spec() { # FILE NAME HOST_PORT CONTAINER_PORT VOLUME TIMEOUT VERSION
	cat >"$1" <<EOF
{
  "name": "$2",
  "image": "$IMAGE",
  "host_port": $3,
  "container_port": $4,
  "memory_mb": 128,
  "cpus": 0.5,
  "env": {"VM_VERSION": "$7"},
  "volumes": [
    {"name": "$5", "container_path": "/data"}
  ],
  "readiness": {"path": "/", "timeout_seconds": $6}
}
EOF
}

assert_no_previous() { # ID
	if dk container inspect "${APP1}_previous" >/dev/null 2>&1; then
		fail "$1" "${APP1}_previous still exists"
	fi
}

# assert_loopback_only ID PORT...: nothing listens on these ports except
# on 127.0.0.1, and the guest's own non-loopback address refuses them.
assert_loopback_only() {
	local id=$1 p addrs guest_ip code
	shift
	guest_ip=$(ip -4 -o addr show scope global | awk '{ sub(/\/.*/, "", $4); print $4; exit }')
	[ -n "$guest_ip" ] || fail "$id" "cannot determine the guest's non-loopback IPv4 address"
	for p in "$@"; do
		addrs=$(ss -Htln | awk -v p=":$p" '{ a = $4; if (substr(a, length(a) - length(p) + 1) == p) print a }')
		if [ -z "$addrs" ]; then
			# No docker-proxy (userland proxy disabled): the curl below
			# still proves the port is closed on the guest's address.
			info "$id" "no listening socket for port $p (no userland proxy)"
		elif printf '%s\n' "$addrs" | grep -qv '^127\.0\.0\.1:'; then
			fail "$id" "port $p listens on a non-loopback address: $(printf '%s ' "$addrs")"
		fi
		code=$(curl -q --noproxy '*' -s -o /dev/null -w '%{http_code}' --max-time 3 "http://$guest_ip:$p/" 2>/dev/null || true)
		[ "$code" = 000 ] || fail "$id" "http://$guest_ip:$p/ answered HTTP $code; it must be unreachable"
	done
	pass "$id" "ports $* listen on 127.0.0.1 only; probed from inside the guest, the guest's own non-loopback address $guest_ip refuses them (no probe from another machine)"
}

apt_get() {
	timeout --kill-after=10 900 sudo -n env DEBIAN_FRONTEND=noninteractive \
		apt-get -o DPkg::Lock::Timeout=300 -q "$@"
}

# ==== install ========================================================================
phase_install() {
	local codename arch fprs server major pkgs attempt rc cli_v ctrl_v pw token line n

	step "guest environment"
	log "os: $(sed -n 's/^PRETTY_NAME=//p' /etc/os-release) kernel: $(uname -r) virt: $virt"
	log "systemd: $(systemctl --version | head -n 1)"
	log "cgroup fs: $(stat -fc %T /sys/fs/cgroup)"
	info guest-os "$(sed -n 's/^PRETTY_NAME=//p' /etc/os-release | tr -d '"'), kernel $(uname -r), cgroup fs $(stat -fc %T /sys/fs/cgroup), virt $virt"

	# install.md only requires "Docker Engine 28.0 or newer"; this uses
	# Docker's official apt repository with its signed key.
	step "Docker Engine from Docker's official apt repository"
	apt_get update || fail docker-install "apt-get update failed"
	apt_get install -y ca-certificates curl gnupg || fail docker-install "installing ca-certificates curl gnupg failed"
	root install -m 0755 -d /etc/apt/keyrings
	root curl -fsSL --retry 3 --max-time 60 https://download.docker.com/linux/ubuntu/gpg -o /etc/apt/keyrings/docker.asc ||
		fail docker-install "cannot download Docker's apt key"
	fprs=$(gpg --batch --show-keys --with-colons /etc/apt/keyrings/docker.asc 2>/dev/null |
		awk -F: '$1 == "pub" { p = 1; next } p && $1 == "fpr" { print $10; p = 0 }')
	[ "$fprs" = "$DOCKER_GPG_FPR" ] ||
		fail docker-apt-key "Docker apt key fingerprint is '$(printf '%s ' "$fprs")', want exactly $DOCKER_GPG_FPR"
	pass docker-apt-key "Docker apt key fingerprint $DOCKER_GPG_FPR"
	root chmod a+r /etc/apt/keyrings/docker.asc
	codename=$(sed -n 's/^UBUNTU_CODENAME=//p' /etc/os-release)
	arch=$(dpkg --print-architecture)
	printf 'deb [arch=%s signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/ubuntu %s stable\n' \
		"$arch" "$codename" | root tee /etc/apt/sources.list.d/docker.list >/dev/null
	apt_get update || fail docker-install "apt-get update with Docker's repository failed"
	log "candidate versions:"
	apt-cache madison docker-ce | head -n 5 | sed 's/^/    /' || true
	pkgs=(docker-ce docker-ce-cli containerd.io)
	if [ -n "$DOCKER_APT_VERSION" ]; then
		pkgs=("docker-ce=$DOCKER_APT_VERSION" "docker-ce-cli=$DOCKER_APT_VERSION" containerd.io)
	fi
	apt_get install -y "${pkgs[@]}" || fail docker-install "apt-get install ${pkgs[*]} failed"
	dpkg-query -W docker-ce docker-ce-cli containerd.io | sed 's/^/    /'
	dk version || fail docker-install "docker version failed"
	server=$(dk version --format '{{.Server.Version}}') || fail docker-install "cannot read the server version"
	major=${server%%.*}
	case $major in '' | *[!0-9]*) fail docker-install "unparsable Docker server version '$server'" ;; esac
	[ "$major" -ge "$MIN_DOCKER_MAJOR" ] || fail docker-install "Docker Engine $server is older than $MIN_DOCKER_MAJOR.0"
	[ "$(systemctl is-enabled docker.service)" = enabled ] || fail docker-install "docker.service is not enabled at boot"
	pass docker-install "Docker Engine $server (docker-ce $(dpkg-query -W -f='${Version}' docker-ce)), docker.service enabled"

	step "install.md: Verify the checksums (Linux line)"
	doc_block checksums "$DOCS/install.md" "$A_CHECKSUMS" 1 '# macOS'
	(cd "$BASE" && run_doc checksums 60) || fail checksums "install.md checksum verification failed"
	pass checksums "sha256sum --check SHA256SUMS: every binary OK"

	step "install.md: Install"
	doc_block install "$DOCS/install.md" "$A_INSTALL" 1
	(cd "$BASE" && run_doc install 60) || fail binaries "install.md Install block failed"
	cli_v=$(/usr/local/bin/atlas version) || fail binaries "atlas version failed"
	ctrl_v=$(/usr/local/bin/atlas-controller --version) || fail binaries "atlas-controller --version failed"
	[ "$cli_v" = "$ctrl_v" ] || fail binaries "CLI and controller versions differ: '$cli_v' vs '$ctrl_v'"
	pass binaries "$cli_v"

	# The order an operator following install.md meets the commands:
	# First run step 1 (user), step 2 (init), step 3 -> runtime.md
	# "Running under systemd", which creates the user again, then
	# controller.env, the unit and enable --now.
	step "install.md First run step 1: atlas service user"
	doc_block user-install "$DOCS/install.md" "$A_USER_INSTALL" 1
	(cd "$HOME" && run_doc user-install 60) || fail service-user "install.md First run step 1 failed"
	pw=$(getent passwd atlas) || fail service-user "user atlas does not exist"
	[ "${pw##*:}" = /usr/sbin/nologin ] || fail service-user "atlas shell is '${pw##*:}', want /usr/sbin/nologin"
	id -nG atlas | tr ' ' '\n' | grep -Fxq docker || fail service-user "atlas is not in the docker group"
	[ "$(root stat -c '%a %U %G' /var/lib/atlas)" = '750 atlas atlas' ] || fail service-user "/var/lib/atlas is not 0750 atlas:atlas"
	pass service-user "system user atlas (nologin, groups: $(id -nG atlas)), /var/lib/atlas 0750 atlas:atlas"

	step "install.md First run step 2: atlas init as the atlas user"
	doc_block init "$DOCS/install.md" "$A_INIT" 1
	attempt=1
	until (cd "$HOME" && run_doc init "$(t 300)"); do
		# The only expected transient failure is the Docker Hub pull.
		[ "$attempt" -ge 3 ] && fail atlas-init "atlas init failed 3 times"
		log "atlas init failed (attempt $attempt); retrying in $((attempt * 15))s"
		sleep $((attempt * 15))
		attempt=$((attempt + 1))
	done
	cp "$OUT/doc-init.out" "$OUT/init-first.out"
	(cd "$HOME" && run_doc init "$(t 180)") || fail atlas-init "second atlas init (idempotency) failed"
	grep -q 'Existing Atlas proxy detected$' "$OUT/doc-init.out" ||
		fail atlas-init "second atlas init did not report 'Existing Atlas proxy detected'"
	grep -q '^Warning:' "$OUT/doc-init.out" && fail atlas-init "atlas init printed a Warning: line on a fresh install"
	[ "$(dk container inspect --format '{{.State.Running}} {{index .Config.Labels "atlas.proxy"}} {{.HostConfig.RestartPolicy.Name}} {{.Config.Image}}' atlas-proxy)" = "true true unless-stopped $IMAGE" ] ||
		fail atlas-init "atlas-proxy is not running, labeled, unless-stopped and on the pinned image"
	[ "$(dk port atlas-proxy 80/tcp)" = '127.0.0.1:8080' ] || fail atlas-init "atlas-proxy does not publish exactly 127.0.0.1:8080"
	[ "$(root stat -c '%a %U' /var/lib/atlas/.atlas-local/nginx/default.conf)" = '644 atlas' ] ||
		fail atlas-init "default.conf is not 0644 and owned by atlas"
	wait_http 404 unknown-host.localhost "$(t 30)" atlas-init
	state_set PROXY_ID "$(dk container inspect --format '{{.Id}}' atlas-proxy)"
	pass atlas-init "atlas-proxy running (pinned image, unless-stopped, 127.0.0.1:8080); second init is a no-op"

	# install.md First run step 3 -> runtime.md "Running under systemd".
	step "runtime.md Running under systemd: user, ATLAS_HOME, /etc/atlas, controller.env"
	doc_block user-runtime "$DOCS/runtime.md" "$A_USER_RUNTIME" 1
	(cd "$HOME" && run_doc user-runtime 60) ||
		fail service-user-systemd "runtime.md user block failed after install.md step 1 (not re-runnable?)"
	[ "$(root stat -c '%a %U %G' /etc/atlas)" = '750 root root' ] || fail service-user-systemd "/etc/atlas is not 0750 root:root"
	[ "$(root stat -c '%a %U %G' /etc/atlas/controller.env)" = '600 atlas atlas' ] ||
		fail service-user-systemd "/etc/atlas/controller.env is not 0600 atlas:atlas"
	pass service-user-systemd "runtime.md user block re-ran cleanly after install.md step 1; /etc/atlas 0750, controller.env 0600"

	step "runtime.md: controller.env (API token, mode 0600)"
	doc_block env "$DOCS/runtime.md" "$A_ENV" 1
	n=$(grep -cFx -- "$TOKEN_PLACEHOLDER" "$OUT/doc-env.sh" || true)
	[ "$n" = 1 ] || fail controller-env "runtime.md controller.env block has $n '$TOKEN_PLACEHOLDER' lines, want 1"
	token=$(cat "$PRIV/token") || fail controller-env "no token from the host driver"
	case $token in *[!0-9a-f]* | '') fail controller-env "the host driver's token is not hex" ;; esac
	[ "${#token}" -eq 64 ] || fail controller-env "the host driver's token is not 64 characters"
	while IFS= read -r line || [ -n "$line" ]; do
		if [ "$line" = "$TOKEN_PLACEHOLDER" ]; then
			printf 'ATLAS_API_TOKEN=%s\n' "$token"
		else
			printf '%s\n' "$line"
		fi
	done <"$OUT/doc-env.sh" | root tee /etc/atlas/controller.env >/dev/null
	token=''
	rm -f "$PRIV/token"
	[ "$(root stat -c '%a %U %G' /etc/atlas/controller.env)" = '600 atlas atlas' ] ||
		fail controller-env "/etc/atlas/controller.env is not 0600 atlas:atlas"
	[ "$(root grep -c '^ATLAS_API_TOKEN=[0-9a-f]\{64\}$' /etc/atlas/controller.env)" = 1 ] ||
		fail controller-env "controller.env has no single 64-hex ATLAS_API_TOKEN line"
	pass controller-env "controller.env 0600 atlas:atlas with a random 64-hex token (not printed)"
	# Re-running the documented user block must keep the token.
	(cd "$HOME" && run_doc user-runtime 60) || fail controller-env "re-running the runtime.md user block failed"
	[ "$(root grep -c '^ATLAS_API_TOKEN=[0-9a-f]\{64\}$' /etc/atlas/controller.env)" = 1 ] ||
		fail controller-env "re-running the runtime.md user block truncated controller.env"
	pass doc-rerun "runtime.md user block is re-runnable and keeps controller.env"

	step "runtime.md: systemd unit (verbatim)"
	doc_block unit "$DOCS/runtime.md" "$A_UNIT" 1
	root install -m 0644 "$OUT/doc-unit.sh" /etc/systemd/system/atlas-controller.service
	log "unit sha256: $(sha256sum "$OUT/doc-unit.sh" | cut -d' ' -f1)"
	root systemd-analyze verify /etc/systemd/system/atlas-controller.service 2>&1 | sed 's/^/    verify: /' || true
	for line in 'After=docker.service' 'Restart=on-failure' "TimeoutStopSec=$TIMEOUT_STOP_SEC" 'User=atlas'; do
		grep -Fxq -- "$line" "$OUT/doc-unit.sh" || fail systemd-unit "documented unit lacks '$line'"
	done
	pass systemd-unit "installed verbatim from runtime.md (sha256 $(sha256sum "$OUT/doc-unit.sh" | cut -c1-12))"

	step "runtime.md: daemon-reload, enable --now"
	doc_block enable "$DOCS/runtime.md" "$A_UNIT" 2
	(cd "$HOME" && run_doc enable 120) || fail systemd-enable "runtime.md enable block failed"
	wait_controller "$(t 60)" systemd-enable
	[ "$(systemctl is-enabled "$UNIT")" = enabled ] || fail systemd-enable "$UNIT is not enabled"
	[ "$(systemctl is-active "$UNIT")" = active ] || fail systemd-enable "$UNIT is not active"
	pass systemd-enable "$UNIT enabled and active as $(unit_prop "$UNIT" User), MainPID $(unit_prop "$UNIT" MainPID)"

	step "mandatory authentication"
	load_token
	journal_since 0 >"$OUT/journal-install.log"
	grep -Fq 'auth=enabled' "$OUT/journal-install.log" || fail auth "controller journal lacks 'auth=enabled'"
	grep -Fq 'API authentication enabled' "$OUT/journal-install.log" || fail auth "controller journal lacks 'API authentication enabled'"
	grep -Fq 'Atlas Controller listening on 127.0.0.1:9000' "$OUT/journal-install.log" || fail auth "controller journal lacks the listen line"
	[ "$(controller_code /apps)" = 401 ] || fail auth "request without a token was not answered 401"
	(umask 077 && printf 'Authorization: Bearer %s\n' "$(openssl rand -hex 32)" >"$PRIV/wrong.header")
	[ "$(controller_code /apps -H "@$PRIV/wrong.header")" = 401 ] || fail auth "request with a wrong token was not answered 401"
	[ "$(controller_code /apps -H "@$PRIV/auth.header")" = 200 ] || fail auth "request with the token was not answered 200"
	cli list0 30 apps list || fail auth "atlas apps list with the token failed"
	expect list0 '^No Atlas-managed applications found\.$' auth
	pass auth "no token -> 401, wrong token -> 401, token -> 200; journal: auth=enabled"

	assert_loopback_only loopback-install 8080 9000
}

# ==== pre-reboot =====================================================================
phase_pre_reboot() {
	local id1 id2 marker
	load_token

	step "deploy $APP1 with named volume $VOL1"
	write_spec "$OUT/spec1.json" "$APP1" "$PORT1" 80 "$VOL1" 30 1
	cli deploy1 "$(t 500)" apps deploy --file "$OUT/spec1.json" || fail deploy "atlas apps deploy $APP1 exited non-zero"
	expect deploy1 '^Readiness: +ready$' deploy
	expect deploy1 "^URL: +http://$APP1\\.localhost:8080\$" deploy
	id1=$(app_full_id "$APP1") || fail deploy "$APP1 is missing or not labeled atlas.managed=true atlas.app=$APP1"
	same_id "$(container_id_from deploy1)" "$id1" || fail deploy "deploy printed another container ID than $id1"
	[ "$(dk port "$APP1" 80/tcp)" = "127.0.0.1:$PORT1" ] || fail deploy "$APP1 does not publish exactly 127.0.0.1:$PORT1"
	[ "$(dk container inspect --format '{{.HostConfig.RestartPolicy.Name}}' "$id1")" = unless-stopped ] ||
		fail deploy "$APP1 restart policy is not unless-stopped"
	wait_http 200 "$APP1.localhost" "$(t 60)" route
	pass deploy "$APP1 deployed (Readiness: ready), 127.0.0.1:$PORT1, unless-stopped"
	pass route "Host $APP1.localhost via 127.0.0.1:8080 -> 200"

	step "write a marker into $VOL1"
	marker="atlas-vm-$(od -An -N8 -tx1 /dev/urandom | tr -d ' \n')"
	dk exec "$id1" sh -c 'printf %s "$1" >"$2"' sh "$marker" "$MARKER_FILE" || fail marker "cannot write the marker"
	[ "$(read_marker "$id1")" = "$marker" ] || fail marker "marker does not read back"
	state_set ID1 "$id1"
	state_set MARKER "$marker"
	pass marker "marker written to $VOL1:$MARKER_FILE"

	step "deploy $APP2, then stop it deliberately"
	write_spec "$OUT/spec2.json" "$APP2" "$PORT2" 80 "$VOL2" 30 1
	cli deploy2 "$(t 500)" apps deploy --file "$OUT/spec2.json" || fail deliberate-stop "atlas apps deploy $APP2 exited non-zero"
	expect deploy2 '^Readiness: +ready$' deliberate-stop
	id2=$(app_full_id "$APP2") || fail deliberate-stop "$APP2 is missing or not labeled"
	wait_http 200 "$APP2.localhost" "$(t 60)" deliberate-stop
	cli stop2 270 apps stop "$APP2" || fail deliberate-stop "atlas apps stop $APP2 failed"
	expect stop2 '^Status: +stopped$' deliberate-stop
	[ "$(dk container inspect --format '{{.State.Status}}' "$id2")" = exited ] || fail deliberate-stop "$APP2 is not exited after stop"
	wait_http 404 "$APP2.localhost" "$(t 40)" deliberate-stop
	state_set ID2 "$id2"
	pass deliberate-stop "$APP2 deployed, then stopped with atlas apps stop (exited; route 404)"

	cli list1 30 apps list || fail pre-reboot "atlas apps list failed"
	state_set BOOT_ID "$(cat /proc/sys/kernel/random/boot_id)"
	state_set CTRL_PID "$(unit_prop "$UNIT" MainPID)"
	assert_loopback_only loopback-apps 8080 9000 "$PORT1"
}

# ==== post-reboot ====================================================================
phase_post_reboot() {
	local i=0 boots docker_ts ctrl_ts id1 marker id2 state code ok nrestarts proxy_id order first_attempt

	step "the guest rebooted"
	[ "$(cat /proc/sys/kernel/random/boot_id)" != "$(state_get BOOT_ID)" ] || fail reboot-guest "boot_id unchanged: the guest did not reboot"
	boots=$(root journalctl --list-boots --no-pager 2>/dev/null | grep -c . || true)
	log "journal boots:"
	root journalctl --list-boots --no-pager | sed 's/^/    /' || true
	pass reboot-guest "new boot_id; journal lists $boots boots"

	step "Docker and the controller came back under systemd"
	while [ "$i" -lt "$(t 180)" ]; do
		if [ "$(systemctl is-active docker.service)" = active ] && [ "$(systemctl is-active "$UNIT")" = active ]; then
			break
		fi
		sleep 1
		i=$((i + 1))
	done
	[ "$(systemctl is-active docker.service)" = active ] || fail docker-after-reboot "docker.service is $(systemctl is-active docker.service || true)"
	pass docker-after-reboot "docker.service active (enabled: $(systemctl is-enabled docker.service))"
	[ "$(systemctl is-active "$UNIT")" = active ] || fail controller-after-reboot "$UNIT is $(systemctl is-active "$UNIT" || true)"
	docker_ts=$(unit_prop docker.service ActiveEnterTimestampMonotonic)
	ctrl_ts=$(unit_prop "$UNIT" InactiveExitTimestampMonotonic)
	nrestarts=$(unit_prop "$UNIT" NRestarts)
	log "docker.service ActiveEnter=${docker_ts}us, $UNIT InactiveExit=${ctrl_ts}us (monotonic), NRestarts=$nrestarts"
	root journalctl -b -o short-monotonic --no-pager -u docker.service -u "$UNIT" |
		grep -E 'Start(ing|ed)|configuration:|listening|API authentication' | sed 's/^/    /' || true
	case "$docker_ts$ctrl_ts" in *[!0-9]* | '') fail controller-after-reboot "cannot read the unit timestamps" ;; esac
	[ "$docker_ts" -gt 0 ] && [ "$ctrl_ts" -ge "$docker_ts" ] ||
		fail controller-after-reboot "$UNIT started (${ctrl_ts}us) before docker.service was active (${docker_ts}us)"
	# The unit properties above describe the latest activation and can
	# pass trivially after a restart. The journal of this boot (ordered by
	# time) shows the FIRST start attempt: systemd's first
	# "Start(ing|ed) atlas-controller.service" line must come after its
	# first "Started docker.service" line.
	root journalctl -b -o short-monotonic --no-pager -u docker.service -u "$UNIT" >"$OUT/journal-boot2-order.log" 2>/dev/null || true
	order=$(awk '
		d == "" && /systemd\[1\]: Started docker\.service/ { d = NR; dt = $0 }
		c == "" && /systemd\[1\]: Start(ing|ed) atlas-controller\.service/ { c = NR; ct = $0 }
		END {
			if (d == "" || c == "") { print "missing docker=" (d != "") " controller=" (c != ""); exit }
			sub(/\].*/, "", dt); sub(/^\[ */, "", dt); sub(/\].*/, "", ct); sub(/^\[ */, "", ct)
			# Compare the monotonic timestamps, not only the line order.
			print ((c > d && ct + 0 >= dt + 0) ? "after" : "before") " docker_started=" dt "s first_controller_start=" ct "s"
		}' "$OUT/journal-boot2-order.log")
	log "journal order (this boot): $order"
	case $order in
	after*) ;;
	missing*) fail controller-after-reboot "cannot find both systemd start lines in this boot's journal ($order)" ;;
	*) fail controller-after-reboot "the first $UNIT start of this boot came before docker.service started ($order)" ;;
	esac
	wait_controller "$(t 60)" controller-after-reboot
	root journalctl -b -u "$UNIT" -o cat --no-pager >"$OUT/journal-boot2.log" 2>/dev/null || true
	grep -Fq 'API authentication enabled' "$OUT/journal-boot2.log" || fail controller-after-reboot "this boot's journal lacks 'API authentication enabled'"
	pass controller-after-reboot "$UNIT active; first start of this boot after docker.service started (journal: ${order#after }); NRestarts=$nrestarts"
	if [ "$nrestarts" = 0 ]; then
		info controller-boot-restarts "NRestarts=0: the first start after boot succeeded"
	else
		# Record honestly what the failed first attempt logged.
		first_attempt=$(awk '{ print } /Main process exited|Failed with result/ { exit }' "$OUT/journal-boot2.log" | tail -n 8 | tr '\n' ' ')
		info controller-boot-restarts "NRestarts=$nrestarts: the controller was restarted after boot; first attempt logged: $first_attempt"
	fi

	load_token
	cli list2 30 apps list || fail apps-list-after-reboot "atlas apps list failed"
	grep -Eq "^${APP1}[[:space:]].*[[:space:]]running[[:space:]]" "$OUT/list2.out" || fail apps-list-after-reboot "$APP1 is not listed as running"
	grep -Eq "^${APP2}[[:space:]].*[[:space:]]exited[[:space:]]" "$OUT/list2.out" || fail apps-list-after-reboot "$APP2 is not listed as exited"
	pass apps-list-after-reboot "atlas apps list: $APP1 running, $APP2 exited"

	step "proxy, app 1, marker, app 2"
	proxy_id=$(dk container inspect --format '{{.Id}}' atlas-proxy) || fail proxy-after-reboot "atlas-proxy is missing"
	[ "$proxy_id" = "$(state_get PROXY_ID)" ] || fail proxy-after-reboot "atlas-proxy was replaced"
	[ "$(dk container inspect --format '{{.State.Running}}' atlas-proxy)" = true ] || fail proxy-after-reboot "atlas-proxy is not running"
	pass proxy-after-reboot "atlas-proxy running (same container)"

	id1=$(state_get ID1)
	[ "$(dk container inspect --format '{{.State.Running}}' "$id1" 2>/dev/null)" = true ] || fail app-after-reboot "$APP1 ($id1) is not running"
	[ "$(app_full_id "$APP1")" = "$id1" ] || fail app-after-reboot "$APP1 is not the pre-reboot container"
	wait_http 200 "$APP1.localhost" "$(t 120)" app-after-reboot
	pass app-after-reboot "$APP1 running (same container) and 200 through the proxy"

	marker=$(state_get MARKER)
	[ "$(read_marker "$id1")" = "$marker" ] || fail volume-after-reboot "marker in $VOL1 missing or changed"
	pass volume-after-reboot "marker in $VOL1 intact"

	id2=$(state_get ID2)
	state=$(dk container inspect --format '{{.State.Status}} {{.State.Running}}' "$id2" 2>/dev/null) || state=''
	[ "$state" = 'exited false' ] || fail stop-persists "$APP2 is '$state' after the reboot, want 'exited false'"
	code=$(http_code "$APP2.localhost")
	[ "$code" != 200 ] || fail stop-persists "$APP2 answers 200 through the proxy"
	pass stop-persists "$APP2 still stopped after the reboot (proxy answers $code)"

	step "GET /proxy/status with the token"
	ok=0
	i=0
	while [ "$i" -lt "$(t 60)" ]; do
		code=$(controller_code /proxy/status -H "@$PRIV/auth.header")
		if [ "$code" = 200 ] && grep -Eq '"consecutive_failures":0[,}]' "$OUT/body.out" &&
			grep -Eq '"syncing":false' "$OUT/body.out"; then
			ok=1
			break
		fi
		sleep 1
		i=$((i + 1))
	done
	log "proxy status: HTTP $code $(cat "$OUT/body.out")"
	[ "$ok" -eq 1 ] || fail proxy-status "not healthy (want HTTP 200, consecutive_failures 0, syncing false)"
	[ "$(controller_code /proxy/status)" = 401 ] || fail proxy-status "/proxy/status without a token is not 401"
	pass proxy-status "/proxy/status 200, consecutive_failures 0 (401 without the token)"
}

# ==== failure-recovery ===============================================================
wait_candidate() { # SECS PREV_ID BG_PID; sets CAND_ID
	local i=0 prev cand
	CAND_ID=''
	while [ "$i" -lt "$1" ]; do
		kill -0 "$3" 2>/dev/null || fail sigkill-redeploy "redeploy CLI exited before the candidate was running"
		prev=$(dk container inspect --format '{{.Id}}' "${APP1}_previous" 2>/dev/null) || prev=''
		cand=$(dk container inspect --format '{{.Id}} {{.State.Status}}' "$APP1" 2>/dev/null) || cand=''
		if [ "$prev" = "$2" ] && [ -n "$cand" ] && [ "${cand%% *}" != "$2" ] && [ "${cand#* }" = running ]; then
			CAND_ID=${cand%% *}
			log "redeploy in the readiness gate: ${APP1}_previous=$prev, candidate=$CAND_ID (${i}s)"
			return 0
		fi
		sleep 1
		i=$((i + 1))
	done
	fail sigkill-redeploy "no ${APP1}_previous=$2 plus a running candidate within $1s"
}

phase_failure_recovery() {
	local id1 marker rc bg i pid0 nr0 kill_epoch pid1 nr1 hint t0 t1 elapsed got
	load_token
	id1=$(state_get ID1)
	marker=$(state_get MARKER)

	step "redeploy whose candidate never becomes ready (container_port 81, timeout 4s)"
	write_spec "$OUT/spec3.json" "$APP1" "$PORT1" 81 "$VOL1" 4 3
	rc=0
	cli redeploy3 "$(t 660)" apps redeploy --file "$OUT/spec3.json" || rc=$?
	[ "$rc" -eq 1 ] || fail failed-redeploy "exit $rc, want 1 (2 means the previous version was NOT restored)"
	expect redeploy3 '^Previous version restored\.$' failed-redeploy
	[ "$(app_full_id "$APP1")" = "$id1" ] || fail failed-redeploy "$APP1 is not the previous container $id1"
	assert_no_previous failed-redeploy
	[ "$(read_marker "$id1")" = "$marker" ] || fail failed-redeploy "marker changed"
	wait_http 200 "$APP1.localhost" "$(t 30)" failed-redeploy
	pass failed-redeploy "exit 1, 'Previous version restored.', same container, marker intact, 200"

	step "SIGKILL the controller main process during a redeploy readiness gate"
	write_spec "$OUT/spec4.json" "$APP1" "$PORT1" 81 "$VOL1" 60 4
	(timeout --kill-after=10 660 /usr/local/bin/atlas apps redeploy --file "$OUT/spec4.json") \
		>"$OUT/redeploy4.out" 2>&1 </dev/null &
	bg=$!
	wait_candidate "$(t 120)" "$id1" "$bg"
	pid0=$(unit_prop "$UNIT" MainPID)
	nr0=$(unit_prop "$UNIT" NRestarts)
	kill_epoch=$(date +%s)
	# Kill only the main process: that is the scenario (the controller
	# dies, Restart=on-failure brings it back). Plain `systemctl kill -s
	# KILL` (whom=all) fails on Ubuntu 24.04's systemd 255 with "Failed to
	# send signal SIGKILL to auxiliary processes: Invalid argument".
	# --kill-whom= is the systemd >= 252 name of --kill-who=; fall back to
	# kill(1) on MainPID if this systemd rejects it.
	[ -n "$pid0" ] && [ "$pid0" != 0 ] || fail sigkill-redeploy "$UNIT has no MainPID before the kill"
	if root systemctl kill --kill-whom=main --signal=SIGKILL "$UNIT" 2>"$OUT/kill.err"; then
		info sigkill-method "systemctl kill --kill-whom=main --signal=SIGKILL $UNIT"
	else
		log "systemctl kill --kill-whom=main failed: $(cat "$OUT/kill.err"); falling back to kill -KILL MainPID"
		# The rejected call may still have killed the main process; only
		# a process that is still alive and cannot be killed is an error.
		if ! root kill -KILL "$pid0" 2>/dev/null && root kill -0 "$pid0" 2>/dev/null; then
			fail sigkill-redeploy "kill -KILL $pid0 failed"
		fi
		info sigkill-method "kill -KILL MainPID ($pid0); systemctl kill --kill-whom=main was rejected: $(cat "$OUT/kill.err")"
	fi
	i=0
	while kill -0 "$bg" 2>/dev/null && [ "$i" -lt 60 ]; do
		sleep 1
		i=$((i + 1))
	done
	kill -0 "$bg" 2>/dev/null && fail sigkill-redeploy "redeploy CLI still running 60s after the SIGKILL"
	rc=0
	wait "$bg" || rc=$?
	sed 's/^/    | /' "$OUT/redeploy4.out"
	[ "$rc" -eq 2 ] || fail sigkill-redeploy "interrupted redeploy CLI exited $rc, want 2"
	expect redeploy4 "if ${APP1}_previous exists, run: atlas apps rollback $APP1 --yes\$" sigkill-redeploy
	pass sigkill-redeploy "controller SIGKILLed in the gate; CLI exit 2 with the rollback hint"

	i=0
	pid1=''
	nr1=$nr0
	while [ "$i" -lt "$(t 60)" ]; do
		pid1=$(unit_prop "$UNIT" MainPID)
		nr1=$(unit_prop "$UNIT" NRestarts)
		if [ "$(systemctl is-active "$UNIT")" = active ] && [ "$nr1" -gt "$nr0" ] && [ "$pid1" != 0 ] && [ "$pid1" != "$pid0" ]; then
			break
		fi
		sleep 1
		i=$((i + 1))
	done
	[ "$nr1" -gt "$nr0" ] && [ "$pid1" != "$pid0" ] || fail systemd-restart "systemd did not restart $UNIT (NRestarts $nr0 -> $nr1, MainPID $pid0 -> $pid1)"
	wait_controller "$(t 60)" systemd-restart
	journal_since "$kill_epoch" >"$OUT/journal-kill.log"
	grep -Fq 'Scheduled restart job' "$OUT/journal-kill.log" || fail systemd-restart "journal lacks systemd's 'Scheduled restart job'"
	pass systemd-restart "Restart=on-failure: NRestarts $nr0 -> $nr1, MainPID $pid0 -> $pid1 (${i}s)"

	hint="incomplete redeploy of $APP1 (state D5): restore the previous version with \`atlas apps rollback $APP1 --yes\`, or keep the new one with \`atlas apps delete ${APP1}_previous --yes\`"
	i=0
	while [ "$i" -lt 40 ]; do
		journal_since "$kill_epoch" >"$OUT/journal-kill.log"
		grep -Fq -- "$hint" "$OUT/journal-kill.log" && break
		sleep 1
		i=$((i + 1))
	done
	grep -Fq -- "$hint" "$OUT/journal-kill.log" || fail redeploy-hint "journal lacks: $hint"
	pass redeploy-hint "journal: incomplete redeploy of $APP1 (state D5) with the rollback command"

	cli rollback4 270 apps rollback "$APP1" --yes || fail rollback "atlas apps rollback exited non-zero"
	expect rollback4 '^Status: +rolled_back$' rollback
	expect rollback4 '^Readiness: +ready$' rollback
	same_id "$(container_id_from rollback4)" "$id1" || fail rollback "rollback restored another container than $id1"
	same_id "$(container_id_from rollback4 Removed)" "$CAND_ID" || fail rollback "rollback did not remove the candidate $CAND_ID"
	[ "$(app_full_id "$APP1")" = "$id1" ] || fail rollback "$APP1 is not $id1 after the rollback"
	assert_no_previous rollback
	[ "$(read_marker "$id1")" = "$marker" ] || fail rollback "marker changed"
	wait_http 200 "$APP1.localhost" "$(t 30)" rollback
	pass rollback "atlas apps rollback --yes restored $APP1 (same container, marker intact, 200)"

	step "systemctl stop: graceful, within TimeoutStopSec, inactive (not failed)"
	t0=$(date +%s)
	root timeout 150 systemctl stop "$UNIT" || fail graceful-stop "systemctl stop failed or timed out"
	t1=$(date +%s)
	elapsed=$((t1 - t0))
	got="$(systemctl is-active "$UNIT" || true)/$(systemctl is-failed "$UNIT" || true)/$(unit_prop "$UNIT" Result)"
	log "after stop: is-active/is-failed/Result = $got, ${elapsed}s"
	[ "$elapsed" -lt "$TIMEOUT_STOP_SEC" ] || fail graceful-stop "stop took ${elapsed}s (TimeoutStopSec=$TIMEOUT_STOP_SEC)"
	[ "$got" = 'inactive/inactive/success' ] || fail graceful-stop "unit state '$got', want inactive/inactive/success"
	journal_since "$t0" >"$OUT/journal-stop.log"
	grep -Fq 'HTTP server stopped' "$OUT/journal-stop.log" || fail graceful-stop "journal lacks 'HTTP server stopped'"
	wait_http 200 "$APP1.localhost" 10 graceful-stop
	pass graceful-stop "stopped in ${elapsed}s, inactive (Result=success), 'HTTP server stopped'; $APP1 still served"

	root systemctl start "$UNIT" || fail graceful-stop "systemctl start failed"
	wait_controller "$(t 60)" graceful-stop
	cli list3 30 apps list || fail graceful-stop "atlas apps list after the restart failed"

	step "logs"
	cli logs1 30 apps logs "$APP1" || fail logs "atlas apps logs failed"
	expect logs1 '"GET / HTTP/1\.[01]" 200 ' logs
	root journalctl -u "$UNIT" -b -o cat --no-pager >"$OUT/journal-all.log" 2>/dev/null || true
	grep -Fq 'Atlas Controller listening on' "$OUT/journal-all.log" || fail logs "journalctl -u $UNIT lacks the listen line"
	pass logs "atlas apps logs shows the access log; journalctl -u $UNIT has the controller log"
}

# ==== cleanup ========================================================================
phase_cleanup() {
	local lbl marker
	load_token
	marker=$(state_get MARKER)

	step "delete both apps"
	cli stop-final 270 apps stop "$APP1" || fail delete "atlas apps stop $APP1 failed"
	cli delete1 270 apps delete "$APP1" --yes || fail delete "atlas apps delete $APP1 failed"
	expect delete1 '^Status: +deleted$' delete
	cli delete2 270 apps delete "$APP2" --yes || fail delete "atlas apps delete $APP2 failed"
	expect delete2 '^Status: +deleted$' delete
	cli list4 30 apps list || fail delete "atlas apps list failed"
	expect list4 '^No Atlas-managed applications found\.$' delete
	wait_http 404 "$APP1.localhost" "$(t 40)" delete
	pass delete "both apps deleted; list empty; route 404"

	step "volumes are kept"
	for v in "$VOL1:$APP1" "$VOL2:$APP2"; do
		lbl=$(dk volume inspect --format '{{index .Labels "atlas.managed"}} {{index .Labels "atlas.app"}}' "${v%%:*}" 2>/dev/null) ||
			fail volumes-kept "volume ${v%%:*} was removed"
		[ "$lbl" = "true ${v#*:}" ] || fail volumes-kept "volume ${v%%:*} labels are '$lbl'"
	done
	# Read-only check of the data through a throwaway container without a
	# network; the image is already present.
	[ "$(dk run --rm --network none --pull never -v "$VOL1:/d:ro" "$IMAGE" cat /d/atlas-vm-marker 2>/dev/null)" = "$marker" ] ||
		fail volumes-kept "marker in $VOL1 missing after delete"
	pass volumes-kept "$VOL1 and $VOL2 kept with their labels; marker intact"

	[ "$(dk container inspect --format '{{.State.Running}}' atlas-proxy)" = true ] || fail infra-kept "atlas-proxy is not running"
	dk network inspect atlas-network >/dev/null || fail infra-kept "atlas-network is gone"
	[ "$(systemctl is-active "$UNIT")" = active ] || fail infra-kept "$UNIT is not active"
	pass infra-kept "atlas-proxy, atlas-network and $UNIT untouched by delete"
}

# ==== collect ========================================================================
phase_collect() {
	set +e
	local d="$BASE/artifacts"
	rm -rf "$d"
	mkdir -p "$d"
	root journalctl -u docker.service -o short-iso-precise --no-pager >"$d/journal-docker.log" 2>&1
	root journalctl -u "$UNIT" -o short-iso-precise --no-pager >"$d/journal-atlas-controller.log" 2>&1
	root journalctl --list-boots --no-pager >"$d/journal-boots.txt" 2>&1
	root journalctl -b -p warning -o short-iso-precise --no-pager >"$d/journal-warnings-current-boot.log" 2>&1
	{
		systemctl status docker.service "$UNIT" --no-pager -l
		systemctl show "$UNIT" -p ActiveState -p SubState -p Result -p NRestarts -p MainPID \
			-p ExecMainCode -p ExecMainStatus -p InactiveExitTimestamp -p User -p Group
	} >"$d/systemctl.txt" 2>&1
	{
		dk version
		dk info
	} >"$d/docker-version-info.txt" 2>&1
	{
		dk ps -a --no-trunc
		echo
		dk volume ls
		echo
		dk network ls
	} >"$d/docker-ps.txt" 2>&1
	dk inspect atlas-proxy >"$d/docker-inspect-atlas-proxy.json" 2>&1
	dk logs atlas-proxy >"$d/docker-logs-atlas-proxy.log" 2>&1
	dpkg-query -W docker-ce docker-ce-cli containerd.io >"$d/docker-packages.txt" 2>&1
	ss -Htlnp >"$d/listeners.txt" 2>&1
	root iptables -S >"$d/iptables-filter.txt" 2>&1
	root iptables -t nat -S >"$d/iptables-nat.txt" 2>&1
	cp /etc/systemd/system/atlas-controller.service "$d/" 2>/dev/null
	cp "$OUT"/doc-*.sh "$OUT"/*.out "$OUT"/*.log "$d/" 2>/dev/null
	cp "$STATE_FILE" "$d/" 2>/dev/null
	rm -f "$d/body.out"
	tar -C "$BASE" -czf "$BASE/artifacts.tar.gz" artifacts
	ls -la "$d"
	return 0
}

case $PHASE in
install) phase_install ;;
pre-reboot) phase_pre_reboot ;;
post-reboot) phase_post_reboot ;;
failure-recovery) phase_failure_recovery ;;
cleanup) phase_cleanup ;;
collect) phase_collect ;;
*) die "unknown phase '$PHASE'" ;;
esac
log "phase $PHASE done"
