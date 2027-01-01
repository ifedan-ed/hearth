#!/usr/bin/env python3
"""block.py FILE HEADING [N]: the Nth (from 0) fenced block under a heading
of the manual, as a reader would copy it."""
import re, sys, textwrap
path, head = sys.argv[1:3]
n = int(sys.argv[3]) if len(sys.argv) > 3 else 0
inside, fence, cur, out = False, False, [], []
for line in open(path):
    if not fence and re.match(r"#+ ", line):
        inside = line.lstrip("#").strip() == head
        continue
    if inside and line.strip().startswith("```"):
        if fence:
            out.append(textwrap.dedent("".join(cur)))
            cur = []
        fence = not fence
        continue
    if fence:
        cur.append(line)
if n >= len(out):
    sys.exit(f"{path}: no block {n} under {head!r} ({len(out)} there)")
sys.stdout.write(out[n])
