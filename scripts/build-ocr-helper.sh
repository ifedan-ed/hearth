#!/usr/bin/env bash
# Build the text recognition helper (ocr/: hearth-ocr) and its models into
# ocr/bin through the Dockerfile's own ocr stage: the same pinned Rust
# image, lock file and model checksums as the release image. The Go tests
# (TEST_OCR_HELPER, scripts/test.sh) and the browser tests
# (scripts/e2e-server.sh) use ocr/bin when it is there. A heavy build, so
# it waits for room (loadwait).
#
# The helper needs glibc and libstdc++ (ONNX Runtime); this machine and
# the image's distroless/cc base have both.
#
#   scripts/build-ocr-helper.sh
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
cd "$(dirname "$0")/.."
out=ocr/bin
rm -rf "$out"
/usr/local/bin/loadwait docker buildx build --target ocr-out --output "type=local,dest=$out" .
ls -l "$out" "$out/models"/*
"$out/hearth-ocr" version
