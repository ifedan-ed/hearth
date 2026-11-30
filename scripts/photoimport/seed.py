"""Seeds the throwaway Immich of scripts/test-photoimport.sh with the
generated library (scripts/photoimport/gen): an account "nora" with every
case the importer handles, a second account "bea" sharing with her, an
external library and the locked folder; then makes nora's API keys (the
read-only one, and two that must be refused). Prints what it made as
JSON. Made-up data only.

    seed.py IMMICH_URL LIBRARY_DIR EXTERNAL_DIR_IN_CONTAINER WORK_DIR
"""

import concurrent.futures
import json
import os
import sys
import time

sys.path.insert(0, os.path.dirname(__file__))
from immich import Immich, login  # noqa: E402

base, lib, external, work = sys.argv[1:5]
pw = "pw-" + os.urandom(6).hex()
admin = Immich(base)
admin.call("POST", "/auth/admin-sign-up", {"email": "admin@example.org", "password": pw, "name": "Admin"})
admin = login(base, "admin@example.org", pw)
users = {}
for name in ("nora", "bea"):
    users[name] = admin.call("POST", "/admin/users", {"email": f"{name}@example.org", "password": pw, "name": name.title(),
                                                    "shouldChangePassword": False})["id"]
nora, bea = login(base, "nora@example.org", pw), login(base, "bea@example.org", pw)
manifest = json.load(open(os.path.join(lib, "manifest.json")))


def created(f):
    """The upload's file date: the photo's own time with its zone."""
    if f.get("taken"):
        return f["taken"] + (f.get("offset") or "+00:00")
    return "2025-08-14T12:00:00+00:00"


ids = {}
start = time.time()
with concurrent.futures.ThreadPoolExecutor(4) as pool:
    futs = {pool.submit(nora.upload, os.path.join(lib, f["name"]), f.get("uploadAs") or f["name"], created(f)): f for f in manifest}
    for fut in concurrent.futures.as_completed(futs):
        ids[futs[fut]["name"]] = fut.result()["id"]
upload_s = time.time() - start

# Immich reads every upload's details in the background: wait for them
# (the sizes, and the Live Photo's pairing).
deadline = time.time() + 900
while True:
    assets = nora.search_all()
    unread = [a for a in assets if not (a.get("exifInfo") or {}).get("fileSizeInByte")]
    still = next(a for a in assets if a["id"] == ids["LIVE_0001.JPG"])
    if not unread and len(assets) >= len(manifest):
        break
    if time.time() > deadline:
        sys.exit(f"Immich did not read {len(unread)} uploads")
    time.sleep(3)
live_linked_by_immich = bool(still["livePhotoVideoId"])
if not live_linked_by_immich:
    nora.call("PUT", f"/assets/{ids['LIVE_0001.JPG']}", {"livePhotoVideoId": ids["LIVE_0001.MOV"]})
small = sorted(n for n in ids if n.startswith("IMG_"))

# Details, as a person would set them in Immich: favourites, archive,
# descriptions and ratings, corrected dates and places.
favs, archived = small[0:20], small[20:35]
nora.call("PUT", "/assets", {"ids": [ids[n] for n in favs], "isFavorite": True})
nora.call("PUT", "/assets", {"ids": [ids[n] for n in archived], "visibility": "archive"})
described = small[40:50]
for i, n in enumerate(described):
    nora.call("PUT", f"/assets/{ids[n]}", {"description": f"Made-up description {i} ünïcode", "rating": 1 + i % 5})
redated = small[50:55]
for n in redated:
    nora.call("PUT", f"/assets/{ids[n]}", {"dateTimeOriginal": "2018-05-05T10:00:00+03:00"})
moved = small[55:58]
for n in moved:
    nora.call("PUT", f"/assets/{ids[n]}", {"latitude": 6.5244, "longitude": 3.3792})

# Stacks: the RAW with its JPEG, and a burst of three.
nora.call("POST", "/stacks", {"assetIds": [ids["DSC_0001.JPG"], ids["DSC_0001.NEF"]]})
burst = small[60:63]
nora.call("POST", "/stacks", {"assetIds": [ids[n] for n in burst]})

# Albums: one shared with bea, one plain; members include an archived
# photo and the Live Photo.
holiday = nora.call("POST", "/albums", {"albumName": "Holiday", "description": "By the sea",
                                        "assetIds": [ids[n] for n in small[100:150]] + [ids["LIVE_0001.JPG"], ids[archived[0]]],
                                        "albumUsers": [{"userId": users["bea"], "role": "viewer"}]})
family = nora.call("POST", "/albums", {"albumName": "Family", "assetIds": [ids[n] for n in small[150:180]]})

# People, named by hand (no machine learning runs here), with face boxes.
people = {}
for name, hidden in (("Ada Test", False), ("Ben Test", False), ("Cy Hidden", True)):
    p = nora.call("POST", "/people", {"name": name, "birthDate": "1990-05-01", "isHidden": hidden})
    people[name] = p["id"]
faces = {"Ada Test": small[200:205] + [small[210]], "Ben Test": small[205:208] + [small[210]], "Cy Hidden": [small[208]]}
for name, ns in faces.items():
    for n in ns:
        nora.call("POST", "/faces", {"assetId": ids[n], "personId": people[name], "imageWidth": 160, "imageHeight": 120,
                                     "x": 20, "y": 10, "width": 40, "height": 40})

# The trash.
trashed = small[300:305]
nora.call("DELETE", "/assets", {"ids": [ids[n] for n in trashed]})

# The locked folder (a PIN, then the session unlocked to move into it).
locked = small[305:307]
locked_ok = False
try:
    nora.call("POST", "/auth/pin-code", {"pinCode": "246813"})
    nora.call("POST", "/auth/session/unlock", {"pinCode": "246813"})
    nora.call("PUT", "/assets", {"ids": [ids[n] for n in locked], "visibility": "locked"})
    locked_ok = True
except RuntimeError as e:
    print("locked folder not seeded:", e, file=sys.stderr)

# Bea: her own photos, a partner share with nora, an album shared with her.
bea_ids = [bea.upload(os.path.join(lib, small[i]), "BEA_" + small[i], created(manifest[i]))["id"] for i in (400, 401, 402)]
bea.call("POST", "/partners", {"sharedWithId": users["nora"]})
bea.call("POST", "/albums", {"albumName": "Bea's trip", "assetIds": bea_ids, "albumUsers": [{"userId": users["nora"], "role": "viewer"}]})

# An external library of nora's: files already on the server.
libr = admin.call("POST", "/libraries", {"ownerId": users["nora"], "importPaths": [external], "name": "Server folder"})
admin.call("POST", f"/libraries/{libr['id']}/scan")
deadline = time.time() + 300
while not [a for a in nora.search_all() if a.get("libraryId")]:
    if time.time() > deadline:
        sys.exit("the external library was not scanned")
    time.sleep(2)

# The keys: read only (exactly what the importer asks for), and two that
# must be refused.
read = ["asset.read", "asset.download", "asset.statistics", "user.read", "stack.read", "partner.read", "album.read",
        "person.read", "face.read"]
keys = {}
for name, perms in (("read", read), ("all", ["all"]), ("write", read + ["asset.update"]), ("short", ["asset.read"])):
    k = nora.call("POST", "/api-keys", {"name": "hearth-" + name, "permissions": perms})["secret"]
    with open(os.path.join(work, f"key-{name}"), "w") as f:
        f.write(k + "\n")
    os.chmod(os.path.join(work, f"key-{name}"), 0o600)

state = {"password": pw, "ids": ids, "favs": favs, "archived": archived, "described": described, "redated": redated,
         "moved": moved, "burst": burst, "albums": {"Holiday": holiday["id"], "Family": family["id"]}, "people": people,
         "faces": faces, "trashed": trashed, "locked": locked if locked_ok else [], "bea": bea_ids,
         "live_linked_by_immich": live_linked_by_immich, "upload_seconds": round(upload_s, 1), "users": users}
with open(os.path.join(work, "seed.json"), "w") as f:
    json.dump(state, f)
os.chmod(os.path.join(work, "seed.json"), 0o600)
print(json.dumps({k: (len(v) if isinstance(v, (list, dict)) else v) for k, v in state.items() if k != "password"}))
