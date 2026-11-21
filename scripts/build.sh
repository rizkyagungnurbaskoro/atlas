#!/usr/bin/env bash
# Cross-build the Atlas CLI and Controller into dist/.
#
# Usage: scripts/build.sh
#
# Output (dist/ is deleted and recreated on every run):
#   dist/<os>_<arch>/atlas             CLI          (./cmd/atlas)
#   dist/<os>_<arch>/atlas-controller  Controller   (./cmd/controller)
#   dist/SHA256SUMS                    sha256 of every binary, paths
#                                      relative to dist/
# for linux/amd64, linux/arm64, darwin/amd64 and darwin/arm64.
#
# Version metadata is passed with -ldflags -X into internal/buildinfo:
#   Version  `git describe --tags --always --dirty`, else "dev"
#   Commit   `git rev-parse HEAD`, else "unknown"
#   Date     SOURCE_DATE_EPOCH (seconds since the epoch) as UTC RFC 3339;
#            defaults to the HEAD commit time, else "unknown"
#
# Builds are reproducible: the same commit, Go toolchain and
# SOURCE_DATE_EPOCH give byte-identical binaries (CGO_ENABLED=0,
# -trimpath, -buildvcs=false, the date never taken from the clock).
# GOAMD64=v1 and GOARM64=v8.0 are pinned and GOEXPERIMENT is unset for
# the builds. Other inherited settings still change the output: the Go
# toolchain (pin it with GOTOOLCHAIN=local, as CI does) and GOFLAGS (CI
# sets -mod=readonly; it is deliberately not overridden here).
#
# This script only runs `go build` and git read commands. It never
# touches Docker and never publishes, tags or uploads anything. It is
# not offline: `go build` may download modules that are not yet in the
# module cache.
#
# Exit codes: 0 ok, 1 build failed, 2 bad input (not run from the Atlas
# repository, SOURCE_DATE_EPOCH or version metadata). Bash 3.2 compatible (macOS /bin/bash).
set -euo pipefail
export LC_ALL=C # stable sort order for SHA256SUMS

readonly PKG='github.com/rizkyagungnurbaskoro/atlas/internal/buildinfo'
readonly TARGETS='linux/amd64 linux/arm64 darwin/amd64 darwin/arm64'

log() { printf 'atlas-build: %s\n' "$*"; }
die() {
	printf 'atlas-build: error: %s\n' "$2" >&2
	exit "$1"
}

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"
readonly dist="$root/dist"

# dist/ is deleted below; make sure it is this repository's.
if ! { [ -f "$root/go.mod" ] &&
	grep -q '^module github.com/rizkyagungnurbaskoro/atlas$' "$root/go.mod"; }; then
	die 2 "not the Atlas repository: ${root}"
fi

have_git() {
	command -v git >/dev/null 2>&1 && git rev-parse --git-dir >/dev/null 2>&1
}

# format_epoch prints seconds since the epoch as UTC RFC 3339 (GNU date,
# then BSD date).
format_epoch() {
	date -u -d "@$1" '+%Y-%m-%dT%H:%M:%SZ' 2>/dev/null ||
		date -u -r "$1" '+%Y-%m-%dT%H:%M:%SZ'
}

version='dev'
commit='unknown'
date_value='unknown'
epoch="${SOURCE_DATE_EPOCH:-}"

if have_git; then
	version="$(git describe --tags --always --dirty 2>/dev/null || echo dev)"
	commit="$(git rev-parse HEAD 2>/dev/null || echo unknown)"
	if [ -z "$epoch" ]; then
		epoch="$(git log -1 --format=%ct 2>/dev/null || true)"
	fi
fi

if [ -n "$epoch" ]; then
	case "$epoch" in
	*[!0-9]*) die 2 "SOURCE_DATE_EPOCH must be a non-negative integer" ;;
	esac
	date_value="$(format_epoch "$epoch")" || die 2 "cannot format SOURCE_DATE_EPOCH"
fi

# The values go into -ldflags unquoted, so allow only a safe character
# set. internal/buildinfo sanitizes them again when printing.
for value in "$version" "$commit" "$date_value"; do
	if ! printf '%s' "$value" | grep -Eq '^[0-9A-Za-z][0-9A-Za-z._:+-]{0,79}$'; then
		die 2 "unsafe version metadata: ${value}"
	fi
done

ldflags="-s -w -X ${PKG}.Version=${version} -X ${PKG}.Commit=${commit} -X ${PKG}.Date=${date_value}"

log "$(go version)"
log "version=${version} commit=${commit} date=${date_value}"

rm -rf -- "$dist"
mkdir -p -- "$dist"

export CGO_ENABLED=0 GOAMD64=v1 GOARM64=v8.0
unset GOEXPERIMENT
for target in $TARGETS; do
	goos="${target%/*}"
	goarch="${target#*/}"
	out="$dist/${goos}_${goarch}"
	mkdir -p -- "$out"
	log "building ${goos}/${goarch}"
	GOOS="$goos" GOARCH="$goarch" go build -trimpath -buildvcs=false \
		-ldflags "$ldflags" -o "$out/atlas" ./cmd/atlas ||
		die 1 "build of ./cmd/atlas for ${target} failed"
	GOOS="$goos" GOARCH="$goarch" go build -trimpath -buildvcs=false \
		-ldflags "$ldflags" -o "$out/atlas-controller" ./cmd/controller ||
		die 1 "build of ./cmd/controller for ${target} failed"
done

if command -v sha256sum >/dev/null 2>&1; then
	sha256=(sha256sum)
elif command -v shasum >/dev/null 2>&1; then
	sha256=(shasum -a 256)
else
	die 1 "neither sha256sum nor shasum is installed"
fi

(
	cd "$dist"
	find . -type f ! -name SHA256SUMS | sed 's|^\./||' | sort |
		while IFS= read -r file; do
			"${sha256[@]}" "$file"
		done >SHA256SUMS
)

log "wrote ${dist}/SHA256SUMS"
