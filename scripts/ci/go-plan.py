#!/usr/bin/env python3
"""Split the Go suite into shards of about equal length for GitHub Actions.

    scripts/ci/go-plan.py --shards 5 --out .work/go-plan [PACKAGE ...]

writes plan-0.txt to plan-4.txt (fewer when there are fewer packages)
and prints their numbers as a JSON list; each plan is a list for scripts/test.sh's
TEST_PLAN: one line per `go test`, "PACKAGE [RUN-REGEX]". With packages
given, only those are planned (gh-test.sh --go ./internal/x).

How long a package takes is not known before it runs, so the size of its
test files stands in for it: in this suite the two largest by that
measure (internal/httpapi and internal/files) are also the two slowest,
by far. A package larger than one shard's share is split by its test
functions (Test, Fuzz and Example, each weighed by the length of its own
source), so internal/httpapi, a third of the suite, spreads over several
shards instead of being one long pole. Then the parts are packed largest
first, each onto the lightest shard. The result depends only on the
sources: the same commit always gives the same shards.

Each line's -run is anchored (^(A|B)$), so a part runs its own top-level
tests and their subtests, never another part's.
"""

import argparse
import json
import os
import re
import subprocess
import sys
from pathlib import Path

# Packages much slower than their test files' size says, with the factor
# measured: internal/files' crash tests start a process per case, and the
# package took 16 minutes at a load of 50 against internal/httpapi's 10 to
# 12 with four times the test code (scripts/test.sh, 2026-11-27). A new
# entry needs a measurement like that one.
SLOW = {"hearth/internal/files": 4.0}

# Splitting a package compiles its test binary once per part (a minute or
# two with -race for internal/httpapi), so only packages at least this
# heavy are split; a small selection then stays one run per package.
MIN_SPLIT = 200_000

FUNC = re.compile(r"^func ((?:Test|Fuzz|Example)\w*)\(", re.MULTILINE)


def packages(selected):
    """(import path, folder, test files) of each package with tests."""
    args = ["go", "list", "-json=ImportPath,Dir,TestGoFiles,XTestGoFiles"] + (selected or ["./..."])
    out = subprocess.run(args, check=True, capture_output=True, text=True).stdout
    dec = json.JSONDecoder()
    i, pkgs = 0, []
    while i < len(out):
        while i < len(out) and out[i].isspace():
            i += 1
        if i >= len(out):
            break
        p, i = dec.raw_decode(out, i)
        files = (p.get("TestGoFiles") or []) + (p.get("XTestGoFiles") or [])
        if files:
            pkgs.append((p["ImportPath"], p["Dir"], [os.path.join(p["Dir"], f) for f in files]))
    return pkgs


def functions(files):
    """Each test function's name and the length of its source."""
    out = {}
    for f in files:
        src = Path(f).read_text(errors="replace")
        starts = [(m.start(), m.group(1)) for m in FUNC.finditer(src)]
        # A function runs to the next top-level func (or the end).
        bounds = [m.start() for m in re.finditer(r"^func ", src, re.MULTILINE)] + [len(src)]
        for pos, name in starts:
            if name == "TestMain":
                continue
            end = next(b for b in bounds if b > pos)
            out[name] = out.get(name, 0) + (end - pos)
    return out


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--shards", type=int, required=True)
    ap.add_argument("--out", required=True)
    ap.add_argument("packages", nargs="*")
    a = ap.parse_args()
    if a.shards < 1:
        sys.exit("--shards must be 1 or more")

    units = []  # (weight, package, run regex or "")
    pkgs = packages(a.packages)
    weights = {path: SLOW.get(path, 1.0) * sum(os.path.getsize(f) for f in files) for path, _, files in pkgs}
    share = sum(weights.values()) / a.shards
    for path, _, files in pkgs:
        w = weights[path]
        funcs = functions(files)
        parts = min(a.shards, int(w // share) + 1) if w > share and w >= MIN_SPLIT else 1
        if parts == 1 or len(funcs) < parts:
            units.append((w, path, ""))
            continue
        # Largest functions first, each into the lightest part.
        bins = [[0, []] for _ in range(parts)]
        for name, size in sorted(funcs.items(), key=lambda kv: (-kv[1], kv[0])):
            b = min(bins, key=lambda b: b[0])
            b[0] += size
            b[1].append(name)
        total = sum(funcs.values()) or 1
        for size, names in bins:
            units.append((w * size / total, path, "^(" + "|".join(sorted(names)) + ")$"))

    shards = [[0.0, []] for _ in range(a.shards)]
    for w, path, run in sorted(units, key=lambda u: (-u[0], u[1], u[2])):
        s = min(shards, key=lambda s: s[0])
        s[0] += w
        s[1].append(f"{path} {run}".rstrip())

    # Shards left empty (fewer packages than shards) are not written: the
    # workflow starts one job per plan file, listed on stdout as JSON.
    os.makedirs(a.out, exist_ok=True)
    written = []
    for w, lines in shards:
        if not lines:
            continue
        i = len(written)
        Path(a.out, f"plan-{i}.txt").write_text("\n".join(lines) + "\n")
        print(f"shard {i}: {len(lines)} runs, {w / 1e3:.0f} kB of tests", file=sys.stderr)
        written.append(i)
    print(json.dumps(written))


if __name__ == "__main__":
    main()
