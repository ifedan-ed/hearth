#!/usr/bin/env bash
# Fetch LiveKit's command line tool, whose load tester stands in for the
# people of a large call (web/e2e/calls-measure.spec.ts, scripts/calls-rig),
# into .work/bin/lk: a release pinned here with its checksum. For test
# machines; Hearth itself never uses it.
#
#   scripts/fetch-livekit-cli.sh
set -euo pipefail
cd "$(dirname "$0")/.."
version=3.0.2
sum=dd942cea1be7a9bd7731cb571da8b0b803100885428b1828c172181d4183f76f
mkdir -p .work/bin
tmp=$(mktemp -d .work/lk.XXXXXX)
trap 'rm -rf "$tmp"' EXIT
curl -fsSL --retry 3 -o "$tmp/lk.tgz" "https://github.com/livekit/livekit-cli/releases/download/v$version/lk_${version}_linux_amd64.tar.gz"
echo "$sum  $tmp/lk.tgz" | sha256sum -c --quiet
tar -xzf "$tmp/lk.tgz" -C "$tmp" lk
install -m 0755 "$tmp/lk" .work/bin/lk
