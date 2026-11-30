"""One line from a DSS summary (scripts/dss/Validate.java's summary.json)
for the signing test's summary: each signature and timestamp with the
format DSS recognised, its indication and sub-indication. Exits 1 unless
every signature is TOTAL_PASSED (scripts/test-signing-legal.sh)."""

import json
import sys

s = json.load(open(sys.argv[1]))
parts = []
for i in s["items"]:
    sub = "/" + i["sub_indication"] if i["sub_indication"] else ""
    parts.append(f"{i['kind']} {i['signed_by']}: {i['format'] or ''} {i['indication']}{sub}".replace("  ", " "))
print("; ".join(parts))
sys.exit(0 if s["signatures_count"] > 0 and s["valid_signatures_count"] == s["signatures_count"] else 1)
