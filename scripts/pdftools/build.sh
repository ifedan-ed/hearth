#!/usr/bin/env bash
# Build the fidelity harness's tools image (hearth-pdftools-test): qpdf,
# pikepdf and poppler (scripts/pdftools/Dockerfile).
set -euo pipefail
cd "$(dirname "$0")"
/usr/local/bin/loadwait docker build -q -t hearth-pdftools-test .
