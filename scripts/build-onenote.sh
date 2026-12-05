#!/usr/bin/env bash
# Build the OneNote reader (onenote/: hearth-onenote over msiemens'
# onenote.rs) to WebAssembly, into internal/notes/importer/onenote/wasm,
# where the Go server embeds it, through the Dockerfile's own onenote
# stage: the same pinned Rust image, parser revision and lock file as the
# release image. Go builds and tests made without it cannot read OneNote's
# own files (the importer says so; its tests skip). A heavy build, so it
# waits for room (loadwait).
#
#   scripts/build-onenote.sh
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
cd "$(dirname "$0")/.."
out=internal/notes/importer/onenote/wasm
tmp=$(mktemp -d .onenote-build.XXXXXX)
trap 'rm -rf "$tmp"' EXIT
/usr/local/bin/loadwait docker buildx build --target onenote-out --output "type=local,dest=$tmp" .
install -m 644 "$tmp/hearth-onenote.wasm" "$out/hearth-onenote.wasm"
ls -l "$out/hearth-onenote.wasm"
sha256sum "$out/hearth-onenote.wasm"
