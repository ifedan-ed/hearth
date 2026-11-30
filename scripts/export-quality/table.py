"""The export scores as a Markdown table, one row per file; with a second
file of scores (an older engine's), each cell shows before -> after.

    python3 -I table.py AFTER.jsonl [BEFORE.jsonl]
"""
import json
import sys

COLS = ["score", "text", "order", "paragraphs", "headings", "lists", "tables", "fonts", "images"]


def load(path):
    with open(path) as f:
        return {r["file"]: r for r in map(json.loads, f) if r}


def cell(v):
    return "-" if v is None else f"{v:.2f}"


after = load(sys.argv[1])
before = load(sys.argv[2]) if len(sys.argv) > 2 else None
print("| file | " + " | ".join(COLS) + " | paragraphs (export/source) |")
print("|" + "---|" * (len(COLS) + 2))
for name in sorted(after):
    a, b = after[name], (before or {}).get(name)
    if "error" in a:
        print(f"| {name} | {a['error']} failed |" + " |" * len(COLS))
        continue
    cells = []
    for c in COLS:
        if before is not None and b is not None and "error" not in b and b.get(c) != a.get(c):
            cells.append(f"{cell(b.get(c))} → {cell(a.get(c))}")
        else:
            cells.append(cell(a.get(c)))
    pc = a.get("paragraph_count", {})
    src = pc.get("source")
    print(f"| {name} | " + " | ".join(cells) + f" | {pc.get('export')}/{'-' if src is None else src} |")
scored = [a["score"] for a in after.values() if a.get("score") is not None]
if scored:
    print(f"\nMean score over {len(scored)} files: {sum(scored) / len(scored):.3f}")
    if before:
        bs = [before[n]["score"] for n in after if n in before and before[n].get("score") is not None and after[n].get("score") is not None]
        an = [after[n]["score"] for n in after if n in before and before[n].get("score") is not None and after[n].get("score") is not None]
        if bs:
            print(f"Before, over the same {len(bs)} files: {sum(bs) / len(bs):.3f}; after: {sum(an) / len(an):.3f}")
