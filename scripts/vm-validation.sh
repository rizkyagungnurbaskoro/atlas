#!/usr/bin/env bash
# Atlas full-VM validation, HOST driver (release-readiness R-2).
#
# Boots a disposable Ubuntu 24.04 VM with QEMU on a GitHub-hosted
# runner, installs Atlas inside it by following docs/install.md and
# docs/runtime.md as written (scripts/vm-validation-guest.sh), reboots
# the whole VM, and verifies that Docker, the controller, the apps and
# Nginx recover. Then it exercises failure recovery and cleanup. The VM
# lives only as long as the runner.
#
# Usage:
#   scripts/vm-validation.sh run      boot, provision, reboot, verify
#   scripts/vm-validation.sh report   scrub the token from the artifacts,
#                                     print the PASS/FAIL summary; exits
#                                     0 only when Overall is PASS
#
# It REFUSES to run anywhere but a GitHub-hosted runner
# (GITHUB_ACTIONS=true, RUNNER_ENVIRONMENT=github-hosted): it installs
# nothing on the host itself, but it is not meant for development
# machines and there is no override.
#
# Prerequisites: scripts/build.sh output in dist/ (verified with
# SHA256SUMS), and qemu-system-x86_64, qemu-img, cloud-localds, ssh,
# curl, gpg on PATH (the workflow installs them).
#
# Environment: DOCKER_APT_VERSION (optional, an apt version string of
# docker-ce, e.g. 5:28.0.4-1~ubuntu.24.04~noble; empty installs the
# newest from Docker's stable channel), VM_WORK_DIR (default
# $RUNNER_TEMP/vm-validation).
#
# Guest image: the dated Ubuntu 24.04 cloud image below, verified
# against that directory's SHA256SUMS, whose OpenPGP signature is
# checked against the hard-coded Ubuntu cloud image signing key
# fingerprint, and against the hard-coded image SHA-256.
#
# Networking: QEMU user-mode networking; the only forwarded port is
# 127.0.0.1:2222 on the runner to the guest's SSH. Nothing else is
# exposed. The SSH key is generated per run.
#
# Exit codes (run): 0 every phase passed, 1 a check failed, 2 usage or
# prerequisite, 3 the VM could not be booted (no QEMU tooling, QEMU did
# not start, no SSH or cloud-init; report Phase 2 BLOCKED, not passed).
# Image signature or checksum mismatches are 1 (FAIL), never BLOCKED. Exit codes (report): 0 Overall PASS, 1 FAIL (a phase
# failed, was interrupted or did not run), 3 BLOCKED, 4 the token was
# found in the artifacts after scrubbing (artifacts removed). The API token is generated here, masked in the GitHub
# log, never printed, and scrubbed from the artifacts by `report`.
set -euo pipefail
export LC_ALL=C

readonly CLOUD_RELEASE='release-20261017'
readonly CLOUD_URL="https://cloud-images.ubuntu.com/releases/noble/$CLOUD_RELEASE"
readonly CLOUD_IMAGE='ubuntu-24.04-server-cloudimg-amd64.img'
readonly CLOUD_IMAGE_SHA256='04e8f2461a16a44e78a370284471f29616cdd9baf1893df25807b71f985b6c94'
# "UEC Image Automatic Signing Key <cdimage@ubuntu.com>", which signs
# cloud-images.ubuntu.com SHA256SUMS.
readonly CLOUD_KEY_FPR='D2EB44626FDDC30B513D5BB71A5D6C4C7DB87C81'
readonly CLOUD_KEY_URL="https://keyserver.ubuntu.com/pks/lookup?op=get&options=mr&search=0x$CLOUD_KEY_FPR"
readonly SSH_PORT=2222
readonly VM_CPUS=2
readonly VM_MEM_MB=3072
readonly VM_DISK_SIZE=16G
readonly GUEST_DIR='atlas-vm' # relative to the guest user's home
readonly GUEST_SCRIPT="$GUEST_DIR/scripts/vm-validation-guest.sh"
readonly PHASES='host-prereqs cloud-image vm-boot payload install pre-reboot reboot post-reboot failure-recovery cleanup'

log() { printf 'vm-host: %s\n' "$*"; }
step() { printf '\nvm-host: ==== %s ====\n' "$*"; }
result() { printf 'RESULT|%s|%s|%s\n' "$1" "$2" "$(printf '%s' "$3" | tr '|\n' '/ ')"; }
die() {
	local code=$1
	shift
	printf 'vm-host: error: %s\n' "$*" >&2
	exit "$code"
}

[ "$#" -eq 1 ] || die 2 "usage: $0 run|report"
MODE=$1
case $MODE in run | report) ;; *) die 2 "usage: $0 run|report" ;; esac

if [ "${GITHUB_ACTIONS:-}" != true ] || [ "${RUNNER_ENVIRONMENT:-}" != github-hosted ]; then
	die 2 "refusing: GITHUB_ACTIONS='${GITHUB_ACTIONS:-}' RUNNER_ENVIRONMENT='${RUNNER_ENVIRONMENT:-}'; this only runs on GitHub-hosted runners"
fi
[ "$(uname -s)" = Linux ] || die 2 "refusing: not Linux"

REPO_ROOT=$(cd "$(dirname "$0")/.." && pwd -P)
readonly REPO_ROOT
WORK=${VM_WORK_DIR:-${RUNNER_TEMP:?RUNNER_TEMP is not set}/vm-validation}
readonly WORK
readonly ART="$WORK/artifacts"
readonly PRIV="$WORK/private"
readonly PHASE_FILE="$WORK/phases.txt"

# ==== report ==========================================================================
# fail_closed MSG: remove every artifact, so nothing secret is
# uploaded, and exit 4.
fail_closed() {
	rm -rf "${ART:?}"/* "${ART:?}"/.[!.]* 2>/dev/null || true
	mkdir -p "$ART"
	echo "artifacts removed: $1" >"$ART/REMOVED.txt"
	echo "::error::$1; artifacts removed"
	die 4 "$1; artifacts removed"
}

report() {
	local f leaked overall phase status kind id detail md first_bad='' rc first_status
	md=$(mktemp)
	# 1. Scrub the token from every artifact (it should never be there),
	# then prove it is gone. The token is read from a file (grep -f,
	# sed -f), never passed on a command line.
	if [ -s "$PRIV/token" ] && [ -d "$ART" ]; then
		sed 's/.*/s#&#[REDACTED]#g/' "$PRIV/token" >"$PRIV/scrub.sed"
		find "$ART" -type f -print0 | while IFS= read -r -d '' f; do
			sed -i -f "$PRIV/scrub.sed" "$f" || true
		done
		leaked=$(grep -rlF -f "$PRIV/token" "$ART" || true)
		if [ -n "$leaked" ]; then
			fail_closed "the API token was still present after scrubbing"
		fi
	fi
	# Fail closed: an ::add-mask:: line that was not scrubbed (for
	# example no token file because the run died right after printing
	# it) may carry the raw token.
	if [ -d "$ART" ]; then
		leaked=$(grep -raE '::add-mask::' "$ART" | grep -vE '::add-mask::\[REDACTED\][[:space:]]*$' || true)
		if [ -n "$leaked" ]; then
			fail_closed "an unscrubbed GitHub mask command line is in the artifacts (token file missing or scrub incomplete)"
		fi
	fi

	# 2. Summary.
	overall=PASS
	{
		echo '## Atlas VM validation (install, reboot, recovery)'
		echo
		echo "Guest image: \`$CLOUD_RELEASE/$CLOUD_IMAGE\` (sha256 \`${CLOUD_IMAGE_SHA256:0:16}…\`)"
		echo
		echo '| Phase | Result |'
		echo '|---|---|'
		for phase in $PHASES; do
			status=$(awk -v p="$phase" '$1 == p { s = $2 } END { print s }' "$PHASE_FILE" 2>/dev/null || true)
			[ -n "$status" ] || status='NOT RUN'
			if [ "$status" != PASS ]; then
				overall=FAIL
				[ -n "$first_bad" ] || first_bad=$phase
			fi
			echo "| $phase | $status |"
		done
		echo
		echo '| Check | Result | Detail |'
		echo '|---|---|---|'
		if [ -f "$ART/transcript.log" ]; then
			grep -a '^RESULT|' "$ART/transcript.log" | while IFS='|' read -r _ kind id detail; do
				echo "| $id | $kind | $detail |"
			done
		fi
		echo
	} >"$md"
	rc=0
	[ "$overall" = PASS ] || rc=1
	# BLOCKED only when the VM could not be booted: a phase recorded
	# BLOCKED (exit 3: no QEMU tooling, QEMU did not start, no SSH or
	# cloud-init), vm-boot cut off by the step timeout, or the workflow's
	# host package install failed (HOST_PACKAGES_OUTCOME). Signature,
	# checksum and key mismatches and a missing dist/ stay FAIL.
	first_status=$(awk -v p="$first_bad" '$1 == p { s = $2 } END { print s }' "$PHASE_FILE" 2>/dev/null || true)
	if [ "$first_status" = BLOCKED ] ||
		{ [ "$first_bad" = vm-boot ] && [ "$first_status" = INTERRUPTED ]; } ||
		[ "${HOST_PACKAGES_OUTCOME:-}" = failure ]; then
		overall="BLOCKED (at ${first_bad:-host packages}: the VM could not be booted; Phase 2 is not passed)"
		rc=3
	fi
	echo "**Overall: $overall**" >>"$md"
	if [ -d "$ART" ]; then
		cp "$md" "$ART/summary.md"
	fi
	if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
		cat "$md" >>"$GITHUB_STEP_SUMMARY"
	fi
	cat "$md"
	rm -f "$md"
	# Fail the job on anything but PASS, independently of the run
	# step's exit status (which a pipe without pipefail can hide).
	if [ "$rc" -ne 0 ]; then
		echo "::error::VM validation overall result: $overall"
	fi
	return "$rc"
}

if [ "$MODE" = report ]; then
	report_rc=0
	report || report_rc=$?
	exit "$report_rc"
fi

# ==== run =============================================================================
CURRENT_PHASE=''
QEMU_PID=''
ACCEL=''
SSH_OPTS=()

begin_phase() {
	CURRENT_PHASE=$1
	# Superseded by PASS or FAIL; left alone if the step is killed.
	printf '%s INTERRUPTED\n' "$1" >>"$PHASE_FILE"
	step "phase: $1"
}
end_phase() {
	printf '%s PASS\n' "$CURRENT_PHASE" >>"$PHASE_FILE"
	CURRENT_PHASE=''
}

qemu_alive() { [ -n "$QEMU_PID" ] && kill -0 "$QEMU_PID" 2>/dev/null; }

gssh() { ssh "${SSH_OPTS[@]}" ubuntu@127.0.0.1 "$@"; }

# guest_phase NAME SECS: run one guest phase over SSH, bounded.
guest_phase() {
	local rc=0
	timeout --kill-after=15 "$2" ssh "${SSH_OPTS[@]}" ubuntu@127.0.0.1 \
		bash "$GUEST_SCRIPT" "$1" </dev/null || rc=$?
	[ "$rc" -eq 0 ] || die 1 "guest phase $1 failed (exit $rc; 124 means the ${2}s bound expired)"
}

# collect: guest artifacts, serial log tail, QEMU shutdown. Best effort.
# shellcheck disable=SC2317 # invoked via the EXIT trap
cleanup() {
	local rc=$? i=0
	set +e
	trap - EXIT INT TERM
	if [ -n "$CURRENT_PHASE" ]; then
		# Exit 3 is reserved for "the VM could not be booted" (BLOCKED);
		# integrity failures (signature, checksum) exit 1 and are FAIL.
		if [ "$rc" -eq 3 ]; then
			printf '%s BLOCKED\n' "$CURRENT_PHASE" >>"$PHASE_FILE"
			result BLOCKED "$CURRENT_PHASE" "the VM could not be booted (exit 3)"
		else
			printf '%s FAIL\n' "$CURRENT_PHASE" >>"$PHASE_FILE"
			result FAIL "$CURRENT_PHASE" "phase failed (exit $rc)"
		fi
	fi
	if qemu_alive && [ "${#SSH_OPTS[@]}" -gt 0 ] && timeout 30 ssh "${SSH_OPTS[@]}" ubuntu@127.0.0.1 true </dev/null 2>/dev/null; then
		step "collect guest artifacts"
		if timeout 180 ssh "${SSH_OPTS[@]}" ubuntu@127.0.0.1 bash "$GUEST_SCRIPT" collect </dev/null &&
			timeout 120 ssh "${SSH_OPTS[@]}" ubuntu@127.0.0.1 cat "$GUEST_DIR/artifacts.tar.gz" </dev/null >"$WORK/guest-artifacts.tar.gz"; then
			mkdir -p "$ART/guest"
			tar -C "$ART/guest" --strip-components=1 -xzf "$WORK/guest-artifacts.tar.gz" ||
				log "WARNING: cannot unpack the guest artifacts"
		else
			log "WARNING: guest artifact collection failed"
		fi
		step "power off the guest"
		timeout 30 ssh "${SSH_OPTS[@]}" ubuntu@127.0.0.1 sudo -n systemctl poweroff </dev/null >/dev/null 2>&1
	fi
	if qemu_alive; then
		while qemu_alive && [ "$i" -lt 60 ]; do
			sleep 1
			i=$((i + 1))
		done
		if qemu_alive; then
			log "QEMU still running after 60s; killing it"
			kill -TERM "$QEMU_PID" 2>/dev/null
			sleep 5
			kill -KILL "$QEMU_PID" 2>/dev/null
		fi
	fi
	if [ -f "$ART/serial.log" ] && [ "$rc" -ne 0 ]; then
		log "--- last 60 lines of the guest serial console ---"
		tail -n 60 "$ART/serial.log" | tr -cd '\11\12\15\40-\176'
	fi
	if [ "$rc" -eq 3 ]; then
		echo "::error::the VM could not be booted (accel=${ACCEL:-unknown}); report Phase 2 as BLOCKED, not passed"
	elif [ "$rc" -ne 0 ]; then
		echo "::error::VM validation FAILED (exit $rc); see the summary and the vm-validation artifact"
	else
		log "VM validation PASSED (accel=$ACCEL)"
	fi
	exit "$rc"
}

trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

mkdir -p "$ART" "$WORK"
(umask 077 && mkdir -p "$PRIV")
: >"$PHASE_FILE"

# ---- host-prereqs ------------------------------------------------------------------
begin_phase host-prereqs
# Missing virtualization tooling means the VM cannot be booted (3,
# BLOCKED); anything else missing is an ordinary failure.
for tool in qemu-system-x86_64 qemu-img cloud-localds; do
	command -v "$tool" >/dev/null 2>&1 || die 3 "$tool not found in PATH (host package install failed?)"
done
for tool in ssh ssh-keygen curl gpg sha256sum openssl timeout tar; do
	command -v "$tool" >/dev/null 2>&1 || die 2 "$tool not found in PATH"
done
DOCKER_APT_VERSION=${DOCKER_APT_VERSION:-}
case $DOCKER_APT_VERSION in *[!0-9A-Za-z.:~+-]*) die 2 "DOCKER_APT_VERSION has unexpected characters" ;; esac
[ -x "$REPO_ROOT/dist/linux_amd64/atlas" ] && [ -x "$REPO_ROOT/dist/linux_amd64/atlas-controller" ] &&
	[ -f "$REPO_ROOT/dist/SHA256SUMS" ] || die 2 "dist/ is missing; run scripts/build.sh first"
(cd "$REPO_ROOT/dist" && sha256sum --check --strict --quiet SHA256SUMS) || die 2 "dist/SHA256SUMS does not match"
log "qemu: $(qemu-system-x86_64 --version | head -n 1)"
if [ -e /dev/kvm ] && [ -r /dev/kvm ] && [ -w /dev/kvm ]; then
	ACCEL=kvm
	CPU_MODEL=host
	TIME_FACTOR=1
	SSH_BOOT_WAIT=600
	log "accelerator: KVM (/dev/kvm is usable)"
else
	ACCEL=tcg
	CPU_MODEL=max
	TIME_FACTOR=4
	SSH_BOOT_WAIT=1800
	echo "::warning::/dev/kvm is not usable on this runner; falling back to TCG software emulation (much slower)"
	log "accelerator: TCG (no usable /dev/kvm: $(ls -l /dev/kvm 2>&1))"
fi
result INFO accelerator "$ACCEL"
result INFO runner "$(sed -n 's/^PRETTY_NAME=//p' /etc/os-release | tr -d '"'), $(nproc) CPUs, $(free -m | awk '/^Mem:/ { print $2 }') MiB"
end_phase

# ---- cloud-image ---------------------------------------------------------------------
begin_phase cloud-image
img_dir="$WORK/image"
mkdir -p "$img_dir"
curl -fsS --retry 3 --max-time 60 -o "$img_dir/SHA256SUMS" "$CLOUD_URL/SHA256SUMS"
curl -fsS --retry 3 --max-time 60 -o "$img_dir/SHA256SUMS.gpg" "$CLOUD_URL/SHA256SUMS.gpg"
curl -fsS --retry 3 --max-time 60 -o "$img_dir/signing-key.asc" "$CLOUD_KEY_URL"
GNUPGHOME=$(mktemp -d)
export GNUPGHOME
gpg --batch --quiet --import "$img_dir/signing-key.asc"
fprs=$(gpg --batch --with-colons --list-keys | awk -F: '$1 == "pub" { p = 1; next } p && $1 == "fpr" { print $10; p = 0 }')
[ "$fprs" = "$CLOUD_KEY_FPR" ] || die 1 "the keyserver returned key(s) '$fprs', want exactly $CLOUD_KEY_FPR"
gpg --batch --status-fd 1 --verify "$img_dir/SHA256SUMS.gpg" "$img_dir/SHA256SUMS" >"$img_dir/gpg-status.txt" 2>"$img_dir/gpg-stderr.txt" || {
	cat "$img_dir/gpg-stderr.txt"
	die 1 "SHA256SUMS signature verification failed"
}
awk -v f="$CLOUD_KEY_FPR" '$1 == "[GNUPG:]" && $2 == "VALIDSIG" && $NF == f { ok = 1 } END { exit !ok }' "$img_dir/gpg-status.txt" ||
	die 1 "no VALIDSIG by $CLOUD_KEY_FPR in the gpg status output"
result PASS image-signature "SHA256SUMS signed by $CLOUD_KEY_FPR"
listed=$(awk -v f="*$CLOUD_IMAGE" '$2 == f { print $1 }' "$img_dir/SHA256SUMS")
[ "$listed" = "$CLOUD_IMAGE_SHA256" ] || die 1 "SHA256SUMS lists '$listed' for $CLOUD_IMAGE, want the pinned $CLOUD_IMAGE_SHA256"
curl -fsS --retry 3 --max-time 900 -o "$img_dir/$CLOUD_IMAGE" "$CLOUD_URL/$CLOUD_IMAGE"
got=$(sha256sum "$img_dir/$CLOUD_IMAGE" | cut -d' ' -f1)
[ "$got" = "$CLOUD_IMAGE_SHA256" ] || die 1 "downloaded image sha256 $got, want $CLOUD_IMAGE_SHA256"
result PASS image-checksum "$CLOUD_RELEASE/$CLOUD_IMAGE sha256 matches the signed SHA256SUMS and the pin"
end_phase

# ---- vm-boot ---------------------------------------------------------------------------
begin_phase vm-boot
ssh-keygen -q -t ed25519 -N '' -C atlas-vm-validation -f "$PRIV/id_ed25519"
SSH_OPTS=(-i "$PRIV/id_ed25519" -p "$SSH_PORT" -o BatchMode=yes -o IdentitiesOnly=yes
	-o StrictHostKeyChecking=accept-new -o "UserKnownHostsFile=$PRIV/known_hosts"
	-o ConnectTimeout=10 -o ServerAliveInterval=10 -o ServerAliveCountMax=6 -o LogLevel=ERROR)
cat >"$WORK/user-data" <<EOF
#cloud-config
ssh_pwauth: false
disable_root: true
package_update: false
package_upgrade: false
ssh_authorized_keys:
  - $(cat "$PRIV/id_ed25519.pub")
EOF
printf 'instance-id: atlas-vm-validation\nlocal-hostname: atlas-vm\n' >"$WORK/meta-data"
cloud-localds "$WORK/seed.img" "$WORK/user-data" "$WORK/meta-data"
qemu-img create -q -f qcow2 -F qcow2 -b "$img_dir/$CLOUD_IMAGE" "$WORK/disk.qcow2" "$VM_DISK_SIZE"
qemu-system-x86_64 -name atlas-vm -machine q35 -accel "$ACCEL" -cpu "$CPU_MODEL" \
	-smp "$VM_CPUS" -m "$VM_MEM_MB" \
	-drive "file=$WORK/disk.qcow2,if=virtio,format=qcow2" \
	-drive "file=$WORK/seed.img,if=virtio,format=raw,readonly=on" \
	-netdev "user,id=net0,hostfwd=tcp:127.0.0.1:${SSH_PORT}-:22" \
	-device virtio-net-pci,netdev=net0,romfile= \
	-device virtio-rng-pci \
	-display none -vga none -monitor none -serial "file:$ART/serial.log" \
	-daemonize -pidfile "$WORK/qemu.pid" || die 3 "QEMU failed to start (accel=$ACCEL)"
QEMU_PID=$(cat "$WORK/qemu.pid")
log "QEMU pid $QEMU_PID (accel=$ACCEL, ${VM_CPUS} vCPU, ${VM_MEM_MB} MiB); waiting up to ${SSH_BOOT_WAIT}s for SSH"
t0=$(date +%s)
until timeout 20 ssh "${SSH_OPTS[@]}" ubuntu@127.0.0.1 true </dev/null 2>/dev/null; do
	qemu_alive || die 3 "QEMU exited during boot"
	[ $(($(date +%s) - t0)) -lt "$SSH_BOOT_WAIT" ] || die 3 "no SSH from the guest within ${SSH_BOOT_WAIT}s"
	sleep 5
done
log "SSH is up after $(($(date +%s) - t0))s; waiting for cloud-init"
rc=0
timeout 900 ssh "${SSH_OPTS[@]}" ubuntu@127.0.0.1 cloud-init status --wait </dev/null >/dev/null || rc=$?
gssh cloud-init status --long </dev/null || true
# 2: finished with recoverable errors (logged above); the checks below
# decide whether the guest is usable.
[ "$rc" -eq 0 ] || [ "$rc" -eq 2 ] || die 3 "cloud-init did not finish (exit $rc)"
gssh 'uname -a; systemd-detect-virt; sudo -n true && echo sudo ok' </dev/null || die 3 "guest is not usable over SSH"
result PASS vm-boot "Ubuntu guest booted with $ACCEL in $(($(date +%s) - t0))s; SSH via 127.0.0.1:$SSH_PORT only"
end_phase

# ---- payload -------------------------------------------------------------------------
begin_phase payload
TOKEN=$(openssl rand -hex 32) # runtime.md: "Generate with: openssl rand -hex 32"
case $TOKEN in *[!0-9a-f]* | '') die 2 "generated token is not hex" ;; esac
[ "${#TOKEN}" -eq 64 ] || die 2 "generated token has the wrong length"
# Write the token file BEFORE the mask line: the mask line goes through
# the step's tee into the transcript, and report can only scrub it when
# the file exists (report also fails closed if it does not).
(umask 077 && printf '%s\n' "$TOKEN" >"$PRIV/token")
[ "$(cat "$PRIV/token")" = "$TOKEN" ] || die 2 "cannot write the token file"
echo "::add-mask::$TOKEN"
TOKEN=''
tar -C "$REPO_ROOT" -cf - dist docs/install.md docs/runtime.md scripts/vm-validation-guest.sh |
	gssh "rm -rf $GUEST_DIR && mkdir -p $GUEST_DIR && tar -C $GUEST_DIR -xf - && touch $GUEST_DIR/.disposable-vm && (umask 077 && mkdir -p $GUEST_DIR/private)"
gssh "umask 077 && cat >$GUEST_DIR/private/token" <"$PRIV/token"
printf 'DOCKER_APT_VERSION=%s\nTIME_FACTOR=%s\n' "$DOCKER_APT_VERSION" "$TIME_FACTOR" |
	gssh "cat >$GUEST_DIR/config.env"
result PASS payload "dist/, docs/install.md, docs/runtime.md and the guest script copied; token delivered over SSH (0600)"
end_phase

# ---- guest phases ----------------------------------------------------------------------
begin_phase install
guest_phase install $((1200 * TIME_FACTOR))
end_phase

begin_phase pre-reboot
guest_phase pre-reboot $((900 * TIME_FACTOR))
end_phase

begin_phase reboot
old_boot=$(gssh cat /proc/sys/kernel/random/boot_id </dev/null)
log "boot_id before: $old_boot; running sudo systemctl reboot in the guest"
t0=$(date +%s)
rc=0
timeout 60 ssh "${SSH_OPTS[@]}" ubuntu@127.0.0.1 sudo -n systemctl reboot </dev/null || rc=$?
log "reboot command returned $rc (255 is expected when the connection drops)"
new_boot=''
while :; do
	qemu_alive || die 1 "QEMU exited during the reboot"
	[ $(($(date +%s) - t0)) -lt "$SSH_BOOT_WAIT" ] || die 1 "the guest did not come back within ${SSH_BOOT_WAIT}s"
	sleep 5
	new_boot=$(timeout 20 ssh "${SSH_OPTS[@]}" ubuntu@127.0.0.1 cat /proc/sys/kernel/random/boot_id </dev/null 2>/dev/null) || new_boot=''
	if [ -n "$new_boot" ] && [ "$new_boot" != "$old_boot" ]; then
		break
	fi
done
result PASS reboot "full guest reboot (systemctl reboot) in $(($(date +%s) - t0))s; boot_id changed; same QEMU process"
end_phase

begin_phase post-reboot
guest_phase post-reboot $((900 * TIME_FACTOR))
end_phase

begin_phase failure-recovery
guest_phase failure-recovery $((1200 * TIME_FACTOR))
end_phase

begin_phase cleanup
guest_phase cleanup $((600 * TIME_FACTOR))
end_phase

exit 0
