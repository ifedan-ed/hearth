#!/usr/bin/env bash
# The Immich importer (`hearth import immich`, internal/photoimport)
# against a real, throwaway Immich 3.4.2 (the version on this server;
# never that server's Immich: its own containers, database and files)
# with a generated library (scripts/photoimport/gen, all made up) seeded
# through Immich's API (scripts/photoimport/seed.py). It:
#
#   1. refuses keys that can write or lack a permission; lists; dry-runs
#      (nothing written); copies everything (photos, videos, albums,
#      people) and compares it deeply (scripts/photoimport/compare.py);
#      a photo the account had already (by hash) is not copied again;
#   2. reruns: nothing copied, no original downloaded, only what changed
#      asked for;
#   3. changes Immich and reruns: the changes arrive;
#   4. changes copies in Hearth and Immich, reruns: Hearth's are kept and
#      reported;
#   5. kills a run half way and resumes it; stops one at --max-bytes;
#   6. proves Immich unchanged: every table of its database before and
#      after (assets' checksums and update times, albums, faces, people,
#      its audit tables), and every request that reached it (a logging
#      proxy in between) a read or the one search;
#   7. the nightly job: set up, run in its lane, turned off.
#
# Everything is throwaway and on this machine: Postgres, Valkey and MinIO
# (scripts/test.sh --keep), Immich with its own Postgres and Valkey
# (memory and processors capped, started through loadwait), Hearth built
# from this checkout. Scratch lives in .work/ (never /tmp) and is removed
# with the containers at the end. COUNT sets the number of small pictures
# (3000; at least 800). KEEP=1 leaves it all running, and RESUME=<its
# work folder> FROM=<step> runs the steps from FROM again against it
# (with a fresh build of Hearth), to look into a failure.
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
cd "$(dirname "$0")/.."
export GOTOOLCHAIN=auto
id=$$
H=$((20000 + RANDOM % 10000)) X=$((30000 + RANDOM % 10000))
COUNT=${COUNT:-3000}
# The seed gives pictures 0 to 700 their parts (favourites, albums,
# people, the trash...).
[ "$COUNT" -ge 800 ] || { echo "COUNT must be at least 800"; exit 2; }
mkdir -p .work
if [ -n "${RESUME:-}" ]; then
  work=$RESUME
  # shellcheck disable=SC1091
  . "$work/state"
else
  work=$(mktemp -d -p "$PWD/.work" photoimport-XXXX)
  net=hearth-test-photoimport-net-$id im=hearth-test-photoimport-im-$id imdb=hearth-test-photoimport-imdb-$id imkv=hearth-test-photoimport-imkv-$id
fi
cleanup() {
  if [ -n "${KEEP:-}" ]; then echo "kept: $im $imdb $imkv, hearth pid ${hearth_pid:-}, proxy ${proxy_pid:-}, work $work; ${svc_rm:-}"; return; fi
  [ -n "${hearth_pid:-}" ] && kill "$hearth_pid" 2>/dev/null || true
  [ -n "${proxy_pid:-}" ] && kill "$proxy_pid" 2>/dev/null || true
  docker rm -f "$im" "$imdb" "$imkv" >/dev/null 2>&1 || true
  docker network rm "$net" >/dev/null 2>&1 || true
  [ -n "${svc_rm:-}" ] && eval "$svc_rm" >/dev/null 2>&1 || true
  # Immich writes its files as root inside the container.
  docker run --rm -v "$work:/w" alpine:3.22 rm -rf /w/immich >/dev/null 2>&1 || true
  rm -rf "$work"
}
trap cleanup EXIT
say() { echo "== $*"; }
fail() { echo "FAIL: $*"; [ -f "$work/hearth.log" ] && tail -20 "$work/hearth.log"; exit 1; }
py() { python3 "scripts/photoimport/$1" "${@:2}"; }

hearth_env() {
  export PUBLIC_URL="http://localhost:$H" LISTEN="127.0.0.1:$H" DATABASE_URL="$TEST_DATABASE_URL" VALKEY_URL="$TEST_VALKEY_URL"
  export MASTER_KEY_FILE="$work/master.key" STORAGE=local STORAGE_DIR="$work/files" SYNC_LINEAGE_DIR="$work/lineage" LOG_LEVEL=info TRUSTED_PROXIES=""
  # The test does not wait for this shared server to be quiet: the
  # backlog runs under any load and at any rate, and the night window
  # covers every hour (so the nightly job runs when asked).
  export PHOTOS=on JOBS_PAUSE_MEMORY_PERCENT=100 JOBS_PAUSE_CPU_PERCENT=100 PHOTOS_RATE_DAY=100000 PHOTOS_RATE_NIGHT=100000
  export JOBS_NIGHT_HOURS="00:00-23:59"
  mkdir -p "$work/web"
  printf '<html data-theme="system"><head><link rel="icon" href="/favicon.svg" type="image/svg+xml" /><!--hearth:boot--></head></html>' > "$work/web/index.html"
  export WEB_DIR="$work/web"
  HU="http://localhost:$H"
}
start_hearth() {
  "$work/hearth" serve >> "$work/hearth.log" 2>&1 &
  hearth_pid=$!
  for i in $(seq 1 60); do curl -fsS "$HU/readyz" >/dev/null 2>&1 && break; sleep 0.5; done
  curl -fsS "$HU/readyz" >/dev/null || fail "Hearth did not start"
}
pgc() { echo "$svc_rm" | grep -o 'hearth-test-pg-[0-9a-z]*' | head -1; }
psql_h() { docker exec "$(pgc)" psql -U postgres -d hearth -tAc "$1"; }
psql_i() { docker exec "$imdb" psql -U immich -d immich -tAc "$1"; }
PSQL_H() { echo docker exec "$(pgc)" psql -U postgres -d hearth -tAc; }

setup() {
  # Hearth's own services: started here, or the ones a caller already
  # has (TEST_DATABASE_URL and TEST_VALKEY_URL set, and TEST_PG_CONTAINER
  # naming its Postgres), which are then left running.
  if [ -n "${TEST_DATABASE_URL:-}" ] && [ -n "${TEST_PG_CONTAINER:-}" ]; then
    svc_rm="true $TEST_PG_CONTAINER"
  else
    NO_MAIL_SERVER=1 scripts/test.sh --keep > "$work/svc" || fail "the test services did not start"
    eval "$(grep '^export' "$work/svc")"
    svc_rm=$(grep -o 'docker rm -f .*' "$work/svc")
  fi

  say "generating $COUNT small pictures, three large ones, videos, a Live Photo and a RAW pair"
  /usr/local/bin/loadwait go build -o "$work/gen" ./scripts/photoimport/gen || fail "building the generator ($?)"
  "$work/gen" "$work/lib" "$COUNT" || fail "generating the library"
  mkdir -p "$work/immich/data" "$work/immich/external"
  # Two files already on the server, for Immich's external library.
  cp "$work/lib/IMG_0003.JPG" "$work/immich/external/EXT_0001.JPG"
  cp "$work/lib/IMG_0004.JPG" "$work/immich/external/EXT_0002.JPG"

  say "starting a throwaway Immich 3.4.2 on localhost:$X (capped: 3 GB, 2 processors)"
  docker network create "$net" >/dev/null
  docker run -d --name "$imdb" --network "$net" --memory 1g --cpus 1 -e POSTGRES_PASSWORD=immich -e POSTGRES_USER=immich \
    -e POSTGRES_DB=immich -e POSTGRES_INITDB_ARGS=--data-checksums --tmpfs /var/lib/postgresql/data \
    ghcr.io/immich-app/postgres:14-vectorchord0.4.3-pgvectors0.2.0 >/dev/null
  docker run -d --name "$imkv" --network "$net" --memory 256m --cpus 0.5 valkey/valkey:9.1.2-alpine >/dev/null
  until docker exec "$imdb" pg_isready -U immich >/dev/null 2>&1; do sleep 0.5; done
  /usr/local/bin/loadwait docker run -d --name "$im" --network "$net" --memory 3g --cpus 2 -p "127.0.0.1:$X:2283" \
    -v "$work/immich/data:/data" -v "$work/immich/external:/external:ro" \
    -e DB_HOSTNAME="$imdb" -e DB_USERNAME=immich -e DB_PASSWORD=immich -e DB_DATABASE_NAME=immich -e REDIS_HOSTNAME="$imkv" \
    -e IMMICH_MACHINE_LEARNING_ENABLED=false ghcr.io/immich-app/immich-server:v3.4.2 >/dev/null
  IM="http://127.0.0.1:$X"
  for i in $(seq 1 120); do curl -fsS "$IM/api/server/ping" >/dev/null 2>&1 && break; sleep 2; done
  curl -fsS "$IM/api/server/version" | grep -q '"major":3,"minor":4,"patch":2' || fail "Immich 3.4.2 did not start"

  say "seeding Immich through its API"
  py seed.py "$IM" "$work/lib" /external "$work" | tee "$work/seed.txt" || fail "seeding"

  P=$((40000 + RANDOM % 10000))
  start_proxy
  : > "$work/wire.log"

  say "starting Hearth on localhost:$H"
  head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n' > "$work/master.key"
  hpass="hearth-$(head -c 9 /dev/urandom | base64 | tr -d '/+=')"
  hearth_env
  /usr/local/bin/loadwait go build -o "$work/hearth" ./cmd/hearth
  fresh_hearth
  declare -p net im imdb imkv X IM P hpass svc_rm TEST_DATABASE_URL TEST_VALKEY_URL COUNT > "$work/state"
  chmod 600 "$work/state"
}

# An empty Hearth with nora, nora2 and nora3, started (a resume from step
# 1 begins with one too).
fresh_hearth() {
  [ -n "${hearth_pid:-}" ] && kill "$hearth_pid" 2>/dev/null && wait "$hearth_pid" 2>/dev/null
  go run ./scripts/resetdb "$TEST_DATABASE_URL" "$TEST_VALKEY_URL"
  rm -rf "$work/files"
  for u in nora nora2 nora3; do
    printf '%s\n' "$hpass" | "$work/hearth" user create --username "$u" --email "$u@example.org" >/dev/null
  done
  start_hearth
  : > "$work/wire.log"
}

# The importer reaches Immich through a proxy that writes down every
# request.
start_proxy() {
  python3 scripts/photoimport/proxy.py "$P" "$IM" "$work/wire.log" &
  proxy_pid=$!
  PX="http://127.0.0.1:$P"
  # Ready when it takes a connection (a request through it would be
  # written down as if the importer had made it).
  for i in $(seq 1 40); do python3 -c "import socket; socket.create_connection(('127.0.0.1', $P), 1)" 2>/dev/null && break; sleep 0.25; done
}

imp() { # user key args...
  local u=$1 k=$2; shift 2
  "$work/hearth" import immich --url "$PX" --key-file "$work/key-$k" --user "$u" "$@"
}
jq_() { python3 -c "import json,sys; r=json.load(open(sys.argv[1])); print(eval(sys.argv[2]))" "$@"; }
kind() { jq_ "$1" "([k for k in r['kinds'] if k['kind']=='$2'] or [{'$3': 0}])[0]['$3']"; }
files_of() { find "$work/files" -type f | wc -l; }
originals() { grep -c '/original ' "$work/wire.log" || true; }
indexed() { # wait until Photos has read every file
  for i in $(seq 1 600); do
    [ "$(psql_h "SELECT count(*) FROM photo_stages WHERE stage = 'meta' AND state = 'waiting'")" = 0 ] &&
      [ "$(psql_h "SELECT count(*) FROM photo_assets WHERE indexed_at IS NULL")" = 0 ] && return
    sleep 1
  done
  fail "Photos did not read the copies"
}
compare() { py compare.py "$IM" "$work/seed.json" "$HU" "$1" "$hpass" $(PSQL_H); }
seedv() { jq_ "$work/seed.json" "$1"; }
# Immich's whole database, table by table, as a digest of each (rows in
# a fixed order): what "Immich unchanged" is checked against.
immich_snapshot() {
  psql_i "SELECT tablename FROM pg_tables WHERE schemaname = 'public' ORDER BY 1" | while read -r t; do
    printf '%s %s\n' "$t" "$(psql_i "SELECT md5(coalesce(string_agg(x::text, '|' ORDER BY x::text), '')) FROM \"$t\" x")"
  done
}

# idle waits until Immich's own background work (reading uploads, making
# thumbnails) is done, so its tables change only by what is done to it.
idle() { py idle.py "$IM" "$work/seed.json" || fail "Immich stayed busy"; }

# --- 1. keys, listing, dry run, copy, compare --------------------------------------
step1() {
  say "1. keys that can write, or lack a permission, are refused before anything is read"
  for k in all write short; do
    if imp nora "$k" --copy > "$work/refused-$k.txt" 2>&1; then fail "the $k key was accepted"; fi
    grep -q "the API key is refused" "$work/refused-$k.txt" || { cat "$work/refused-$k.txt"; fail "the $k key: wrong refusal"; }
  done
  grep -q "may change Immich (all)" "$work/refused-all.txt" && grep -q "asset.update" "$work/refused-write.txt" || fail "the refusals do not name the permission"
  [ "$(grep -vc '^GET /api/\(server/version\|api-keys/me\) ' "$work/wire.log")" = 0 ] || { cat "$work/wire.log"; fail "a refused key read more than its permissions"; }

  # nora already has one of the photos in Hearth, outside Photos.
  sample=$(seedv "sorted(n for n in r['ids'] if n.startswith('IMG_'))[500]")
  python3 - "$HU" nora "$hpass" "$work/lib/$sample" <<'EOF'
import sys
sys.path.insert(0, "scripts/photoimport")
from web import Server
s = Server(sys.argv[1], sys.argv[2], sys.argv[3]); s.signin(sys.argv[3])
s.json("POST", "/api/v1/files/folder", {"path": "/Camera"})
s.call("PUT", "/api/v1/files/content?path=/Camera/mine.jpg", open(sys.argv[4], "rb").read(), {"Content-Type": "image/jpeg"})
EOF
  idle
  immich_snapshot > "$work/immich-before.txt"

  say "1. listing what could be copied"
  imp nora read | tee "$work/list.txt"
  grep -q "Immich counts" "$work/list.txt" && grep -q "in Immich's trash" "$work/list.txt" && grep -q "external library" "$work/list.txt" \
    && grep -q "locked folder" "$work/list.txt" || fail "the listing misses counts or what is left"
  say "1. dry run"
  n0=$(files_of)
  imp nora read --copy --albums --people --dry-run --report "$work/dry.json" > "$work/dry.txt" || { cat "$work/dry.txt"; fail "the dry run"; }
  [ "$(files_of)" = "$n0" ] || fail "the dry run wrote files"
  [ "$(psql_h "SELECT count(*) FROM import_items WHERE importer = 'immich'")" = 0 ] || fail "the dry run wrote the ledger"
  [ "$(originals)" = 0 ] || fail "the dry run downloaded originals"

  say "1. copying everything"
  imp nora read --copy --albums --people --report "$work/r1.json" | tee "$work/r1.txt" || fail "the copy reported failures"
  [ "$(kind "$work/r1.json" photos present)" = 1 ] || fail "the photo nora had was not found by its hash"
  [ "$(kind "$work/dry.json" photos created)" = "$(kind "$work/r1.json" photos created)" ] && \
    [ "$(kind "$work/dry.json" videos created)" = "$(kind "$work/r1.json" videos created)" ] || fail "the dry run's counts differ from the copy's"
  indexed
  say "1. comparing Immich with Hearth"
  compare nora | tee "$work/cmp1.txt" || fail "the copy differs"
  [ "$(psql_h "SELECT count(*) FROM fs_entries e JOIN users u ON e.storage_key = 'home:' || u.id WHERE u.username = 'nora' AND e.path LIKE 'Photos/%' AND e.name LIKE '% (______).%'")" -ge 1 ] \
    || fail "no reused camera name took its clash name"
}

# --- 2. rerun: nothing copied, nothing downloaded ------------------------------------
step2() {
  say "2. running again"
  before=$(originals)
  imp nora read --copy --albums --people --report "$work/r2.json" > "$work/r2.txt" || { cat "$work/r2.txt"; fail "the rerun reported failures"; }
  for k in photos videos details albums people faces; do
    [ "$(kind "$work/r2.json" $k created)" = 0 ] && [ "$(kind "$work/r2.json" $k updated)" = 0 ] || { cat "$work/r2.txt"; fail "the rerun copied $k again"; }
  done
  [ "$(originals)" = "$before" ] || fail "the rerun downloaded $(($(originals) - before)) originals"
  [ "$(jq_ "$work/r2.json" "r['incremental']")" = True ] || fail "the rerun listed everything"
  immich_snapshot > "$work/immich-step2.txt"
}

# --- 3. change Immich, rerun ---------------------------------------------------------
step3() {
  say "3. changing Immich, running again"
  python3 - "$IM" "$work/seed.json" "$work/lib" <<'EOF'
import json, sys
sys.path.insert(0, "scripts/photoimport")
from immich import login
s = json.load(open(sys.argv[2]))
im = login(sys.argv[1], "nora@example.org", s["password"])
ids = s["ids"]
small = sorted(n for n in ids if n.startswith("IMG_"))
import os
token = os.urandom(3).hex()  # a change each time the step runs
im.call("PUT", f"/assets/{ids[small[600]]}", {"description": "changed in Immich " + token, "rating": 2})
im.call("PUT", f"/assets/{ids[small[604]]}", {"description": "also changed " + token})
im.call("PUT", "/assets", {"ids": [ids[small[601]]], "isFavorite": True})
im.call("PUT", "/assets", {"ids": [ids[small[602]]], "visibility": "archive"})
im.call("PUT", f"/albums/{s['albums']['Family']}/assets", {"ids": [ids[small[603]]]})
im.call("PATCH", f"/albums/{s['albums']['Family']}", {"description": "Family " + token})
# A new photo: other bytes than any uploaded (Immich keeps one of each).
new = sys.argv[3] + "/NEW_0001.JPG"
open(new, "wb").write(open(sys.argv[3] + "/BIG_0001.JPG", "rb").read() + b"new in Immich " + token.encode())
im.upload(new, "NEW_0001.JPG", "2026-01-02T03:04:05+01:00")
EOF
  idle # Immich reads the new upload's details
  imp nora read --copy --albums --people --report "$work/r3.json" > "$work/r3.txt" || { cat "$work/r3.txt"; fail "the third run reported failures"; }
  [ "$(kind "$work/r3.json" photos created)" = 1 ] && [ "$(kind "$work/r3.json" details updated)" -ge 2 ] \
    && [ "$(kind "$work/r3.json" albums updated)" = 1 ] || { cat "$work/r3.txt"; fail "the changes did not arrive"; }
  indexed
  compare nora > "$work/cmp3.txt" || { cat "$work/cmp3.txt"; fail "after changing Immich"; }
}

# --- 4. change in Hearth: kept ---------------------------------------------------------
step4() {
  say "4. changing copies in Hearth and their originals in Immich, running again"
  fav=$(seedv "r['ids'][r['favs'][0]]") arch=$(seedv "r['ids'][r['archived'][1]]")
  favid=$(psql_h "SELECT file_id FROM photo_import_assets WHERE source_asset = '$fav'")
  archid=$(psql_h "SELECT file_id FROM photo_import_assets WHERE source_asset = '$arch'")
  python3 - "$HU" nora "$hpass" "$favid" "$archid" <<'EOF'
import sys
sys.path.insert(0, "scripts/photoimport")
from web import Server
s = Server(sys.argv[1], sys.argv[2], sys.argv[3]); s.signin(sys.argv[3])
s.json("POST", "/api/v1/photos/actions", {"ids": [int(sys.argv[4])], "action": "unfavourite"})
s.json("POST", "/api/v1/photos/actions", {"ids": [int(sys.argv[5])], "action": "unarchive"})
EOF
  python3 - "$IM" "$work/seed.json" "$fav" "$arch" <<'EOF'
import json, sys
sys.path.insert(0, "scripts/photoimport")
from immich import login
s = json.load(open(sys.argv[2]))
im = login(sys.argv[1], "nora@example.org", s["password"])
im.call("PUT", f"/assets/{sys.argv[3]}", {"description": "touched in Immich"})
im.call("PUT", f"/assets/{sys.argv[4]}", {"description": "touched in Immich"})
EOF
  idle
  immich_snapshot > "$work/immich-step4.txt"
  imp nora read --copy --report "$work/r4.json" > "$work/r4.txt" || { cat "$work/r4.txt"; fail "the fourth run reported failures"; }
  grep -q "favourite changed in Hearth since it was copied; kept" "$work/r4.txt" && grep -q "archive changed in Hearth since it was copied; kept" "$work/r4.txt" \
    || { cat "$work/r4.txt"; fail "Hearth's changes not reported"; }
  [ "$(psql_h "SELECT count(*) FROM photo_items WHERE file_id = $archid AND archived")" = 0 ] || fail "Hearth's unarchive was undone"
  python3 - "$HU" nora "$hpass" "$favid" <<'EOF' || fail "Hearth's unfavourite was undone"
import sys
sys.path.insert(0, "scripts/photoimport")
from web import Server
s = Server(sys.argv[1], sys.argv[2], sys.argv[3]); s.signin(sys.argv[3])
sys.exit(1 if s.json("GET", f"/api/v1/photos/{sys.argv[4]}")["favourite"] else 0)
EOF
}

# --- 5. interrupted and resumed; --max-bytes ---------------------------------------------
step5() {
  say "5. killing a run half way, then resuming it"
  timeout -s KILL 12 "$work/hearth" import immich --url "$PX" --key-file "$work/key-read" --user nora2 --copy > "$work/r5a.txt" 2>&1 || true
  n=$(psql_h "SELECT count(*) FROM import_items i JOIN users u ON u.id = i.user_id WHERE u.username = 'nora2' AND i.kind = 'asset'")
  pending=$(psql_h "SELECT count(*) FROM import_items i JOIN users u ON u.id = i.user_id WHERE u.username = 'nora2' AND i.kind = 'asset' AND target_tag = ''")
  echo "   recorded before the kill: $n assets ($pending unfinished)"
  [ "$n" -gt 0 ] && [ "$n" -lt "$COUNT" ] || fail "the kill did not land half way ($n assets)"
  imp nora2 read --copy --albums --people --report "$work/r5b.json" > "$work/r5b.txt" || { cat "$work/r5b.txt"; fail "the resumed run reported failures"; }
  indexed
  compare nora2 > "$work/cmp5.txt" || { cat "$work/cmp5.txt"; fail "the resumed copy differs"; }
  say "5. --max-bytes"
  imp nora3 read --copy --max-bytes 200000 --report "$work/r6.json" > "$work/r6.txt" || { cat "$work/r6.txt"; fail "the limited run reported failures"; }
  [ "$(jq_ "$work/r6.json" "r['limitReached']")" = True ] || fail "--max-bytes did not stop the copy"
  [ "$(jq_ "$work/r6.json" "sum(k['bytes'] for k in r['kinds']) <= 200000")" = True ] || fail "--max-bytes passed"
}

# --- 6. Immich unchanged ---------------------------------------------------------------
# Two windows in which only imports touched Immich: steps 1 and 2 (list,
# dry run, copy, rerun), and from after step 4's own edits in Immich to
# the end (an update run, a killed and resumed run, --max-bytes, the
# nightly). Each table of Immich's database is the same at both ends of
# each window, but for Immich's own bookkeeping, which runs on its own
# clock whatever reads it: its record of the test's sign-ins as nora
# (compare.py reads Immich as her), and what its scheduled and start-up
# jobs write (the day's memories, library scans, the integrity check,
# the place names and migration lock it writes when a worker starts).
# Every table with the library itself (assets with their checksums and
# update times, details, files, albums, faces, people, stacks, tags,
# partners, shared links, activity, the audit tables) must not change.
unchanged() { # before after
  diff "$1" "$2" > "$work/immich-diff.txt" || true
  python3 - "$work/immich-diff.txt" <<'EOF2' || fail "Immich changed during the imports"
import sys
changed = sorted({l.split()[1] for l in open(sys.argv[1]) if l[:2] in ("< ", "> ")})
own = {"session", "memory", "memory_asset", "memory_asset_audit", "library", "integrity_report", "geodata_places",
       "kysely_migrations", "kysely_migrations_lock", "system_metadata", "version_history"}
other = [t for t in changed if t not in own]
print("   Immich's tables changed:", ", ".join(changed) or "none", "(its own bookkeeping only)" if not other else "")
sys.exit(1 if other else 0)
EOF2
}
step6() {
  say "6. Immich unchanged by the imports"
  immich_snapshot > "$work/immich-end.txt"
  echo "   Immich's server started $(docker logs "$im" 2>&1 | grep -c 'Immich Server is listening') times during the test"
  unchanged "$work/immich-before.txt" "$work/immich-step2.txt"
  unchanged "$work/immich-step4.txt" "$work/immich-end.txt"
  python3 - "$work/wire.log" <<'EOF2' || fail "a request that is not a read reached Immich"
import re, sys
reads = re.compile(r"^(GET /api/(server/version|api-keys/me|users/me|partners|assets/statistics|assets/[0-9a-f-]{36}(/original)?|albums(/[0-9a-f-]{36})?|stacks|faces)"
                   r"|POST /api/search/metadata) ")
lines = open(sys.argv[1]).read().splitlines()
bad = [l for l in lines if not reads.match(l)]
for l in bad[:10]:
    print("  ", l)
gets = sum(1 for l in lines if l.startswith("GET "))
print(f"   {len(lines)} requests reached Immich: {gets} reads, {len(lines) - gets} searches, {len(bad)} others")
sys.exit(1 if bad else 0)
EOF2
}

# --- 7. the nightly job ------------------------------------------------------------------
step7() {
  say "7. the nightly job"
  "$work/hearth" import immich nightly --list | grep -q "No nightly import" || fail "a nightly import was set up before any"
  if "$work/hearth" import immich nightly --url "$PX" --key-file "$work/key-all" --user nora3 > "$work/n0.txt" 2>&1; then
    fail "the nightly took a key that can write"
  fi
  "$work/hearth" import immich nightly --url "$PX" --key-file "$work/key-read" --user nora3 --albums --people
  "$work/hearth" import immich nightly --list | tee "$work/nl.txt" | grep -q nora3 || fail "the nightly is not listed"
  # The hourly look for due sources, now.
  psql_h "UPDATE jobs SET run_at = now() WHERE kind = 'photoimport.tick'" >/dev/null
  psql_h "SELECT pg_notify('hearth_jobs', '')" >/dev/null
  for i in $(seq 1 600); do
    [ -n "$(psql_h "SELECT last_finished FROM photo_import_sources WHERE last_finished IS NOT NULL")" ] && break
    sleep 1
  done
  [ -n "$(psql_h "SELECT last_finished FROM photo_import_sources WHERE last_finished IS NOT NULL")" ] || fail "the nightly did not run"
  err=$(psql_h "SELECT last_error FROM photo_import_sources")
  [ -z "$err" ] || fail "the nightly failed: $err"
  psql_h "SELECT last_report FROM photo_import_sources" > "$work/nightly.json"
  echo "   nightly: $(jq_ "$work/nightly.json" "', '.join(f\"{k['kind']} {k['created']} new\" for k in r['kinds'])")"
  indexed
  compare nora3 > "$work/cmp7.txt" || { cat "$work/cmp7.txt"; fail "the nightly's copy differs"; }
  "$work/hearth" import immich nightly --user nora3 --off
  "$work/hearth" import immich nightly --list | grep -q "No nightly import" || fail "the nightly is still on"
}

# --- speed ----------------------------------------------------------------------------------
speed() {
  say "speed"
  python3 - "$work/r1.json" "$work/r2.json" <<'EOF'
import json, sys
for f, what in ((sys.argv[1], "first copy"), (sys.argv[2], "rerun")):
    r = json.load(open(f))
    print(f"  {what}: {r['seconds']:.1f} s, {r['itemsPerSecond']:.1f} items/s, {r['mbPerSecond']:.1f} MB/s")
    for k in r["kinds"]:
        n = k["created"] + k["updated"]
        print(f"    {k['kind']:8} {n:6} copied {k['unchanged']:6} unchanged {k.get('present', 0):3} present {k['bytes']/1e6:8.1f} MB {k['seconds']:6.1f} s")
EOF
}

if [ -z "${RESUME:-}" ]; then
  setup
else
  hearth_env
  /usr/local/bin/loadwait go build -o "$work/hearth" ./cmd/hearth
  PX="http://127.0.0.1:$P"
  python3 -c "import socket; socket.create_connection(('127.0.0.1', $P), 1)" 2>/dev/null || start_proxy
  if [ "${FROM:-1}" -le 1 ]; then fresh_hearth; else curl -fsS "$HU/readyz" >/dev/null 2>&1 || start_hearth; fi
fi
for s in step1 step2 step3 step4 step5 step6 step7 speed; do
  [ "${s#step}" != "$s" ] && [ "${s#step}" -lt "${FROM:-1}" ] && continue
  $s
done
say "PASS"
