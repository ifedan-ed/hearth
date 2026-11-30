# The image XObjects a page draws, for the fidelity harness's picture
# operations (images.go): each one's object, size, filter and the SHA-256
# of its stored bytes (still encoded, as the file keeps them), so a check
# can tell a picture kept as it was from one stored again. Forms the page
# draws are searched too, to a small depth. Run inside the tools image
# (pikepdf) as: python3 -c "$(cat images.py)" FILE PASSWORD PAGE.
import hashlib
import json
import sys

import pikepdf

path, password, page = sys.argv[1], sys.argv[2], int(sys.argv[3])
pdf = pikepdf.open(path, password=password)
out = []
seen = set()


def walk(resources, depth):
    xo = resources.get("/XObject") if resources is not None else None
    if xo is None or depth > 4:
        return
    for name, obj in xo.items():
        key = obj.objgen
        if key in seen:
            continue
        seen.add(key)
        sub = obj.get("/Subtype")
        if sub == "/Image":
            f = obj.get("/Filter")
            out.append({
                "ref": "%d %d R" % key,
                "width": int(obj.get("/Width", 0)),
                "height": int(obj.get("/Height", 0)),
                "filter": str(f) if f is not None else "",
                "sha": hashlib.sha256(obj.read_raw_bytes()).hexdigest(),
            })
        elif sub == "/Form":
            walk(obj.get("/Resources"), depth + 1)


walk(pdf.pages[page - 1].obj.get("/Resources"), 0)
print(json.dumps(out))
