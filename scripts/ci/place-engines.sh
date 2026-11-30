#!/usr/bin/env bash
# scripts/ci/place-engines.sh DIR - put the engines the workflow's engines
# job made (DIR/engine-NAME/engine-NAME.tar, one folder per downloaded
# artifact) where the tests and builds look for them
# (scripts/ci/engines.sh path NAME). Each is a tar, not loose files,
# because artifacts lose file modes and the engines are programs; only
# the engines downloaded are placed, so a job takes just those it needs.
set -euo pipefail
cd "$(dirname "$0")/../.."
dir=${1:?folder of downloaded artifacts}
n=0
for tar in "$dir"/engine-*/engine-*.tar; do
  [ -e "$tar" ] || continue
  name=$(basename "$tar" .tar); name=${name#engine-}
  out=$(scripts/ci/engines.sh path "$name")
  mkdir -p "$out"
  tar -xf "$tar" -C "$out"
  echo "placed $name in $out"
  n=$((n + 1))
done
[ "$n" -gt 0 ] || { echo "place-engines: nothing in $dir" >&2; exit 1; }
