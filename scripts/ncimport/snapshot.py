"""Print a JSON picture of everything a Nextcloud account holds, for
scripts/test-ncimport.sh to prove an import changed nothing there: every
file and folder with its etag, size, time and star; every calendar and
address book with its sync token and every item's etag; every note's
etag.

usage: snapshot.py NC_URL USER PASSWORD"""

import json
import sys

from web import Server, esc, tag

url, user, pw = sys.argv[1:4]
nc = Server(url, user, pw)
out = {}


def walk(home, path):
    for href, props in nc.propfind(home + esc(path), "<d:getetag/><d:getcontentlength/><d:getlastmodified/>"
                                   "<oc:favorite/><d:resourcetype/><nc:system-tags/><nc:is-encrypted/>"):
        key = href[len(home):] or "/"
        vals = [(p.text or "") + "".join(c.text or "" for c in p) for p in props.values()]
        out[key] = sorted(vals)
        encrypted = (props.get(tag("nc", "is-encrypted")) is not None and props[tag("nc", "is-encrypted")].text == "1")
        if href.rstrip("/") != (home + path).rstrip("/") and href.endswith("/") and not encrypted:
            walk(home, "/" + key.strip("/"))


walk(f"/remote.php/dav/files/{user}", "/")
for home in [f"/remote.php/dav/calendars/{user}/", f"/remote.php/dav/addressbooks/users/{user}/"]:
    for href, props in nc.propfind(home, "<d:sync-token/><d:resourcetype/>"):
        out[href] = props.get(tag("d", "sync-token")).text if tag("d", "sync-token") in props else ""
        if href != home and href.endswith("/") and "inbox" not in href and "outbox" not in href:
            for h, p in nc.propfind(href, "<d:getetag/>"):
                out[h] = p.get(tag("d", "getetag")).text if tag("d", "getetag") in p else ""
for n in nc.json("GET", "/index.php/apps/notes/api/v1/notes?exclude=content"):
    out["note " + str(n["id"])] = n["etag"]
print(json.dumps(out, sort_keys=True))
