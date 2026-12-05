#!/usr/bin/env bash
# Build the PDF engine's text model (pdf/text) to WebAssembly for the web
# app's in-place text editor, into web/src/screens/pdf/textedit/pkg,
# through the Dockerfile's own pdftext stage: the same pinned Rust image,
# engine commit (pdf/ENGINE_REV, from the engine's checkout:
# scripts/lib/pdf-engine-git.sh), lock file and wasm-bindgen as the
# release image. A heavy build, so it waits for room (loadwait).
#
#   scripts/build-pdf-text.sh
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
cd "$(dirname "$0")/.."
out=web/src/screens/pdf/textedit/pkg
. scripts/lib/pdf-engine-git.sh
rm -rf "$out"
/usr/local/bin/loadwait docker buildx build --build-context "$pdf_engine_context" --target pdftext-pkg --output "type=local,dest=$out" .
ls -l "$out"
