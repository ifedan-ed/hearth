#!/usr/bin/env bash
# The presentations' layout check (internal/slides/layoutcheck): every
# theme times every kind (internal/slides/slidestest's corpus, its texts as
# long as the layout allows, and right-to-left, non-Latin, long words and
# addresses) written as .pptx, drawn as PDF by LibreOffice (the Gotenberg
# image pinned below, a second program to check against; Hearth itself
# runs none) and by Hearth Office's own converter (x2t,
# in the image scripts/office-engines.sh pins, with the font lists the
# engine makes at start), and every drawn word held to its box. A finding
# fails. Also proves the check catches a known faulty deck in both.
#
#   scripts/test-slides.sh            run it; PDFs and .pptx kept in .work/slides-check
#   scripts/test-slides.sh --reports  the reports' corpus instead (internal/reports:
#                                     every word inside the page's margins), kept in
#                                     .work/reports-check; scripts/test-reports.sh says so
#
# Throwaway containers named for this run's process id, no network for
# Hearth Office, removed afterwards by exact name. Needs pdftotext.
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
cd "$(dirname "$0")/.."
export GOTOOLCHAIN=auto
what=slides
if [ "${1:-}" = --reports ]; then what=reports; shift; fi
id=$$
gt=hearth-test-slides-gotenberg-$id ho=hearth-test-slides-office-$id
gotenberg=gotenberg/gotenberg:8.38.1@sha256:aa552cc115db488e0f0bcb07446aac13071ad51505b642c84bb894500907b42b
office=${HEARTH_OFFICE_IMAGE:-$(sed -n 's/^image=\${HEARTH_OFFICE_IMAGE:-\(.*\)}$/\1/p' scripts/office-engines.sh)}
out=$PWD/.work/$what-check
work=$out/x2t
cleanup() { docker rm -f "$gt" "$ho" >/dev/null 2>&1 || true; }
trap cleanup EXIT
rm -rf "$out" && mkdir -p "$work" && chmod 0777 "$work"

docker run -d --name "$gt" --memory 2g -p 127.0.0.1::3000 "$gotenberg" >/dev/null
# Hearth Office idle (its services are not needed, only its converter),
# with the font lists its start script makes: x2t finds Calibri's twin
# Carlito, and Cambria's Caladea, through them, as the editor does.
docker run -d --name "$ho" --network none --memory 2g --entrypoint sleep -v "$work:/work" "$office" infinity >/dev/null
dir=/var/www/euro-office/documentserver
docker exec "$ho" sh -c "LD_LIBRARY_PATH=$dir/server/FileConverter/bin $dir/server/tools/allfontsgen --input=$dir/core-fonts \
  --allfonts-web=$dir/sdkjs/common/AllFonts.js --allfonts=$dir/server/FileConverter/bin/AllFonts.js --images=$dir/sdkjs/common/Images \
  --selection=$dir/server/FileConverter/bin/font_selection.bin --output-web=$dir/fonts --use-system=true --use-system-user-fonts=false" >/dev/null
port=$(docker port "$gt" 3000/tcp | head -1 | sed 's/.*://')
until curl -fsS "http://127.0.0.1:$port/health" >/dev/null 2>&1; do sleep 0.5; done

export TEST_GOTENBERG_URL=http://127.0.0.1:$port TEST_HEARTH_OFFICE_X2T=$ho TEST_HEARTH_OFFICE_WORK=$work
if [ "$what" = reports ]; then
  TEST_REPORTS_OUT=$out /usr/local/bin/loadwait go test -count=1 -timeout 20m ./internal/reports/docx -run 'TestTheCorpusIsDrawnInsideThePage' "$@"
else
  TEST_SLIDES_OUT=$out /usr/local/bin/loadwait go test -count=1 -timeout 40m ./internal/slides/layoutcheck -run 'TestTheCorpusIsDrawnAsLaidOut|TestTheCheckCatchesAFaultyDeck' "$@"
fi
