#!/usr/bin/env bash
# Opens every presentation the officegen tests make in the office engine
# itself: x2t, from the pinned Hearth Office image, converts each deck to
# a PDF, and TestDecksInEngine checks every slide became a page (a deck
# the engine reads short, or a slide it cannot draw, fails). Writes to
# .work/officegen-engine/. Heavy: the container goes through loadwait.
#
#   scripts/test-officegen-engine.sh
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
cd "$(dirname "$0")/.."
out=$PWD/.work/officegen-engine
rm -rf "$out"
mkdir -p "$out/decks" "$out/pdf"
office=$(sed -n 's/^FROM //p' deploy/office/Dockerfile)

# The decks: every presentation test keeps its file here.
OFFICEGEN_OUT=$out/decks go test -count=1 -run 'Pptx' ./internal/officegen >/dev/null

# x2t as the engine runs it: its fonts listed first (as its start does),
# then one task file per deck, PDF (513) out.
cat >"$out/x2t.sh" <<'IN'
D=/var/www/euro-office/documentserver
B=$D/server/FileConverter/bin
export LD_LIBRARY_PATH=$B:$LD_LIBRARY_PATH
"$D/server/tools/allfontsgen" --input="$D/core-fonts" --allfonts="$B/AllFonts.js" --selection="$B/font_selection.bin" --use-system=true >/dev/null 2>&1
mkdir -p /tmp/x
for f in /in/decks/*.pptx; do
  n=$(basename "$f" .pptx)
  cat >"/tmp/x/$n.xml" <<X
<?xml version="1.0" encoding="utf-8"?>
<TaskQueueDataConvert xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:xsd="http://www.w3.org/2001/XMLSchema">
<m_sFileFrom>$f</m_sFileFrom>
<m_sFileTo>/out/$n.pdf</m_sFileTo>
<m_nFormatTo>513</m_nFormatTo>
<m_sThemeDir>$D/sdkjs/slide/themes</m_sThemeDir>
<m_sAllFontsPath>$B/AllFonts.js</m_sAllFontsPath>
<m_bIsNoBase64>true</m_bIsNoBase64>
</TaskQueueDataConvert>
X
  timeout 120 "$B/x2t" "/tmp/x/$n.xml" >/dev/null 2>&1 || echo "x2t failed on $n" >&2
done
IN
/usr/local/bin/loadwait docker run --rm --name "hearth-officegen-x2t-$$" --cpus 2 --network none \
  -v "$out:/in:ro" -v "$out/pdf:/out" --entrypoint sh "$office" /in/x2t.sh

OFFICEGEN_ENGINE=$out go test -count=1 -run '^TestDecksInEngine$' -v ./internal/officegen | grep -E '^(---|ok|FAIL)|engine '
