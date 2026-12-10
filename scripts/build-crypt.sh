#!/usr/bin/env bash
# Build the crypto core (crypt/) to WebAssembly for the web app, into
# web/src/crypt/pkg, through the Dockerfile's own crypt stage: the same
# pinned Rust image and wasm-bindgen as the release image, and nothing to
# install here. A heavy build, so it waits for room (loadwait).
#
#   scripts/build-crypt.sh
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
cd "$(dirname "$0")/.."
out=web/src/crypt/pkg
rm -rf "$out"
/usr/local/bin/loadwait docker buildx build --target crypt-pkg --output "type=local,dest=$out" .
ls -l "$out"
