"""Compares the throwaway Immich's account with what the importer made of
it in Hearth, deeply (scripts/test-photoimport.sh): every photo and video
byte for byte (SHA-1 against Immich's checksum), placed by its local month
under its own name or its clash name, its date with its zone, place,
description, rating, favourite and archive as Immich has them now, Live
Photo and RAW pairs joined, stacks, albums and their members, people and
their face boxes; and nothing of what is never copied (the trash, the
locked folder, the external library, another account's photos).

    compare.py IMMICH_URL SEED_JSON HEARTH_URL HEARTH_USER HEARTH_PASSWORD PSQL...

PSQL is the command that runs one query on Hearth's database and prints
its rows (psql -tA).
"""

import base64
import datetime as dt
import hashlib
import json
import os
import re
import subprocess
import sys
import urllib.parse

here = os.path.dirname(__file__)
sys.path.insert(0, here)
sys.path.insert(0, os.path.join(here, "..", "ncimport"))
from immich import login  # noqa: E402
from web import Server  # noqa: E402

base, seedf, hurl, huser, hpass = sys.argv[1:6]
psql = sys.argv[6:]
seed = json.load(open(seedf))
im = login(base, "nora@example.org", seed["password"])
h = Server(hurl, huser, hpass)
h.signin(hpass)
problems = []


def q(sql):
    out = subprocess.run(psql + [sql], capture_output=True, text=True, check=True).stdout.strip()
    return json.loads(out) if out else None


uid = q(f"SELECT to_json(id) FROM users WHERE username = '{huser}'")
facts = {r["source_asset"]: r for r in q(f"""SELECT coalesce(json_agg(json_build_object('source_asset', f.source_asset,
    'file_id', f.file_id, 'path', e.path, 'stack', f.stack, 'stack_primary', f.stack_primary,
    'lat', a.latitude, 'lon', a.longitude, 'description', a.description, 'rating', a.rating,
    'taken_at', a.taken_at, 'taken_local', a.taken_local, 'tz_offset', a.tz_offset, 'date_source', a.date_source)), '[]')
    FROM photo_import_assets f JOIN fs_entries e ON e.id = f.file_id LEFT JOIN photo_assets a ON a.file_id = f.file_id
    WHERE f.user_id = {uid}""")}
me = im.call("GET", "/users/me")["id"]
assets = im.search_all()
own = [a for a in assets if a["ownerId"] == me and not a.get("libraryId") and not a.get("isTrashed")]
never = set(seed["trashed"]) | set(seed["locked"])
by_name = {v: k for k, v in seed["ids"].items()}


def file_bytes(path):
    _, data, _ = h.call("GET", "/api/v1/files/content?path=" + urllib.parse.quote(path))
    return data


def iso(s):
    return dt.datetime.fromisoformat(s.replace("Z", "+00:00"))


checked = 0
for a in own:
    f = facts.get(a["id"])
    if f is None:
        problems.append(f"not in Hearth: {a['originalFileName']} ({a['visibility']})")
        continue
    checked += 1
    name = a["originalFileName"]
    data = file_bytes(f["path"])
    if base64.b64encode(hashlib.sha1(data).digest()).decode() != a["checksum"]:
        problems.append(f"{name}: bytes differ at {f['path']}")
    local = iso(a["localDateTime"])
    stem, ext = os.path.splitext(name)
    want_dir = f"/Photos/{local:%Y}/{local:%Y-%m}/"
    if f["path"].startswith("/Photos/") and not (f["path"] == want_dir + name or re.fullmatch(re.escape(want_dir + stem) + r" \([0-9a-f]{6}\)" + re.escape(ext), f["path"])):
        problems.append(f"{name}: placed at {f['path']}, want {want_dir}{name}")
    ex = a.get("exifInfo") or {}
    if not f["path"].startswith("/Photos/"):
        continue  # one the account had already, outside Photos' folders
    if f["date_source"] is None:
        problems.append(f"{name}: not indexed by Photos")
        continue
    if ex.get("dateTimeOriginal"):
        if iso(f["taken_at"]) != iso(ex["dateTimeOriginal"]) or f["date_source"] != "import":
            problems.append(f"{name}: taken {f['taken_at']} ({f['date_source']}), Immich {ex['dateTimeOriginal']}")
        if dt.datetime.fromisoformat(f["taken_local"]) != local.replace(tzinfo=None):
            problems.append(f"{name}: local {f['taken_local']}, Immich {a['localDateTime']}")
        if ex.get("timeZone"):
            off = round((local.replace(tzinfo=None) - iso(ex["dateTimeOriginal"]).replace(tzinfo=None)).total_seconds() / 60)
            if f["tz_offset"] != off:
                problems.append(f"{name}: offset {f['tz_offset']}, Immich {off} ({ex['timeZone']})")
    for k, mine in (("latitude", "lat"), ("longitude", "lon")):
        if ex.get(k) is not None and (f[mine] is None or abs(f[mine] - ex[k]) > 1e-6):
            problems.append(f"{name}: {k} {f[mine]}, Immich {ex[k]}")
    if (ex.get("description") or "") != f["description"] or (ex.get("rating") or 0) != f["rating"]:
        problems.append(f"{name}: description/rating {f['description']!r}/{f['rating']}, Immich {ex.get('description')!r}/{ex.get('rating')}")
    d = h.json("GET", f"/api/v1/photos/{f['file_id']}")
    if d["favourite"] != a["isFavorite"]:
        problems.append(f"{name}: favourite {d['favourite']}, Immich {a['isFavorite']}")
    if a["visibility"] != "hidden" and d["archived"] != (a["visibility"] == "archive"):
        problems.append(f"{name}: archived {d['archived']}, Immich {a['visibility']}")
    if a.get("livePhotoVideoId"):
        v = facts.get(a["livePhotoVideoId"])
        if not v or d["live"] != v["file_id"]:
            problems.append(f"{name}: Live Photo video {d['live']}, want {v and v['file_id']}")
    if name == "DSC_0001.JPG":
        raw = facts.get(seed["ids"]["DSC_0001.NEF"])
        if not raw or d["raw"] != raw["file_id"]:
            problems.append(f"{name}: RAW {d['raw']}, want {raw and raw['file_id']}")

# Never copied.
for n in never:
    if seed["ids"][n] in facts:
        problems.append(f"{n}: copied though it is in the trash or the locked folder")
for i in seed["bea"]:
    if i in facts:
        problems.append("another account's photo copied")
for a in assets:
    if a.get("libraryId") and a["id"] in facts:
        problems.append(f"{a['originalFileName']}: an external library's photo copied")

# Stacks.
for st in im.call("GET", "/stacks"):
    groups = {facts[x["id"]]["stack"] for x in st["assets"] if x["id"] in facts}
    if groups != {st["id"]} or not facts[st["primaryAssetId"]]["stack_primary"]:
        problems.append(f"stack {st['id']}: in Hearth {groups}")

# Albums and their members.
albums = q(f"""SELECT coalesce(json_object_agg(album, json_build_object('name', name, 'description', description,
    'members', (SELECT coalesce(json_agg(file_id ORDER BY file_id), '[]') FROM photo_import_album_assets m
                WHERE m.user_id = a.user_id AND m.album = a.album))), '{{}}') FROM photo_import_albums a WHERE user_id = {uid}""")
for al in im.call("GET", "/albums"):
    if al["albumUsers"][0]["user"]["id"] != me:
        if al["id"] in albums:
            problems.append(f"album {al['albumName']}: another account's album kept")
        continue
    mine = albums.get(al["id"])
    members = sorted(facts[x["id"]]["file_id"] for x in im.search_all({"albumIds": {"any": [al["id"]]}}) if x["id"] in facts)
    if not mine or mine["name"] != al["albumName"] or mine["description"] != al["description"] or mine["members"] != members:
        problems.append(f"album {al['albumName']}: {mine and (mine['name'], len(mine['members']))}, want {len(members)} members")

# People and faces.
faces = q(f"""SELECT coalesce(json_agg(json_build_object('file', f.file_id, 'name', p.name, 'box', json_build_array(x1, y1, x2, y2))), '[]')
    FROM photo_import_faces f JOIN photo_import_people p USING (user_id, source, person) WHERE f.user_id = {uid}""")
got = sorted((x["file"], x["name"], tuple(x["box"])) for x in faces)
want = []
for name, ns in seed["faces"].items():
    for n in ns:
        want.append((facts[seed["ids"][n]]["file_id"], name, (20, 10, 60, 50)))
if got != sorted(want):
    problems.append(f"faces: {len(got)} in Hearth, {len(want)} in Immich: {got[:3]} / {sorted(want)[:3]}")

for p in problems[:40]:
    print("  MISMATCH", p)
print(f"   compared {checked} assets ({sum(1 for a in own if a['type'] == 'VIDEO')} videos), {len(albums)} albums, "
      f"{len(got)} faces: {len(problems)} differences")
sys.exit(1 if problems else 0)
