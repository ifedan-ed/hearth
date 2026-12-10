#!/usr/bin/env bash
# Run the picture engine's Rust tests (imageops/src, cargo test) in the
# Dockerfile's imageops-test stage: the release build's toolchain and the
# static libheif, libde265, dav1d and libjpeg-turbo it links, which the
# host does not have. A heavy build, so it waits for room (loadwait).
# The output is printed; the build fails when a test does.
#
#   scripts/test-image-engine.sh
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
cd "$(dirname "$0")/.."
/usr/local/bin/loadwait docker buildx build --target imageops-test --progress plain --no-cache-filter imageops-test .
