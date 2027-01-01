#!/usr/bin/env bash
# fetch.sh: load the image to try, ghcr.io/ifedan-ed/hearth:candidate, which
# this run of the workflow built, or the run IMAGE_RUN did.
set -euo pipefail
d=$(mktemp -d); trap 'rm -rf "$d"' EXIT
gh run download "${IMAGE_RUN:-$GITHUB_RUN_ID}" -R "$GITHUB_REPOSITORY" -n image -D "$d"
zstd -dc "$d/image.tar.zst" | docker load
