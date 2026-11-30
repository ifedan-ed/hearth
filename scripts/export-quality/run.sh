#!/usr/bin/env bash
# Scores the PDF-to-Word export over a corpus: each file exported to Word
# and scored against what a perfect export holds (score.py says which).
#
#   scripts/export-quality/run.sh ENGINE OUTDIR [DIR...]
#
# ENGINE is a hearth-pdf binary (pdf/bin/hearth-pdf, or an older one to
# compare with). Each DIR's PDFs are exported to Word by ENGINE and scored
# by score.py; a Word or PowerPoint file with the same name beside a PDF is
# its source, or a NAME.truth.txt written by hand (score.py's read_truth).
# With no DIR: the generated corpus (made once into
# .work/export-corpus by make_corpus.py) and the fidelity harness's public
# corpus (.work/fidelity-corpus, fetched by scripts/test-pdf-fidelity.sh).
# Writes OUTDIR/scores.jsonl, OUTDIR/scores.md and the exports.
set -euo pipefail
shopt -s nullglob  # a missing or empty folder is skipped, not read as a file
here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../.." && pwd)
engine=$(realpath "$1")
out=$(realpath -m "$2")
shift 2
dirs=("$@")
if [ ${#dirs[@]} -eq 0 ]; then
  [ -d "$root/.work/export-corpus" ] || python3 -I "$here/make_corpus.py" "$root/.work/export-corpus" >/dev/null
  dirs=("$root/.work/export-corpus" "$root/.work/fidelity-corpus")
fi
mkdir -p "$out"
: > "$out/scores.jsonl"
for d in "${dirs[@]}"; do
  for pdf in "$d"/*.pdf; do
    name=$(basename "$pdf" .pdf)
    job=$(mktemp -d)
    trap 'rm -rf "$job"' EXIT
    cp "$pdf" "$job/in.pdf"
    # One job per file, as the server runs it (doc_open, doc_export_office).
    if printf '[{"tool":"doc_open","args":{"path":"in.pdf"}},{"tool":"doc_export_office","args":{"doc":1,"path":"out.docx"}}]' \
      | timeout 300 "$engine" run --root "$job" > "$job/report.json" 2>/dev/null && [ -s "$job/out.docx" ]; then
      cp "$job/out.docx" "$out/$name.docx"
      src=""
      for ext in docx pptx truth.txt; do [ -f "$d/$name.$ext" ] && src="$d/$name.$ext"; done
      score=$(python3 -I "$here/score.py" "$pdf" "$out/$name.docx" ${src:+"$src"} 2>/dev/null) || score=''
      [ -n "$score" ] || score='{"error":"score"}'
    else
      score='{"error":"export"}'
    fi
    # The file's name as JSON (quotes and backslashes in it escaped).
    printf '{"file":%s,%s\n' "$(python3 -Ic 'import json,sys; print(json.dumps(sys.argv[1]))' "$name")" "${score#\{}" >> "$out/scores.jsonl"
    rm -rf "$job"
  done
done
python3 -I "$here/table.py" "$out/scores.jsonl" > "$out/scores.md"
cat "$out/scores.md"
