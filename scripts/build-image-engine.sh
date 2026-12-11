#!/usr/bin/env bash
# Build the picture engine (imageops/: hearth-image) into imageops/bin
# through the Dockerfile's own imageops stage: the same pinned Rust image,
# native sources and lock file as the release image. The Go tests
# (TEST_IMAGE_ENGINE, scripts/test.sh) and the browser tests
# (scripts/e2e-server.sh) use imageops/bin when it is there. The image's
# static ffmpeg is put beside it, for the sticker converter's tests. A heavy
# build, so it waits for room (loadwait).
#
#   scripts/build-image-engine.sh
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
cd "$(dirname "$0")/.."
out=imageops/bin
rm -rf "$out"
/usr/local/bin/loadwait docker buildx build --target imageops-out --output "type=local,dest=$out" .
# The image's static ffmpeg beside it (imageops/bin/ffmpeg): the sticker
# converter's tests run ffmpeg in the jail, which takes a static program
# only (internal/stickers; TEST_STICKER_FFMPEG in scripts/test.sh).
/usr/local/bin/loadwait docker buildx build --target ffmpeg-out --output "type=local,dest=$out" .
ls -l "$out"
"$out/hearth-image" version
"$out/ffmpeg" -version | sed -n 1p
