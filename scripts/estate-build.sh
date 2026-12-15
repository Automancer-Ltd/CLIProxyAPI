#!/usr/bin/env bash
# Build the estate hub's two release candidates from the current commit, in one step.
#
#   scripts/estate-build.sh [OUT_DIR]
#
# Writes cliproxyapi-darwin-arm64 (m6) and cliproxyapi-linux-amd64 (auto-bee, auto-vps) to OUT_DIR
# (default ./dist), each with Version/Commit/BuildDate embedded, and prints their SHA256 lines.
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
		curl -fsSL -o "$cache/$archive" "https://go.dev/dl/$archive"
		if command -v sha256sum >/dev/null 2>&1; then
			actual=$(sha256sum "$cache/$archive" | cut -d' ' -f1)
		else
			actual=$(shasum -a 256 "$cache/$archive" | cut -d' ' -f1)
		fi
		if [ "$actual" != "$expected" ]; then
			rm -f "$cache/$archive"
			echo "estate-build: $archive SHA256 $actual does not match go.dev's $expected" >&2
			exit 4
		fi
		rm -rf "$cache/$want.tmp"
		mkdir -p "$cache/$want.tmp"
		tar -xzf "$cache/$archive" -C "$cache/$want.tmp"
		rm -rf "${cache:?}/${want:?}"
		mv "$cache/$want.tmp" "$cache/$want"
		rm -f "$cache/$archive"
	fi
fi

export GOTOOLCHAIN=local GOPATH="$cache/gopath" GOCACHE="$cache/gocache" GOMODCACHE="$cache/gopath/pkg/mod"
revision=$(git rev-parse HEAD)
ldflags="-X main.Version=estate-${revision:0:8} -X main.Commit=$revision -X main.BuildDate=$(date -u +%FT%TZ)"
# Build both into a private folder first, so a failed build never leaves one new and one old candidate.
mkdir -p "$out"
stage=$(mktemp -d "${out%/}/.estate-build.XXXXXX")
trap 'rm -rf "$stage"' EXIT
GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 "$gobin" build -ldflags "$ldflags" -o "$stage/cliproxyapi-darwin-arm64" ./cmd/server
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 "$gobin" build -ldflags "$ldflags" -o "$stage/cliproxyapi-linux-amd64" ./cmd/server
# One publisher per output folder: an overlapping build waits, so its pair cannot interleave with ours.
# A lock left by a dead process is taken over.
lock=$out/.estate-build.lock
waited=0
until mkdir "$lock" 2>/dev/null; do
	holder=$(cat "$lock/pid" 2>/dev/null || true)
	if [ -n "$holder" ] && ! kill -0 "$holder" 2>/dev/null; then
		rm -rf "${lock:?}"
		continue
	fi
	if [ "$waited" -ge 600 ]; then
		echo "estate-build: $out is still being published by process ${holder:-unknown} after 10 minutes" >&2
		exit 6
	fi
	sleep 1
	waited=$((waited + 1))
done
echo $$ >"$lock/pid"
trap 'rm -rf "$stage" "$lock"' EXIT

# Publish the pair together: keep the previous pair, and put it back if either move fails.
mkdir "$stage/prev"
for f in cliproxyapi-darwin-arm64 cliproxyapi-linux-amd64; do
	if [ -e "$out/$f" ]; then cp -p "$out/$f" "$stage/prev/$f"; fi
done
if ! { mv -f "$stage/cliproxyapi-darwin-arm64" "$out/" && mv -f "$stage/cliproxyapi-linux-amd64" "$out/"; }; then
	restored=1
	for f in cliproxyapi-darwin-arm64 cliproxyapi-linux-amd64; do
		if [ -e "$stage/prev/$f" ]; then
			cmp -s "$stage/prev/$f" "$out/$f" || cp -p "$stage/prev/$f" "$out/$f" || restored=0
		else
			rm -f "$out/$f" || restored=0
		fi
	done
	if [ "$restored" = 1 ]; then
		echo "estate-build: could not publish both candidates to $out; the previous pair is back" >&2
	else
		echo "estate-build: could not publish both candidates to $out, nor restore the previous pair; do not release from it" >&2
	fi
	exit 5
fi

echo "revision $revision"
cd "$out"
if command -v sha256sum >/dev/null 2>&1; then
	sha256sum cliproxyapi-darwin-arm64 cliproxyapi-linux-amd64
else
	shasum -a 256 cliproxyapi-darwin-arm64 cliproxyapi-linux-amd64
fi
