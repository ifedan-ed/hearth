#!/usr/bin/env python3
"""Refuse to upload test outputs that hold anything private.

    DENYLIST='<regex>' scripts/ci/check-artifacts.py PATH ...

The build copy is public, and so are its workflow artifacts (failures'
screenshots and traces, the merged report). The tests on GitHub use only
generated data, so nothing private can be in them; this proves it before
each upload with the same private words the public-safety check uses (the
secret PUBLIC_DENYLIST, case-insensitive). Every file is read, and every
zip inside (a trace, a blob report, a zip in a zip) is opened and read
too, since the words would not show through the compression. A hit names
the file and its member, never the text, and exits 1: the workflow then
uploads nothing. The apps' public names (ALLOW) are no hit, as in
scripts/export/public-allow.txt and public-history.sh. An empty denylist also exits 1 (a copy without the
secret must not upload unchecked).
"""

import io
import os
import re
import sys
import zipfile

ALLOW = b"com.danvics.hearth"


def scan(name, data, regex, hits, depth=0):
    if regex.search(data) and regex.search(data.replace(ALLOW, b" ")):
        hits.append(name)
    if depth < 4 and data[:4] == b"PK\x03\x04":
        try:
            with zipfile.ZipFile(io.BytesIO(data)) as z:
                for member in z.namelist():
                    scan(f"{name}!{member}", z.read(member), regex, hits, depth + 1)
        except zipfile.BadZipFile:
            pass


def main():
    words = os.environ.get("DENYLIST", "")
    if not words:
        sys.exit("check-artifacts: DENYLIST is empty; nothing may be uploaded unchecked")
    regex = re.compile(words.encode(), re.IGNORECASE)
    hits, n = [], 0
    for root in sys.argv[1:]:
        if os.path.isfile(root):
            paths = [root]
        else:
            paths = [os.path.join(d, f) for d, _, fs in os.walk(root) for f in fs]
        for p in paths:
            n += 1
            with open(p, "rb") as fh:
                scan(p, fh.read(), regex, hits)
    for h in hits:
        print(f"::error::private word in {h}")
    if hits:
        sys.exit(f"check-artifacts: {len(hits)} hits in {n} files; not uploaded")
    print(f"check-artifacts: {n} files clean")


if __name__ == "__main__":
    main()
