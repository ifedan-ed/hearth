#!/usr/bin/env bash
# The Typst documentation suite (docs/typst-v2.md, step 1): every example
# in typst's documentation (tutorial, guides, reference pages), at the
# typst version Hearth runs, compiled three ways and compared:
#   ref      typst itself, unconfined, with the documentation's fonts and
#            files and its experimental features (what typst's
#            documentation and typst.app show);
#   server   Hearth's export (internal/typst: the jail, Hearth's fonts);
#   browser  Hearth's preview compiler (the same WebAssembly, in Node).
# Differences that are understood are listed in
# scripts/typst-docs/known.json with their reason; anything else fails.
#
# Needs: typst/bin/typst (scripts/fetch-typst.sh), web/node_modules,
# pdftoppm and pdfinfo (poppler), Go. Everything is kept in
# .work/typst-docs; sources are fetched once, at pinned commits.
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
cd "$(dirname "$0")/.."
scripts/fetch-typst.sh >/dev/null
version=$(sed -n 's/^ARG TYPST_VERSION=//p' Dockerfile)
w=$PWD/.work/typst-docs
mkdir -p "$w/src"

# fetch name url tag commit: a shallow clone checked against its commit.
fetch() {
  local d="$w/src/$1"
  if [ ! -d "$d" ]; then git clone -q --depth 1 --branch "$3" "$2" "$d" 2>/dev/null; fi
  [ "$(git -C "$d" rev-parse HEAD)" = "$4" ] || { echo "test-typst-docs: $1 is not at $4" >&2; exit 1; }
}
# The tags of typst 0.14.2 and of its asset crates at that release.
fetch typst https://github.com/typst/typst.git "v$version" b33de9de113c91c184214b299bd7a8eb3070c3ab
fetch assets https://github.com/typst/typst-assets.git "v$version" "$(cat scripts/typst-docs/assets.commit)"
fetch dev-assets https://github.com/typst/typst-dev-assets.git "v$version" "$(cat scripts/typst-docs/dev-assets.commit)"

rm -rf "$w/cases" "$w/files" "$w/reffonts" "$w/ref" "$w/server" "$w/browser" "$w/run"
node scripts/typst-docs/extract.mjs "$w/src/typst" "$w/cases"
mkdir -p "$w/files" "$w/reffonts" "$w/ref" "$w/run"
find "$w/src/dev-assets/files" -type f ! -path '*/fonts/*' -exec cp {} "$w/files/" \;
cp "$w/src/dev-assets/files/fonts/"* "$w/src/assets/files/fonts/"* "$w/reffonts/"

# ref: as typst's documentation builds its examples (docs/src/lib.rs).
cp "$w/files/"* "$w/run/"
for f in "$w/cases/"*.typ; do
  id=$(basename "$f" .typ)
  cp "$f" "$w/run/$id.typ"
  typst/bin/typst compile --root "$w/run" --font-path "$w/reffonts" --ignore-system-fonts --ignore-embedded-fonts \
    --features html,a11y-extras --creation-timestamp 0 "$w/run/$id.typ" "$w/ref/$id.pdf" 2> "$w/ref/$id.err" || true
done

# server: the export path itself, in the jail.
TEST_TYPST="$PWD/typst/bin/typst" TEST_TYPST_FONTS="$PWD/typst/fonts" TEST_TYPST_DOCS="$w" \
  go test ./internal/typst -run '^TestDocsExamples$' -count=1

# browser: the preview's compiler.
(cd web && node --experimental-strip-types scripts/typst-docs-wasm.mjs "$w/cases" "$w/files" "$w/browser")

node scripts/typst-docs/compare.mjs "$w" scripts/typst-docs/known.json
