#!/usr/bin/env bash
# Fetch the restic program the image ships (the version and checksum in
# the Dockerfile's restic stage) into .work/bin/restic, for the backup
# tests (scripts/test.sh and scripts/test-backup.sh set TEST_RESTIC when it
# is there). The checksum is checked; a mismatch stops here.
set -euo pipefail
cd "$(dirname "$0")/.."
version=$(sed -n 's/^ARG RESTIC_VERSION=//p' Dockerfile)
sum=$(sed -n 's/^ARG RESTIC_SHA256=//p' Dockerfile)
[ -n "$version" ] && [ -n "$sum" ] || { echo "fetch-restic: no RESTIC_VERSION/RESTIC_SHA256 in the Dockerfile" >&2; exit 1; }
if [ -x .work/bin/restic ] && .work/bin/restic version | grep -q "^restic $version "; then exit 0; fi
mkdir -p .work/bin
work=$(mktemp -d "$PWD/.work/restic-XXXXXX")
trap 'rm -rf "$work"' EXIT
curl -fsSL -o "$work/restic.bz2" "https://github.com/restic/restic/releases/download/v$version/restic_${version}_linux_amd64.bz2"
echo "$sum  $work/restic.bz2" | sha256sum -c --quiet
bunzip2 "$work/restic.bz2"
install -m 755 "$work/restic" .work/bin/restic
.work/bin/restic version
