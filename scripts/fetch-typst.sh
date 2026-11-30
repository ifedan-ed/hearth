#!/usr/bin/env bash
# Fetch the typst compiler the image ships (the version and checksum in
# the Dockerfile's typst stage) into typst/bin/typst, for the Go tests
# (scripts/test.sh sets TEST_TYPST when it is there) and the browser
# tests' server. The checksum is checked; a mismatch stops here.
set -euo pipefail
cd "$(dirname "$0")/.."
version=$(sed -n 's/^ARG TYPST_VERSION=//p' Dockerfile)
sum=$(sed -n 's/^ARG TYPST_SHA256=//p' Dockerfile)
[ -n "$version" ] && [ -n "$sum" ] || { echo "fetch-typst: no TYPST_VERSION/TYPST_SHA256 in the Dockerfile" >&2; exit 1; }
if [ -x typst/bin/typst ] && typst/bin/typst --version | grep -q "^typst $version "; then exit 0; fi
work=$(mktemp -d "$PWD/.work/typst-XXXXXX")
trap 'rm -rf "$work"' EXIT
curl -fsSL -o "$work/typst.tar.xz" "https://github.com/typst/typst/releases/download/v$version/typst-x86_64-unknown-linux-musl.tar.xz"
echo "$sum  $work/typst.tar.xz" | sha256sum -c --quiet
tar -xJf "$work/typst.tar.xz" -C "$work"
install -D -m 755 "$work/typst-x86_64-unknown-linux-musl/typst" typst/bin/typst
typst/bin/typst --version
