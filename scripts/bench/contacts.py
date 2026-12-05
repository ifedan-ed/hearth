#!/usr/bin/env python3
"""Make the contacts the speed benchmark loads into both the reference server and
Hearth: N vCard 3.0 cards (default 1000), one in ten with a photo,
deterministic (same seed, same file), written to the path given.

    scripts/bench/contacts.py out.vcf [N]
"""
import base64, io, random, sys

from PIL import Image, ImageDraw

first = "Ada Alan Grace Katherine Margaret Linus Barbara Dennis Ken Frances Edsger Donald John Radia Hedy Tim Vint Shafi Leslie Niklaus".split()
last = "Lovelace Turing Hopper Johnson Hamilton Torvalds Liskov Ritchie Thompson Allen Dijkstra Knuth McCarthy Perlman Lamarr Berners-Lee Cerf Goldwasser Lamport Wirth".split()
orgs = ["Analytical Engines", "Bletchley Park", "US Navy", "NASA", "MIT", "Bell Labs", "IBM", "Stanford", "CERN", "ETH Zurich", ""]
groups = ["Family", "Work", "Friends", "Clients", "Book club"]


def photo(rng):
    img = Image.new("RGB", (240, 240), tuple(rng.randrange(40, 220) for _ in range(3)))
    d = ImageDraw.Draw(img)
    for _ in range(12):
        x, y = rng.randrange(240), rng.randrange(240)
        d.ellipse((x, y, x + rng.randrange(20, 90), y + rng.randrange(20, 90)), fill=tuple(rng.randrange(256) for _ in range(3)))
    b = io.BytesIO()
    img.save(b, "JPEG", quality=80)
    return base64.b64encode(b.getvalue()).decode()


def main():
    out, n = sys.argv[1], int(sys.argv[2]) if len(sys.argv) > 2 else 1000
    rng = random.Random(42)
    with open(out, "w", newline="") as f:
        for i in range(n):
            g, l = rng.choice(first), rng.choice(last)
            lines = ["BEGIN:VCARD", "VERSION:3.0", f"UID:bench-{i:05d}", f"FN:{g} {l} {i}", f"N:{l};{g};;;",
                     f"EMAIL;TYPE=WORK:{g.lower()}.{l.lower()}{i}@example.org", f"TEL;TYPE=CELL:+49 151 {rng.randrange(1000000, 9999999)}"]
            o = rng.choice(orgs)
            if o:
                lines.append(f"ORG:{o}")
            if rng.random() < 0.5:
                lines.append(f"CATEGORIES:{rng.choice(groups)}")
            if i % 10 == 0:
                p = photo(rng)
                lines.append("PHOTO;ENCODING=b;TYPE=JPEG:" + p)
            lines.append("END:VCARD")
            # Fold at 75 octets, as RFC 6350 wants.
            for line in lines:
                while len(line) > 75:
                    f.write(line[:75] + "\r\n")
                    line = " " + line[75:]
                f.write(line + "\r\n")


if __name__ == "__main__":
    main()
