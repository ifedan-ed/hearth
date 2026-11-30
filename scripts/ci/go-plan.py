#!/usr/bin/env python3
"""Split the Go suite into shards of about equal length for GitHub Actions.

    scripts/ci/go-plan.py --shards 5 --out .work/go-plan [PACKAGE ...]

writes plan-0.txt to plan-4.txt (fewer when there are fewer packages)
and prints their numbers as a JSON list; each plan is a list for scripts/test.sh's
TEST_PLAN: one line per `go test`, "PACKAGE [RUN-REGEX]". With packages
given, only those are planned (gh-test.sh --go ./internal/x).

How long a package takes comes from scripts/ci/go-times.json: each
package's seconds in a real run on GitHub's runners, with -race, parts
summed (--record writes it from the Go jobs' logs). A package not in it
yet is weighed by the size of its test files at the suite's measured
seconds per byte. A package longer than one shard's share is split by
its test functions (Test, Fuzz and Example, each weighed by the length
of its own source), so internal/httpapi spreads over several shards
instead of being one long pole; each extra part costs one more compile
of its test binary (COMPILE). Then the parts are packed longest first,
each onto the lightest shard. The result depends only on the sources and
the times file: the same commit always gives the same shards.

    scripts/ci/go-plan.py --record FILE... (the Go jobs' logs)

rewrites go-times.json from the "ok PACKAGE 12.3s" lines of a run's Go
jobs (gh run view RUN --log, or each job's log), for after the suite's
times have moved.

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

TIMES = Path(__file__).with_name("go-times.json")

# Splitting a package compiles and starts its test binary once more per
# extra part: about a minute with -race for internal/httpapi on GitHub's
# runners (its two halves took 877 and 882 s against 1,700 s whole, run
# 46353554997). Only packages longer than this are split at all, so a
# small selection stays one run per package.
COMPILE = 60.0
MIN_SPLIT = 120.0

# The share of a split package's time in its longest part above which it
# is kept whole from then on (record).
ONE_PART = 0.9

RESULT = re.compile(r"^(?:ok|FAIL)\s+(\S+)\s+([0-9.]+)s", re.MULTILINE)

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


def record(logs):
    """go-times.json from Go jobs' logs: each package's seconds, its parts
    summed (a split package's parts each name it)."""
    secs, parts = {}, {}
    for log in logs:
        # GitHub's logs start each line with a time stamp: dropped.
        text = re.sub(r"^\S+Z ", "", Path(log).read_text(errors="replace"), flags=re.MULTILINE)
        for pkg, t in RESULT.findall(text):
            secs[pkg] = round(secs.get(pkg, 0.0) + float(t), 1)
            parts.setdefault(pkg, []).append(float(t))
    if not secs:
        sys.exit("go-plan: no 'ok PACKAGE 1.2s' lines in those logs")
    # A package that was split but spent nearly all its time in one part
    # has one test function that is most of it (internal/notes/doc's world
    # tests): splitting it only adds a compile, and the planner, which
    # weighs functions by their source's length, cannot see which one.
    # Such packages are kept whole.
    whole = sorted(p for p, ts in parts.items() if len(ts) > 1 and max(ts) >= ONE_PART * sum(ts))
    out = {"about": "seconds per Go package on GitHub's runners with -race (scripts/ci/go-plan.py --record)",
           "seconds": dict(sorted(secs.items())), "whole": whole}
    TIMES.write_text(json.dumps(out, indent=1) + "\n")
    print(f"go-plan: {len(secs)} packages, {sum(secs.values()) / 60:.0f} min in all", file=sys.stderr)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--shards", type=int)
    ap.add_argument("--record", nargs="+", metavar="LOG", help="rewrite go-times.json from these logs")
    ap.add_argument("--out")
    ap.add_argument("packages", nargs="*")
    a = ap.parse_args()
    if a.record:
        record(a.record)
        return
    if not a.shards or not a.out:
        sys.exit("--shards and --out, or --record")
    if a.shards < 1:
        sys.exit("--shards must be 1 or more")

    units = []  # (seconds, package, run regex or "")
    pkgs = packages(a.packages)
    times = json.loads(TIMES.read_text()) if TIMES.exists() else {}
    measured, whole = times.get("seconds", {}), set(times.get("whole", []))
    sizes = {path: sum(os.path.getsize(f) for f in files) for path, _, files in pkgs}
    known = [p for p in sizes if p in measured]
    # Seconds per byte of test source over the measured packages, for the
    # ones not measured yet (a new package, a first run).
    per_byte = (sum(measured[p] for p in known) / max(1, sum(sizes[p] for p in known))) if known else 1e-3
    weights = {p: measured.get(p, sizes[p] * per_byte) for p in sizes}
    share = sum(weights.values()) / a.shards
    for path, _, files in pkgs:
        w = weights[path]
        funcs = functions(files)
        parts = min(a.shards, int(w // share) + 1) if w > share and w >= MIN_SPLIT and path not in whole else 1
        # One function alone longer than a part gains nothing from more
        # parts (internal/notes/doc's world tests): fewer, then.
        while parts > 1 and len(funcs) < parts:
            parts -= 1
        if parts == 1:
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
            units.append((w * size / total + COMPILE, path, "^(" + "|".join(sorted(names)) + ")$"))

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
        print(f"shard {i}: {len(lines)} runs, about {w / 60:.0f} min", file=sys.stderr)
        written.append(i)
    print(json.dumps(written))


if __name__ == "__main__":
    main()
