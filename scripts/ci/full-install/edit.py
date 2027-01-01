#!/usr/bin/env python3
"""edit.py WHAT ...: change docker-compose.yml in this folder as the manual
asks a person to.
  env            the lines on standard input into x-hearth-environment
  volumes        the "- ..." lines on standard input into hearth's volumes
  service        the service on standard input (a networks: part after it too)
  uncomment KEY  take the comment mark off a line holding KEY"""
import sys, textwrap
p = "docker-compose.yml"; s = open(p).read(); what = sys.argv[1]
def once(after, text):
    global s
    assert after in s, after
    s = s.replace(after, after + text, 1)
def lines(): return textwrap.dedent(sys.stdin.read()).strip("\n")
if what == "env":
    once("x-hearth-environment: &env\n", textwrap.indent(lines(), "  ") + "\n")
elif what == "volumes":
    got = [l.strip() for l in lines().splitlines() if l.strip().startswith("- ")]
    once("      - ./secrets/master.key:/run/hearth/master.key:ro\n", "".join(f"      {l}\n" for l in got))
elif what == "service":
    body, _, nets = sys.stdin.read().partition("\nnetworks:\n")
    body = textwrap.dedent(body)
    i = s.index("\nvolumes:\n  office-engine-db:")
    s = s[:i] + "\n" + textwrap.indent(body.strip("\n"), "  ") + "\n" + s[i:]
    if nets: s = s.rstrip("\n") + "\n" + nets.rstrip("\n") + "\n"
elif what == "uncomment":
    n = 0; out = []
    for l in s.split("\n"):
        t = l.lstrip()
        if t.startswith("# ") and sys.argv[2] in t: l = l[:len(l) - len(t)] + t[2:]; n += 1
        out.append(l)
    assert n == 1, (sys.argv[2], n); s = "\n".join(out)
open(p, "w").write(s)
