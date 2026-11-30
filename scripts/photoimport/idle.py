"""Waits until the throwaway Immich's job queues are empty (it reads new
uploads and makes thumbnails in the background), so a snapshot of its
database changes only by what the test does. Exits 1 after ten minutes.

    idle.py IMMICH_URL SEED_JSON
"""

import json
import os
import sys
import time

sys.path.insert(0, os.path.dirname(__file__))
from immich import login  # noqa: E402

admin = login(sys.argv[1], "admin@example.org", json.load(open(sys.argv[2]))["password"])
deadline = time.time() + 600
quiet = 0
while time.time() < deadline:
    qs = admin.call("GET", "/queues")
    busy = 0
    for q in qs if isinstance(qs, list) else qs.values():
        st = q.get("statistics") or q.get("jobCounts") or {}
        busy += sum(st.get(k, 0) for k in ("active", "waiting", "delayed"))
    quiet = quiet + 1 if busy == 0 else 0
    if quiet >= 3:
        sys.exit(0)
    time.sleep(2)
sys.exit(1)
