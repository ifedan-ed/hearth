#!/usr/bin/env bash
# Build the PDF engine (pdf/: hearth-pdf in the engine's workspace,
# projects/hearth-pdfcraft) and its OCR models into pdf/bin through the
# Dockerfile's own pdfengine stage: the same pinned Rust image, engine
# commit (pdf/ENGINE_REV, from the engine's checkout:
# scripts/lib/pdf-engine-git.sh) and lock file as the release image. The
# Go tests (TEST_PDF_ENGINE) and the browser tests (scripts/e2e-server.sh)
# use pdf/bin when it is there. A heavy build, so it waits for room
# (loadwait).
#
#   scripts/build-pdf-engine.sh
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
cd "$(dirname "$0")/.."
out=pdf/bin
. scripts/lib/pdf-engine-git.sh
rm -rf "$out"
/usr/local/bin/loadwait docker buildx build --build-context "$pdf_engine_context" --target pdfengine-out --output "type=local,dest=$out" .
# The export keeps ADD --chmod's file modes but leaves the folder without
# x, which a non-root test server could not enter.
chmod 755 "$out/models"
ls -l "$out" "$out/models"
