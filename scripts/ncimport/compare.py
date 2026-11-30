"""Compare a Nextcloud account with its copy in Hearth, deeply, for
scripts/test-ncimport.sh: every calendar, task list, subscription and
address book with its settings and every item byte for byte; the notes
as pages (sections, titles, text, the picture, the star); the chosen
files with their content hashes, times, stars, tags and versions; and
what must not be copied (shared with the account, generated, encrypted)
is not.

usage: compare.py NC_URL NC_USER NC_PASS HEARTH_URL HEARTH_USER HEARTH_APP_PASS HEARTH_PASS ROOT...
COMPARE=calendars,contacts,notes,files (the default: all) limits what is
compared. Exits 1 with every difference listed; prints counts otherwise.

Hearth is read through its CalDAV and CardDAV (one multiget per
collection: every request there checks the app password) and its API with
a session; Nextcloud through its DAV and APIs, a few requests at once."""

import datetime
import email.utils
import hashlib
import json
import os
import re
import sys
import urllib.parse
import xml.etree.ElementTree as ET
from concurrent.futures import ThreadPoolExecutor

from web import Server, esc, tag

nc_url, nc_user, nc_pass, h_url, h_user, h_app, h_pass = sys.argv[1:8]
roots = sys.argv[8:]
only = set(os.environ.get("COMPARE", "calendars,contacts,notes,files").split(","))
nc = Server(nc_url, nc_user, nc_pass)
hd = Server(h_url, h_user, h_app)  # Hearth's DAV, with an app password
api = Server(h_url, h_user, h_pass)  # Hearth's API, with a session
api.signin(h_pass)
pool = ThreadPoolExecutor(6)
problems, counts = [], {}


def bad(msg):
    problems.append(msg)


def count(k, n=1):
    counts[k] = counts.get(k, 0) + n


def text(props, ns, local):
    p = props.get(tag(ns, local))
    return (p.text or "").strip() if p is not None else ""


def is_dir(props):
    rt = props.get(tag("d", "resourcetype"))
    return rt is not None and rt.find(tag("d", "collection")) is not None


def http_time(s):
    return int(email.utils.parsedate_to_datetime(s).timestamp())


def iso_time(s):
    return int(datetime.datetime.fromisoformat(s).timestamp())


# ------------------------------------------------------ calendars, contacts --
COLL_PROPS = "<d:resourcetype/><d:displayname/><x:calendar-color/><x:calendar-order/><oc:owner-principal/><cs:source/>"


def collections(srv, home):
    out = {}
    for href, props in srv.propfind(home, COLL_PROPS):
        if href.rstrip("/") == home.rstrip("/"):
            continue
        rt = props.get(tag("d", "resourcetype"))
        kinds = {c.tag for c in rt} if rt is not None else set()
        if kinds & {tag("cal", "calendar"), tag("cs", "subscribed"), tag("card", "addressbook")}:
            out[href.rstrip("/").split("/")[-1]] = props
    return out


def objects(srv, path, kind):
    """Every item's text, by name, in one multiget."""
    names = [h.split("/")[-1] for h, _ in srv.propfind(path, "<d:getetag/>") if not h.endswith("/")]
    if not names:
        return {}
    ns, report, el = (("urn:ietf:params:xml:ns:caldav", "calendar-multiget", "calendar-data") if kind == "calendar"
                      else ("urn:ietf:params:xml:ns:carddav", "addressbook-multiget", "address-data"))
    body = (f'<?xml version="1.0"?><c:{report} xmlns:d="DAV:" xmlns:c="{ns}"><d:prop><c:{el}/></d:prop>'
            + "".join(f"<d:href>{path}{urllib.parse.quote(n)}</d:href>" for n in names) + f"</c:{report}>")
    _, data, _ = srv.call("REPORT", path, body, {"Depth": "1", "Content-Type": "application/xml"}, (207,))
    out = {}
    for r in ET.fromstring(data).findall("{DAV:}response"):
        href = urllib.parse.unquote(r.find("{DAV:}href").text)
        d = r.find(f".//{{{ns}}}{el}")
        if d is not None:
            out[href.split("/")[-1]] = d.text or ""
    return out


def pim(kind, home_nc, home_h):
    ncs, hs = collections(nc, home_nc), collections(hd, home_h)
    for uri, props in ncs.items():
        owner = text(props, "oc", "owner-principal")
        generated = uri == "contact_birthdays" or uri.startswith(("z-server-generated--", "app-generated--", "z-app-generated--"))
        shared = owner and not owner.rstrip("/").endswith("/" + nc_user)
        target = "nextcloud-" + uri
        if generated or shared:
            if target in hs:
                bad(f"{kind} {uri} was copied but must not be ({'generated' if generated else 'shared'})")
            else:
                count(f"{kind}s left out")
            continue
        if target not in hs:
            bad(f"{kind} {uri} missing in Hearth")
            continue
        hp = hs[target]
        if text(props, "d", "displayname") != text(hp, "d", "displayname"):
            bad(f"{kind} {uri}: name {text(hp, 'd', 'displayname')!r}, want {text(props, 'd', 'displayname')!r}")
        if kind == "calendar":
            nc_col, h_col = text(props, "x", "calendar-color")[:7].lower(), text(hp, "x", "calendar-color")[:7].lower()
            if nc_col != h_col:
                bad(f"{kind} {uri}: colour {h_col}, want {nc_col}")
            if text(props, "x", "calendar-order") != text(hp, "x", "calendar-order"):
                bad(f"{kind} {uri}: order {text(hp, 'x', 'calendar-order')}, want {text(props, 'x', 'calendar-order')}")
        src = props.get(tag("cs", "source"))
        if src is not None and len(src):
            hsrc = hp.get(tag("cs", "source"))
            want = src[0].text.strip()
            got = hsrc[0].text.strip() if hsrc is not None and len(hsrc) else ""
            if got != want:
                bad(f"subscription {uri}: source {got!r}, want {want!r}")
            count("subscriptions")
            continue
        count(f"{kind}s")
        a = objects(nc, home_nc + esc(uri) + "/", kind)
        b = objects(hd, home_h + esc(target) + "/", kind)
        for name, data in a.items():
            if name not in b:
                bad(f"{kind} {uri}/{name} missing in Hearth")
            elif b[name] != data:
                bad(f"{kind} {uri}/{name} differs:\n--- Nextcloud\n{data}\n--- Hearth\n{b[name]}")
            else:
                count(f"{kind} items identical")
        for name in b:
            if name not in a:
                bad(f"{kind} {uri}/{name} in Hearth but not in Nextcloud (a duplicate?)")


if "calendars" in only:
    pim("calendar", f"/remote.php/dav/calendars/{nc_user}/", f"/remote.php/dav/calendars/{h_user}/")
if "contacts" in only:
    pim("addressbook", f"/remote.php/dav/addressbooks/users/{nc_user}/", f"/remote.php/dav/addressbooks/users/{h_user}/")

# ----------------------------------------------------------------- notes --
if "notes" in only:
    nc_notes = nc.json("GET", "/index.php/apps/notes/api/v1/notes")
    book = [b for b in api.json("GET", "/api/v1/notes/notebooks")["notebooks"] if b["name"] == "Nextcloud Notes"]
    if not book:
        bad("no notebook Nextcloud Notes")
    else:
        pages = {}
        for sec in book[0]["sections"]:
            for p in api.json("GET", f"/api/v1/notes/sections/{sec['id']}/pages")["pages"]:
                pages.setdefault(p["title"], []).append((sec["name"], p))
        favs = {n["path"] for n in api.json("GET", "/api/v1/files/favourites")["items"]}
        for n in nc_notes:
            want_sec = n["category"].replace("/", " - ") if n["category"] else "General"
            got = pages.get(n["title"], [])
            if len(got) != 1:
                bad(f"note {n['title']!r}: {len(got)} pages")
                continue
            sec, p = got[0]
            if sec != want_sec:
                bad(f"note {n['title']!r} in section {sec!r}, want {want_sec!r}")
            full = api.json("GET", f"/api/v1/notes/pages/{p['id']}")
            body = json.dumps(full["doc"], ensure_ascii=False)
            words = set(re.findall(r"\w+", body))
            # Every word of the note (not a picture's address, not a list's
            # numbers, which the page keeps as list items).
            plain = re.sub(r"(?m)^\s*\d+\.\s", "", re.sub(r"!\[[^]]*\]\([^)]*\)", "", n["content"]))
            for w in re.findall(r"\w+", plain):
                if w not in words:
                    bad(f"note {n['title']!r}: the word {w!r} is missing")
            if ".attachments." in n["content"] and "_resources" not in body:
                bad(f"note {n['title']!r}: its picture was not brought along")
            if n["favorite"] != (full["path"] in favs):
                bad(f"note {n['title']!r}: starred {n['favorite']} in Nextcloud, favourite {full['path'] in favs} in Hearth")
            count("notes")
        if sum(len(v) for v in pages.values()) != len(nc_notes):
            bad(f"{sum(len(v) for v in pages.values())} pages for {len(nc_notes)} notes")

# ----------------------------------------------------------------- files --
FILE_PROPS = ("<d:resourcetype/><d:getcontentlength/><d:getlastmodified/><oc:fileid/><oc:favorite/>"
              "<nc:mount-type/><nc:is-encrypted/><nc:system-tags/><oc:owner-id/>")
nc_home = f"/remote.php/dav/files/{nc_user}"


def left_out(props):
    return text(props, "nc", "is-encrypted") == "1" or text(props, "nc", "mount-type") in ("shared", "group")


def nc_tree(path, out):
    for href, props in nc.propfind(nc_home + esc(path), FILE_PROPS):
        p = "/" + href[len(nc_home):].strip("/")
        if p.rstrip("/") == path.rstrip("/"):
            continue
        out[p] = props
        if is_dir(props) and not left_out(props):
            nc_tree(p, out)


def nc_root(root):
    """A root's own props, from its folder's listing (Nextcloud describes
    an end-to-end encrypted folder only to its own clients)."""
    parent = root.rsplit("/", 1)[0] or "/"
    for href, props in nc.propfind(nc_home + esc(parent), FILE_PROPS):
        if "/" + href[len(nc_home):].strip("/") == root:
            return props
    return None


h_lists = {}


def h_item(p):
    """Hearth's item at p (from its folder's listing), or None."""
    parent = p.rsplit("/", 1)[0] or "/"
    if parent not in h_lists:
        try:
            got = api.json("GET", "/api/v1/files/list?path=" + urllib.parse.quote(parent))["children"]
            h_lists[parent] = {c["path"]: c for c in got}
        except RuntimeError:
            h_lists[parent] = {}
    return h_lists[parent].get(p)


def check_file(p, props):
    """Content and versions: the slow part, run a few at a time."""
    msgs = []
    _, a, _ = nc.call("GET", nc_home + esc(p))
    _, b, _ = api.call("GET", "/api/v1/files/content?path=" + urllib.parse.quote(p))
    if hashlib.sha256(a).digest() != hashlib.sha256(b).digest():
        msgs.append(f"{p}: content differs")
    fid = text(props, "oc", "fileid")
    vs = nc.propfind(f"/remote.php/dav/versions/{nc_user}/versions/{fid}/", "<d:getlastmodified/><d:getcontentlength/>")
    current = text(props, "d", "getlastmodified")
    want = sorted(http_time(text(vp, "d", "getlastmodified")) for href, vp in vs
                  if not href.endswith("/") and text(vp, "d", "getlastmodified") != current)
    got = sorted(iso_time(v["mtime"]) for v in api.json("GET", "/api/v1/files/versions?path=" + urllib.parse.quote(p))["versions"])
    if got != want:
        msgs.append(f"{p}: versions dated {got} in Hearth, {want} in Nextcloud")
    return msgs, len(want)


jobs = []
for root in (roots if "files" in only else []):
    rp = nc_root(root)
    if rp is None:
        bad(f"{root} not in Nextcloud")
        continue
    tree = {root: rp}
    if is_dir(rp) and not left_out(rp):
        nc_tree(root, tree)
    for p, props in sorted(tree.items()):
        h = h_item(p)
        if left_out(props):
            if h is not None:
                bad(f"{p} was copied but is encrypted or shared with the account")
            else:
                count("left out (encrypted, shared)")
            continue
        if h is None:
            bad(f"{p} missing in Hearth")
            continue
        if (text(props, "oc", "favorite") == "1") != h["favourite"]:
            bad(f"{p}: favourite {h['favourite']} in Hearth, star {text(props, 'oc', 'favorite')} in Nextcloud")
        st = props.get(tag("nc", "system-tags"))
        want_tags = sorted(t.text for t in (st if st is not None else []))
        got_tags = sorted(t["name"] for t in (h.get("tags") or []))
        if want_tags != got_tags:
            bad(f"{p}: tags {got_tags} in Hearth, {want_tags} in Nextcloud")
        elif want_tags:
            count("tags", len(want_tags))
        if is_dir(props):
            count("folders")
            continue
        if text(props, "d", "getcontentlength") != str(h["size"]):
            bad(f"{p}: size {h['size']}, want {text(props, 'd', 'getcontentlength')}")
        if http_time(text(props, "d", "getlastmodified")) != iso_time(h["mtime"]):
            bad(f"{p}: time {h['mtime']}, want {text(props, 'd', 'getlastmodified')}")
        jobs.append(pool.submit(check_file, p, props))
for j in jobs:
    msgs, versions = j.result()
    for m in msgs:
        bad(m)
    if not msgs:
        count("files identical")
        count("versions", versions)

print(json.dumps(counts, sort_keys=True))
if problems:
    print("\n".join("DIFF: " + p for p in problems))
    sys.exit(1)
