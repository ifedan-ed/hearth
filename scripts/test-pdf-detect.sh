#!/usr/bin/env bash
# The detection corpus (docs/decisions.md, "Detecting places to sign or
# fill"; internal/pdfops/detect_corpus_test.go): public forms with
# hand-made labels (internal/pdfdetect/testdata/corpus.json), each
# analysed, precision and recall per kind held to the recorded floors,
# and the time a page takes. The ordinary Go run uses the three committed
# files; this runs the whole list (downloaded once into
# .work/detect-corpus by pinned URL and SHA-256) and two scans made from
# labelled pages, read through Recognise text as on the server (the
# recognition helper, scripts/build-ocr-helper.sh).
# On a test machine: x86run go-test <worktree> --detect
#
#   scripts/test-pdf-detect.sh              the whole corpus
#   scripts/test-pdf-detect.sh --out DIR    where detect-report.md goes (default .work/detect)
#   scripts/test-pdf-detect.sh --corpus DIR where the corpus is kept (default .work/detect-corpus):
#                                           a file whose source refuses the machine is put there
#                                           beforehand (checked against its SHA-256 as always)
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
cd "$(dirname "$0")/.."
export GOTOOLCHAIN=auto
out=$PWD/.work/detect corpus=
while [ $# -gt 0 ]; do
  case $1 in
    --out) out=$(realpath -m "$2"); shift ;;
    --corpus) corpus=$(realpath -m "$2"); shift ;;
    *) echo "unknown option $1" >&2; exit 2 ;;
  esac
  shift
done
[ -x pdf/bin/hearth-pdf ] || { echo "no engine (scripts/build-pdf-engine.sh)" >&2; exit 1; }
[ -x ocr/bin/hearth-ocr ] || { echo "no recognition helper (scripts/build-ocr-helper.sh)" >&2; exit 1; }
mkdir -p "$out"
TEST_PDF_ENGINE=$PWD/pdf/bin/hearth-pdf TEST_OCR_HELPER=$PWD/ocr/bin/hearth-ocr TEST_OCR_MODELS=$PWD/ocr/bin/models DETECT_CORPUS=full DETECT_OUT=$out DETECT_CORPUS_DIR=$corpus \
  /usr/local/bin/loadwait go test ./internal/pdfops -run '^TestDetectCorpus$' -count=1 -v -timeout 1h | grep -v '^=== '
echo "report: $out/detect-report.md"
