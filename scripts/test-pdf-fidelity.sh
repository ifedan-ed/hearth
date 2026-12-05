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
#   scripts/test-pdf-fidelity.sh --corpus DIR        where the corpus is kept (default .work/fidelity-corpus):
#                                                    a folder that already holds the files, for a machine
#                                                    a source refuses (hud.gov answers a data centre 403)
#
# Needs: the engine (scripts/build-pdf-engine.sh), the recognition helper
# for Recognise text (scripts/build-ocr-helper.sh; without it that
# operation is skipped) and Docker. The tools image
# (scripts/pdftools/build.sh), the pyHanko image for signature checks
# (scripts/pyhanko/build.sh) and web/node_modules for the browser's save
# path (npm ci in web/) are made here when missing, so the harness runs
# whole on a machine that has only the checkout and the engine (a test
# machine: `the test runner go-test WORKTREE --fidelity`, through scripts/test.sh).
# Corpus files not in git are
# downloaded once into .work/fidelity-corpus by their pinned URLs and
# checked against their SHA-256 (internal/pdfops/fidelity/corpus.json).
# A heavy run: it waits for room (loadwait).
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
cd "$(dirname "$0")/.."
export GOTOOLCHAIN=auto

mode=full engine=$PWD/pdf/bin/hearth-pdf out=$PWD/.work/fidelity corpus=$PWD/.work/fidelity-corpus files= ops=
while [ $# -gt 0 ]; do
  case "$1" in
    --quick) mode=quick ;;
    --file) files=$2; shift ;;
    --op) ops=$2; shift ;;
    --engine) engine=$(realpath "$2"); shift ;;
    --out) out=$(realpath -m "$2"); shift ;;
    --corpus) corpus=$(realpath -m "$2"); shift ;;
    *) echo "unknown option $1" >&2; exit 2 ;;
  esac
  shift
done
[ -x "$engine" ] || { echo "no engine at $engine (scripts/build-pdf-engine.sh)" >&2; exit 1; }
# The tools image and the pyHanko image are made here when missing, and
# what this run made it removes when it ends: on a test machine their
# presence makes four Go tests run that cannot work there (their temp
# folders are in the job's own /tmp, which the machine's Docker does not
# see; docs/todo.md, "Tests on the test machines"), so they are left as
# found. Without the pyHanko image the harness would still pass, with the
# signature checks left out: never by oversight.
made=()
drop() { [ ${#made[@]} -eq 0 ] || docker rmi "${made[@]}" >/dev/null 2>&1 || true; }
trap drop EXIT
docker image inspect hearth-pdftools-test >/dev/null 2>&1 || { scripts/pdftools/build.sh; made+=(hearth-pdftools-test); }
docker image inspect hearth-pyhanko-test >/dev/null 2>&1 || { /usr/local/bin/loadwait scripts/pyhanko/build.sh; made+=(hearth-pyhanko-test); }
# web/node_modules: the browser's save path; without it those operations skip.
[ -d web/node_modules/pdfjs-dist ] || (cd web && /usr/local/bin/loadwait npm ci --no-audit --no-fund --loglevel=error)
models=$(dirname "$engine")/models
mkdir -p "$out"
if [ -x ocr/bin/hearth-ocr ]; then
  export TEST_OCR_HELPER=$PWD/ocr/bin/hearth-ocr TEST_OCR_MODELS=$PWD/ocr/bin/models
fi

TEST_PDF_ENGINE=$engine TEST_PDF_MODELS=$models FIDELITY=$mode FIDELITY_FILE=$files FIDELITY_OP=$ops \
  FIDELITY_OUT=$out FIDELITY_CORPUS=$corpus FIDELITY_POPPLER=1 \
  /usr/local/bin/loadwait go test ./internal/pdfops -run '^TestFidelity$' -count=1 -v -timeout 4h | grep -v '^=== ' || status=$?
echo "report: $out/report.md"
exit "${status:-0}"
