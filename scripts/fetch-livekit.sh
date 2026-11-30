#!/usr/bin/env bash
# Take the LiveKit server out of the image the deploy runs
# (deploy/livekit/Dockerfile, pinned by digest) into .work/bin, for the
# browser tests of Talk's calls (E2E_CALLS=1; web/e2e/talk-calls.spec.ts):
# the same binary, run as a plain process by scripts/e2e-server.sh.
#
#   scripts/fetch-livekit.sh
set -euo pipefail
cd "$(dirname "$0")/.."
image=$(sed -n 's/^FROM //p' deploy/livekit/Dockerfile)
mkdir -p .work/bin
docker pull -q "$image" >/dev/null
id=$(docker create "$image")
trap 'docker rm "$id" >/dev/null' EXIT
docker cp "$id:/livekit-server" .work/bin/livekit-server
chmod +x .work/bin/livekit-server
.work/bin/livekit-server --version
