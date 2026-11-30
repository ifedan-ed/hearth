#!/usr/bin/env bash
# scripts/ci/fetch-samples.sh DIR - the public sample books the speed
# tests read (pdf.spec, reader.spec: web/e2e/README.md, "A complete local
# run"), fetched into DIR unless already there. The workflow caches DIR,
# so each book is fetched once, not once per shard.
set -euo pipefail
dir=${1:?folder}
mkdir -p "$dir"
cd "$dir"
get() { [ -s "$1" ] || curl -fsSL --retry 3 -o "$1" "$2"; }
get thinkpython2.pdf https://greenteapress.com/thinkpython2/thinkpython2.pdf
get pdfref.pdf https://opensource.adobe.com/dc-acrobat-sdk-docs/pdfstandards/PDF32000_2008.pdf
get moby-dick.epub https://github.com/IDPF/epub3-samples/releases/download/20230704/moby-dick.epub
ls -l
