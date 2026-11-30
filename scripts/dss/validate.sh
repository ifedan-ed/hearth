#!/usr/bin/env bash
# Validate a signed PDF with DSS against only the given trust anchors.
#
#   validate.sh <file.pdf> <anchor.pem|der> [<more anchors>...] <out-dir>
#
# Writes to out-dir: simple-report.xml, detailed-report.xml,
# etsi-validation-report.xml and summary.json (also printed). The container
# has no network, so DSS can only use revocation data embedded in the PDF.
# Files are mounted read-only one by one, so paths may live anywhere.
# Exit status: 0 when every signature is TOTAL_PASSED, 1 otherwise, 2 on usage.
set -euo pipefail
if [ $# -lt 3 ]; then
  echo "usage: $0 <file.pdf> <anchor.pem|der> [<more anchors>...] <out-dir>" >&2
  exit 2
fi
args=("$@")
pdf=$(realpath -e "${args[0]}")
out=${args[$#-1]}
mkdir -p "$out"
out=$(realpath "$out")

mounts=(-v "$pdf:/in/doc.pdf:ro" -v "$out:/out")
anchors=()
for ((i = 1; i < $# - 1; i++)); do
  a=$(realpath -e "${args[$i]}")
  mounts+=(-v "$a:/in/anchor$i:ro")
  anchors+=("/in/anchor$i")
done

# Run as the caller so the reports belong to them, not to root.
docker run --rm --network none --user "$(id -u):$(id -g)" "${mounts[@]}" \
  hearth-dss-test /out /in/doc.pdf "${anchors[@]}"

# All signatures passed and there is at least one.
python3 -I -c '
import json, sys
s = json.load(open(sys.argv[1]))
ok = s["signatures_count"] > 0 and s["valid_signatures_count"] == s["signatures_count"]
sys.exit(0 if ok else 1)' "$out/summary.json"
