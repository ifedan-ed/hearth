#!/usr/bin/env bash
# Proves that the real desktop sync app's engine (sync-engine, from the
# hearth-clienttest image scripts/test-clients.sh builds) syncs a folder to
# a running Hearth and back: up from SRC, down into an empty folder, then
# byte-for-byte comparison by sha256. Afterwards, also when a step failed,
# the uploaded copy is deleted (this run's folder only, from the trash too)
# and the app password revoked.
#
#   scripts/sync-proof.sh https://hearth.example.com USER PASSWORD_FILE SRC_DIR
#
# The password is read from PASSWORD_FILE and never printed.
set -euo pipefail
url=$1 user=$2 pwfile=$3 src=$4
# Scratch on disk in the checkout, never /tmp (kept in memory here; AGENTS.md).
scratch=$(cd "$(dirname "$0")/.." && pwd)/.work/scratch
mkdir -p "$scratch"
work=$(mktemp -d "$scratch/sync-proof.XXXXXX")
apppw_file="$work/apppw" secret='' remote='' made=''
# Takes back what this run put on the server, whatever happened before: its
# folder (only when this run made it), that folder in the trash, by its
# exact name, and the app password.
cleanup() {
  local status=$? ok=1
  set +e
  if [ -n "$made" ]; then
    curl -fsS -u "$user:$secret" -X DELETE "$url/remote.php/dav/files/$user$remote" >/dev/null || ok=0
  fi
  if [ -s "$apppw_file" ]; then
    python3 - "$url" "$apppw_file" "${made:+${remote#/}}" <<'PY' || ok=0
import json, sys, urllib.request
url, f, name = sys.argv[1:]
d = json.load(open(f))
cookie = "; ".join(f"{n}={v}" for n, v in d["cookies"])
def req(method, path):
    r = urllib.request.Request(url + path, method=method, headers={"Origin": url, "X-CSRF-Token": d["csrf"], "Cookie": cookie})
    return urllib.request.urlopen(r)
try:
    trash = json.load(req("GET", "/api/v1/trash"))["items"] if name else []
    for it in trash or []:
        if it["name"] == name:
            req("DELETE", f"/api/v1/trash/{it['id']}")
finally:
    req("DELETE", f"/api/v1/me/app-passwords/{d['id']}")
    req("POST", "/api/v1/auth/signout")
PY
  fi
  if [ $ok = 0 ]; then
    echo "not everything was taken back: look for ${remote:-the folder} in $user's files and trash, and for the app password \"sync proof (desktop sync engine)\"" >&2
    [ $status != 0 ] || status=1
  fi
  rm -rf "$work"
  exit $status
}
trap cleanup EXIT
mkdir -p "$work/up" "$work/down"
cp -a "$src/." "$work/up/"

# An app password for this run, made through the API as the web app does.
python3 - "$url" "$user" "$pwfile" "$apppw_file" <<'PY'
import json, sys, urllib.request, http.cookiejar
url, user, pwfile, out = sys.argv[1:]
jar = http.cookiejar.CookieJar()
op = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(jar))
def call(path, body, csrf=""):
    req = urllib.request.Request(url + path, data=json.dumps(body).encode(), method="POST",
        headers={"Content-Type": "application/json", "Origin": url, "X-CSRF-Token": csrf})
    return json.load(op.open(req))
boot = call("/api/v1/auth/signin", {"login": user, "password": open(pwfile).read().strip()})
ap = call("/api/v1/me/app-passwords", {"name": "sync proof (desktop sync engine)"}, boot["csrf"])
open(out, "w").write(json.dumps({"secret": ap["secret"], "id": ap["appPassword"]["id"], "csrf": boot["csrf"],
    "cookies": [(c.name, c.value) for c in jar]}))
PY
secret=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["secret"])' "$apppw_file")
run() { docker run --rm --network host -e OWNCLOUD_CHUNK_SIZE=10000000 -v "$work":/w hearth-clienttest:local "$@"; }
remote=/Sync-proof-$(date +%s)
curl -fsS -u "$user:$secret" -X MKCOL "$url/remote.php/dav/files/$user$remote" >/dev/null
made=1
t0=$(date +%s.%N)
run sync-engine --non-interactive --silent -u "$user" -p "$secret" --path "$remote" /w/up "$url" > "$work/up.log" 2>&1
t1=$(date +%s.%N)
run sync-engine --non-interactive --silent -u "$user" -p "$secret" --path "$remote" /w/down "$url" > "$work/down.log" 2>&1
t2=$(date +%s.%N)
sums() { (cd "$1" && find . -type f ! -name '.sync_*' ! -name '.*sync.log' ! -name '*.db*' -print0 | sort -z | xargs -0 sha256sum); }
n=$(find "$work/up" -type f ! -name '.sync_*' ! -name '.*sync.log' ! -name '*.db*' | wc -l)
bytes=$(du -sb "$src" | cut -f1)
if diff <(sums "$work/up") <(sums "$work/down") >/dev/null; then result=identical; else result=DIFFERENT; fi
printf 'files %s, %s MB; up %.1f s, down %.1f s; down equals up by sha256: %s\n' "$n" "$((bytes/1000000))" \
  "$(echo "$t1 - $t0" | bc -l 2>/dev/null || python3 -c "print($t1-$t0)")" "$(python3 -c "print($t2-$t1)")" "$result"

[ "$result" = identical ]
