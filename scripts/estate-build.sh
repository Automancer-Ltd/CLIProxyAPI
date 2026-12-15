#!/usr/bin/env bash
# Build the estate hub's two release candidates from the current commit, in one step.
#
#   scripts/estate-build.sh [OUT_DIR]
#
# Writes cliproxyapi-darwin-arm64 (m6) and cliproxyapi-linux-amd64 (auto-bee, auto-vps), each with
# Version/Commit/BuildDate embedded, into a new folder OUT_DIR/<commit>-<UTC time>-<pid> (OUT_DIR defaults
# to ./dist) with their SHA256SUMS, and prints "candidates <folder>" and the checksums.
# It refuses a dirty tree and a commit without the Codex refresh journal (hub-release.py needs both).
#
# No Go on the host (m6 has none): it downloads the go.mod toolchain for this OS into
# ESTATE_BUILD_CACHE (default $TMPDIR/estate-build), checks its SHA256 against go.dev's published
# list, and builds with GOTOOLCHAIN=local and GOPATH/GOCACHE in the same cache. A later run reuses it.
set -euo pipefail

root=$(git rev-parse --show-toplevel)
cd "$root"
out=${1:-dist}
cache=${ESTATE_BUILD_CACHE:-${TMPDIR:-/tmp}/estate-build}
# Go needs an absolute GOPATH, and the clean-up runs after a cd, so resolve both against the repository root.
case $cache in /*) ;; *) cache=$root/$cache ;; esac
case $out in /*) ;; *) out=$root/$out ;; esac

if [ -n "$(git status --porcelain)" ]; then
	echo "estate-build: refusing a dirty tree; commit or stash first" >&2
	exit 3
fi
if [ ! -f internal/auth/codex/refresh_journal_file.go ]; then
	echo "estate-build: this commit lacks internal/auth/codex/refresh_journal_file.go; hub-release.py refuses it" >&2
	exit 3
fi

want=go$(sed -n 's/^go \([0-9.]*\)$/\1/p' go.mod)
if [ "$want" = go ]; then
	echo "estate-build: no go directive in go.mod" >&2
	exit 3
fi

gobin=
if command -v go >/dev/null 2>&1 && [ "$(GOTOOLCHAIN=local go env GOVERSION 2>/dev/null)" = "$want" ]; then
	gobin=$(command -v go)
else
	os=$(uname -s | tr '[:upper:]' '[:lower:]')
	case $(uname -m) in
		arm64 | aarch64) arch=arm64 ;;
		x86_64 | amd64) arch=amd64 ;;
		*) echo "estate-build: unsupported machine $(uname -m)" >&2; exit 3 ;;
	esac
	archive=$want.$os-$arch.tar.gz
	gobin=$cache/$want/go/bin/go
	if [ ! -x "$gobin" ]; then
		mkdir -p "$cache"
		expected=$(curl -fsSL 'https://go.dev/dl/?mode=json&include=all' | python3 -I -c '
import json, sys
name = sys.argv[1]
print(next(f["sha256"] for r in json.load(sys.stdin) for f in r["files"] if f["filename"] == name))
' "$archive")
		# Download and unpack privately, then install with one rename: an overlapping run on the same
		# empty cache either wins the rename or finds a complete toolchain already there.
		work=$(mktemp -d "$cache/.$want.XXXXXX")
		curl -fsSL -o "$work/$archive" "https://go.dev/dl/$archive"
		if command -v sha256sum >/dev/null 2>&1; then
			actual=$(sha256sum "$work/$archive" | cut -d' ' -f1)
		else
			actual=$(shasum -a 256 "$work/$archive" | cut -d' ' -f1)
		fi
		if [ "$actual" != "$expected" ]; then
			rm -rf "${work:?}"
			echo "estate-build: $archive SHA256 $actual does not match go.dev's $expected" >&2
			exit 4
		fi
		mkdir "$work/root"
		tar -xzf "$work/$archive" -C "$work/root"
		if [ -x "$gobin" ]; then
			: # another run finished installing it meanwhile
		elif ! { mv "$work/root" "$cache/$want" 2>/dev/null && [ -x "$gobin" ]; }; then
			rm -rf "${work:?}"
			echo "estate-build: could not install $want into $cache" >&2
			exit 4
		fi
		# A rename that raced another install lands inside it as root/; it is not needed.
		rm -rf "${work:?}" "${cache:?}/${want:?}/root"
	fi
fi

export GOTOOLCHAIN=local GOPATH="$cache/gopath" GOCACHE="$cache/gocache" GOMODCACHE="$cache/gopath/pkg/mod"
revision=$(git rev-parse HEAD)
ldflags="-X main.Version=estate-${revision:0:8} -X main.Commit=$revision -X main.BuildDate=$(date -u +%FT%TZ)"
# Build both into a private folder, then publish it with one rename to a folder no other run uses.
# A failed build publishes nothing, and overlapping builds each get their own folder, so a pair is never
# mixed and no lock is needed (reviews of PR #104, 15 Dec 2026).
mkdir -p "$out"
stage=$(mktemp -d "${out%/}/.estate-build.XXXXXX")
trap 'rm -rf "$stage"' EXIT
GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 "$gobin" build -ldflags "$ldflags" -o "$stage/cliproxyapi-darwin-arm64" ./cmd/server
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 "$gobin" build -ldflags "$ldflags" -o "$stage/cliproxyapi-linux-amd64" ./cmd/server
(
	cd "$stage"
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum cliproxyapi-darwin-arm64 cliproxyapi-linux-amd64
	else
		shasum -a 256 cliproxyapi-darwin-arm64 cliproxyapi-linux-amd64
	fi
) >"$stage/SHA256SUMS"
# The name carries the private folder's unique suffix. If it exists anyway (two hosts sharing OUT_DIR
# with the same commit, second and suffix), stop: mv would nest the new pair inside the old folder.
final="$out/${revision:0:12}-$(date -u +%Y%m%dT%H%M%SZ)-${stage##*.estate-build.}"
if [ -e "$final" ]; then
	echo "estate-build: $final already exists; not publishing over it" >&2
	exit 5
fi
mv "$stage" "$final"
trap - EXIT
if [ -e "$final/${stage##*/}" ]; then
	echo "estate-build: $final appeared during publishing; the new pair is in $final/${stage##*/}, do not release from $final" >&2
	exit 5
fi

echo "revision $revision"
echo "candidates $final"
cat "$final/SHA256SUMS"
