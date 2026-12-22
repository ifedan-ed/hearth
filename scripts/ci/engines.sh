#!/usr/bin/env bash
# scripts/ci/engines.sh key|build|path NAME - the engines and WebAssembly
# parts the tests need, for the GitHub workflow: what each is built from
# (its cache key), how it is built, and where it lands. The one table of
# them, so the workflow's cache, build and artifact steps cannot drift
# apart.
#
#   NAME      built by                          lands in
#   pdf       scripts/build-pdf-engine.sh       pdf/bin
#   pdftext   scripts/build-pdf-text.sh         web/src/screens/pdf/textedit/pkg
#   crypt     scripts/build-crypt.sh            web/src/crypt/pkg
#   onenote   scripts/build-onenote.sh          internal/notes/importer/onenote/wasm
#   image     scripts/build-image-engine.sh     imageops/bin (with the image's static ffmpeg)
#   ocr       scripts/build-ocr-helper.sh       ocr/bin
#
# The key is a hash of everything the build reads: the part's own folder,
# its build script, and its stages of the Dockerfile (only those, so a
# change elsewhere in the Dockerfile, a Go version for one, rebuilds
# nothing here). A part is built on GitHub once per key and then restored
# from the cache; a change to its sources is a new key, never a stale
# build.
#
# Typst and restic are fetched (scripts/fetch-typst.sh, fetch-restic.sh)
# where they are needed: a download, not a build.
set -euo pipefail
cd "$(dirname "$0")/../.."
action=${1:?key, build or path} name=${2:?engine name}

# stages FIRST LAST: the Dockerfile's lines from stage FIRST to stage LAST.
stages() { sed -n "/ AS $1\$/,/ AS $2\$/p" Dockerfile; }

case "$name" in
pdf | pdftext)
  srcs=(pdf scripts/build-pdf-engine.sh scripts/build-pdf-text.sh scripts/lib/pdf-engine-git.sh)
  text() { stages pdfbase pdfengine-out; }
  if [ "$name" = pdf ]; then out=pdf/bin script=scripts/build-pdf-engine.sh
  else out=web/src/screens/pdf/textedit/pkg script=scripts/build-pdf-text.sh; fi ;;
crypt) srcs=(crypt scripts/build-crypt.sh) out=web/src/crypt/pkg script=scripts/build-crypt.sh
  text() { stages crypt crypt-pkg; } ;;
onenote) srcs=(onenote scripts/build-onenote.sh) out=internal/notes/importer/onenote/wasm script=scripts/build-onenote.sh
  text() { stages onenote onenote-out; } ;;
image) srcs=(imageops scripts/build-image-engine.sh) out=imageops/bin script=scripts/build-image-engine.sh
  text() { stages imageops imageops-test; stages ffmpeg ffmpeg-out; } ;;
ocr) srcs=(ocr scripts/build-ocr-helper.sh) out=ocr/bin script=scripts/build-ocr-helper.sh
  text() { stages ocr ocr-out; } ;;
*) echo "engines.sh: no engine $name" >&2; exit 2 ;;
esac

case "$action" in
key)
  # Tracked files only (git ls-files), so build outputs inside a source
  # folder (pdf/bin, imageops/bin) never change the key.
  sum=$({ git ls-files -s -- "${srcs[@]}"; text; } | sha256sum | cut -c1-20)
  echo "engine-$name-$sum" ;;
path) echo "$out" ;;
build)
  if [ "$name" = pdf ] || [ "$name" = pdftext ]; then
    # The engine's commit, made from its files in the copy
    # (scripts/ci/engine-commit.sh), must be the one pdf/ENGINE_REV names.
    rev=$(scripts/ci/engine-commit.sh . HEAD:.engine/pdfcraft)
    [ "$rev" = "$(cat pdf/ENGINE_REV)" ] || {
      echo "engines.sh: the engine's files give commit $rev, pdf/ENGINE_REV names $(cat pdf/ENGINE_REV)" >&2; exit 1; }
    export PDF_ENGINE_CHECKOUT=$PWD
  fi
  "$script"
  # The picture engine's own tests, once per change to its sources: after
  # the build, whose native libraries and crates they share.
  if [ "$name" = image ]; then scripts/test-image-engine.sh; fi ;;
*) echo "engines.sh: no action $action" >&2; exit 2 ;;
esac
