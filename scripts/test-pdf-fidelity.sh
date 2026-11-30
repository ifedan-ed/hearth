#!/usr/bin/env bash
# The PDF editing fidelity harness (docs/decisions.md, "PDF editing
# fidelity"; internal/pdfops/fidelity_test.go): every operation of the PDF
# workspace applied to a corpus of public PDFs, each result compared with
# the original by PDFium's pictures, poppler's (a second renderer, for the
# failures), qpdf's reading of the structure, and pyHanko for signatures.
# Writes report.md and report.html with pictures of every pixel failure.
#
#   scripts/test-pdf-fidelity.sh                     the whole corpus
#   scripts/test-pdf-fidelity.sh --quick             the committed files only (what the ordinary run does)
#   scripts/test-pdf-fidelity.sh --file tracemonkey.pdf --op edit_line,redact_box
#   scripts/test-pdf-fidelity.sh --engine path/to/hearth-pdf   another engine (default pdf/bin)
#   scripts/test-pdf-fidelity.sh --out DIR           where the report goes (default .work/fidelity)
#
# Needs: the engine (scripts/build-pdf-engine.sh), the recognition helper
# for Recognise text (scripts/build-ocr-helper.sh; without it that
# operation is skipped), Docker, the tools image
# (scripts/pdftools/build.sh, built here when missing), the pyHanko image
# for signature checks (scripts/pyhanko/build.sh), and web/node_modules
# for the browser's save path (npm ci in web/). Corpus files not in git are
# downloaded once into .work/fidelity-corpus by their pinned URLs and
# checked against their SHA-256 (internal/pdfops/fidelity/corpus.json).
# A heavy run: it waits for room (loadwait).
set -euo pipefail
cd "$(dirname "$0")/.."
export GOTOOLCHAIN=auto

mode=full engine=$PWD/pdf/bin/hearth-pdf out=$PWD/.work/fidelity files= ops=
while [ $# -gt 0 ]; do
  case "$1" in
    --quick) mode=quick ;;
    --file) files=$2; shift ;;
    --op) ops=$2; shift ;;
    --engine) engine=$(realpath "$2"); shift ;;
    --out) out=$(realpath -m "$2"); shift ;;
    *) echo "unknown option $1" >&2; exit 2 ;;
  esac
  shift
done
[ -x "$engine" ] || { echo "no engine at $engine (scripts/build-pdf-engine.sh)" >&2; exit 1; }
docker image inspect hearth-pdftools-test >/dev/null 2>&1 || scripts/pdftools/build.sh
models=$(dirname "$engine")/models
mkdir -p "$out"
if [ -x ocr/bin/hearth-ocr ]; then
  export TEST_OCR_HELPER=$PWD/ocr/bin/hearth-ocr TEST_OCR_MODELS=$PWD/ocr/bin/models
fi

TEST_PDF_ENGINE=$engine TEST_PDF_MODELS=$models FIDELITY=$mode FIDELITY_FILE=$files FIDELITY_OP=$ops \
  FIDELITY_OUT=$out FIDELITY_CORPUS=$PWD/.work/fidelity-corpus FIDELITY_POPPLER=1 \
  /usr/local/bin/loadwait go test ./internal/pdfops -run '^TestFidelity$' -count=1 -v -timeout 4h | grep -v '^=== ' || status=$?
echo "report: $out/report.md"
exit "${status:-0}"
