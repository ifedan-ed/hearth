#!/usr/bin/env bash
# The photo design's pictures (web/src/screens/signin/photos): each
# original (a folder of <slug>.jpg, fetched from the sources named in
# photos/LICENCES.md; the originals are not in the repository) cropped to
# 16:10 and written at three widths as AVIF, plus one JPEG for a browser
# without AVIF. The placeholders and mean colours in photos.ts and
# photo.css belong to the same crops: a new picture needs both.
#
#   scripts/signin-photos/make.sh /path/to/originals
#
# Needs ImageMagick (magick) and libavif's avifenc.
set -euo pipefail
src=${1:?the folder of originals}
cd "$(dirname "$0")/../.."
out=web/src/screens/signin/photos
tmp=$(mktemp -d "$PWD/.work/signin-photos.XXXXXX")
trap 'rm -rf "$tmp"' EXIT
for f in "$src"/*.jpg; do
  s=$(basename "$f" .jpg)
  for w in 2400 1600 960; do
    h=$((w * 10 / 16))
    magick "$f" -auto-orient -resize "${w}x${h}^" -gravity center -extent "${w}x${h}" -strip "$tmp/$s-$w.png"
    avifenc -q 50 -s 4 -j 4 "$tmp/$s-$w.png" "$out/$s-$w.avif" >/dev/null
  done
  magick "$tmp/$s-1600.png" -quality 76 -interlace Plane "$out/$s-1600.jpg"
done
du -sh "$out"
