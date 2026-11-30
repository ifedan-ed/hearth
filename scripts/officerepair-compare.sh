#!/usr/bin/env bash
# Measures "Repair a copy" against the other repairers on the damage
# corpus (internal/officerepair/testdata): Hearth's own repair, the office
# engine's converter (x2t, from the pinned Hearth Office image) alone on
# each damaged file and after Hearth's repair, and LibreOffice alone (the
# soffice in the Gotenberg image pinned below: a yardstick for this
# measurement only; Hearth itself runs no LibreOffice). Writes everything to
# .work/officerepair-compare/ and prints the table (also compare.txt);
# per-file times are in x2t-times.txt and lo-times.txt. Heavy: run it
# through loadwait (it calls loadwait itself for the containers).
#
#   scripts/officerepair-compare.sh
set -euo pipefail
cd "$(dirname "$0")/.."
export GOTOOLCHAIN=auto
out=$PWD/.work/officerepair-compare
rm -rf "$out"
mkdir -p "$out/x2t" "$out/lo"
office=$(sed -n 's/^FROM //p' deploy/office/Dockerfile)
gotenberg=gotenberg/gotenberg:8.38.1@sha256:aa552cc115db488e0f0bcb07446aac13071ad51505b642c84bb894500907b42b
id=$$

# Hearth's repair: the corpus test writes each damaged file and its copy.
OFFICEREPAIR_DUMP=$out go test -count=1 -run '^TestCorpus$' ./internal/officerepair >/dev/null

# The engine's converter, in the same format (docx to docx and so on),
# one file at a time with its time in milliseconds.
cat >"$out/x2t.sh" <<'EOF'
B=/var/www/euro-office/documentserver/server/FileConverter/bin
cd /in
for f in damaged-* repaired-*; do
  s=$(date +%s%N); timeout 60 $B/x2t "/in/$f" "/out/$f" >/dev/null 2>&1; rc=$?; e=$(date +%s%N)
  echo "$f $rc $(( (e-s)/1000000 ))"
done
EOF
/usr/local/bin/loadwait docker run --rm --name "hearth-repair-x2t-$id" --cpus 2 --network none \
  -v "$out:/in:ro" -v "$out/x2t:/out" --entrypoint sh "$office" /in/x2t.sh >"$out/x2t-times.txt"

# LibreOffice alone: soffice converts each damaged file to its own format
# (it repairs what it can on the way in), one process per file as a
# person's conversion would be.
cat >"$out/lo.sh" <<'EOF'
export HOME=/tmp
cd /in
for f in damaged-*; do
  ext=${f##*.}
  s=$(date +%s%N)
  timeout 90 soffice --headless --norestore --convert-to "$ext" --outdir /tmp/o "/in/$f" >/dev/null 2>&1; rc=$?
  e=$(date +%s%N)
  [ -f "/tmp/o/$f" ] && cp "/tmp/o/$f" "/out/$f"
  rm -rf /tmp/o
  echo "$f $rc $(( (e-s)/1000000 ))"
done
EOF
/usr/local/bin/loadwait docker run --rm --name "hearth-repair-lo-$id" --cpus 2 --network none --user 0 \
  -v "$out:/in:ro" -v "$out/lo:/out" --entrypoint sh "$gotenberg" /in/lo.sh >"$out/lo-times.txt"

OFFICEREPAIR_COMPARE=$out go test -count=1 -run '^TestCompare$' -v ./internal/officerepair | sed -n '/damage /,/never had/p'
