#!/usr/bin/env bash
# The Nextcloud importer (`hearth import nextcloud`, internal/ncimport)
# against a real Nextcloud 35.0.3 (the version cloud.example runs) with
# Calendar, Contacts, Tasks, Notes and end-to-end encryption installed, a
# made-up account and generated data (scripts/ncimport/seed.py). It:
#
#   1. lists, then dry-runs (nothing written), then copies everything and
#      compares it deeply (scripts/ncimport/compare.py);
#   2. reruns: nothing duplicated, no file downloaded again;
#   3. changes the source and reruns: the changes arrive;
#   4. changes copies in Hearth and the source, reruns: Hearth's kept;
#   5. kills a run half way and resumes it; stops one at --max-bytes;
#   6. proves no mail or invitation went out (a mail catcher behind
#      Hearth, the scheduler's queue, the attendees' inboxes), that what
#      Hearth had before is untouched, and that Nextcloud is unchanged
#      (every etag before and after, its activity and audit logs).
#
# Everything is throwaway and on this machine: Postgres, Valkey, MinIO
# (scripts/test.sh --keep), Nextcloud with its own Postgres, a mailpit,
# Hearth built from this checkout. KEEP=1 leaves it all running, and
# RESUME=<its work folder> FROM=<step> runs the steps from FROM again
# against it (with a fresh build of Hearth), to look into a failure.
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
cd "$(dirname "$0")/.."
export GOTOOLCHAIN=auto
id=$$
H=$((20000 + RANDOM % 10000)) P=$((30000 + RANDOM % 10000))
pass=$(head -c 18 /dev/urandom | base64 | tr -d '/+=')
mkdir -p .work
if [ -n "${RESUME:-}" ]; then
  work=$RESUME
  # shellcheck disable=SC1091
  . "$work/state"
else
  work=$(mktemp -d -p "$PWD/.work" ncimport-XXXX)
  net=hearth-ncimport-net-$id nc=hearth-ncimport-nc-$id ncdb=hearth-ncimport-ncdb-$id mp=hearth-ncimport-mailpit-$id
fi
cleanup() {
  if [ -n "${KEEP:-}" ]; then echo "kept: $nc $ncdb $mp, hearth pid ${hearth_pid:-}, work $work; ${svc_rm:-}"; return; fi
  [ -n "${hearth_pid:-}" ] && kill "$hearth_pid" 2>/dev/null || true
  docker rm -f "$nc" "$ncdb" "$mp" >/dev/null 2>&1 || true
  docker network rm "$net" >/dev/null 2>&1 || true
  [ -n "${svc_rm:-}" ] && eval "$svc_rm" >/dev/null 2>&1 || true
  rm -rf "$work"
}
trap cleanup EXIT
say() { echo "== $*"; }
fail() { echo "FAIL: $*"; [ -f "$work/hearth.log" ] && tail -20 "$work/hearth.log"; exit 1; }
py() { python3 "scripts/ncimport/$1" "${@:2}"; }

# Hearth's settings, for the server and the import command alike.
hearth_env() {
  export PUBLIC_URL="http://localhost:$H" LISTEN="127.0.0.1:$H" DATABASE_URL="$TEST_DATABASE_URL" VALKEY_URL="$TEST_VALKEY_URL"
  export MASTER_KEY_FILE="$work/master.key" STORAGE=local STORAGE_DIR="$work/files" SYNC_LINEAGE_DIR="$work/lineage" LOG_LEVEL=info TRUSTED_PROXIES=""
  export MAIL_SMTP_HOST=127.0.0.1 MAIL_SMTP_PORT="$smtpport" MAIL_SMTP_TLS=none MAIL_FROM=hearth@example.org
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

setup() {
  # --- throwaway Hearth services -------------------------------------------------
  eval "$(NO_MAIL_SERVER=1 scripts/test.sh --keep | tee "$work/svc" | grep '^export')"
  svc_rm=$(grep -o 'docker rm -f .*' "$work/svc")

  # --- Nextcloud 35.0.3 on its own Postgres ---------------------------------------
  say "starting Nextcloud 35.0.3 on localhost:$P"
  docker network create "$net" >/dev/null
  docker run -d --name "$ncdb" --network "$net" -e POSTGRES_PASSWORD="$pass" -e POSTGRES_DB=nextcloud -e POSTGRES_USER=nextcloud \
    --tmpfs /var/lib/postgresql/data postgres:17-alpine >/dev/null
  until docker exec "$ncdb" pg_isready -U nextcloud >/dev/null 2>&1; do sleep 0.5; done
  docker run -d --name "$nc" --network "$net" -p 127.0.0.1:$P:80 \
    -e POSTGRES_HOST="$ncdb" -e POSTGRES_DB=nextcloud -e POSTGRES_USER=nextcloud -e POSTGRES_PASSWORD="$pass" \
    -e NEXTCLOUD_ADMIN_USER=admin -e NEXTCLOUD_ADMIN_PASSWORD="$pass" -e NEXTCLOUD_TRUSTED_DOMAINS="localhost localhost:$P" \
    nextcloud:35.0.3-apache@sha256:f22d1dd63844bd15bbf6c2019149653c3d1c775ba48b173b56c3c6ad5f386196 >/dev/null
  for i in $(seq 1 180); do
    curl -fsS "http://localhost:$P/status.php" 2>/dev/null | grep -q '"installed":true' && break
    sleep 2
  done
  curl -fsS "http://localhost:$P/status.php" | grep -q '"versionstring":"35.0.3"' || fail "Nextcloud 35.0.3 did not install"
  occ() { docker exec -u www-data "$nc" php occ "$@"; }
  # The app store answers "not found" now and then: a few tries each.
  for app in calendar contacts tasks notes end_to_end_encryption; do
    for try in 1 2 3 4 5; do
      out=$(occ app:install "$app" 2>&1) && break
      echo "$out" | grep -q 'already installed' && break
      [ "$try" = 5 ] && fail "app $app: $out"
      sleep 5
    done
  done
  occ app:enable admin_audit >/dev/null
  # The seed makes more calendars in a minute than Nextcloud allows a person.
  occ config:app:set dav rateLimitCalendarCreation --value=1000 >/dev/null
  occ config:app:set admin_audit logfile --value=/var/www/html/data/audit.log >/dev/null
  # The audit log writes at level info (1); Nextcloud's default (2) drops it.
  occ config:system:set loglevel --value=1 --type=integer >/dev/null
  upass="nora-$pass"
  docker exec -u www-data -e OC_PASS="$upass" "$nc" php occ user:add --password-from-env --display-name "Nora Cloud" nora >/dev/null
  occ user:setting nora settings email nora@example.org
  NC="http://localhost:$P"

  say "seeding made-up data"
  seed=$(py seed.py "$NC" nora "$upass" admin "$pass" "$work") || fail "seeding"
  echo "$seed"
  occ dav:sync-birthday-calendar nora >/dev/null
  app=$(docker exec -u www-data -e NC_PASS="$upass" "$nc" php occ user:add-app-password --password-from-env nora | tail -1)
  printf '%s\n' "$app" > "$work/app-password"
  chmod 600 "$work/app-password"
  e2ee=$(echo "$seed" | python3 -c 'import json,sys; print(json.load(sys.stdin)["e2ee"])')

  # --- Hearth, with a mail catcher -----------------------------------------------
  say "starting Hearth on localhost:$H with a mail catcher"
  docker run -d --name "$mp" -p 127.0.0.1::1025 -p 127.0.0.1::8025 \
    axllent/mailpit:v1.21@sha256:81370195cd4a0eab9604d17c2617a7525b0486f9365555253b6c5376c6350f1a >/dev/null
  mport() { docker port "$mp" "$1/tcp" | head -1 | sed 's/.*://'; }
  smtpport=$(mport 1025) mpapi="http://127.0.0.1:$(mport 8025)"
  until curl -fsS "$mpapi/api/v1/info" >/dev/null 2>&1; do sleep 0.3; done
  head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n' > "$work/master.key"
  go run ./scripts/resetdb "$TEST_DATABASE_URL" "$TEST_VALKEY_URL"
  hpass="hearth-$pass"
  hearth_env
  /usr/local/bin/loadwait go build -o "$work/hearth" ./cmd/hearth
  for u in nora nora2 nora3; do
    printf '%s\n' "$hpass" | "$work/hearth" user create --username "$u" --email "$u@example.org" >/dev/null
  done
  # Bob and Carol have accounts here and are invited in Nora's meetings:
  # Hearth's scheduling would put invitations in their inboxes.
  printf '%s\n' "$hpass" | "$work/hearth" user create --username bob --email bob@example.org >/dev/null
  start_hearth

  # Everything a later RESUME needs (kept inside the work folder, removed
  # with it).
  declare -p net nc ncdb mp P H pass upass hpass NC app e2ee smtpport mpapi svc_rm \
    TEST_DATABASE_URL TEST_VALKEY_URL > "$work/state"
  chmod 600 "$work/state"
}

# Signs in as $1 and makes an app password for Hearth's DAV.
happ() {
  python3 - "$HU" "$1" "$hpass" <<'EOF'
import json, sys
sys.path.insert(0, "scripts/ncimport")
from web import Server
s = Server(sys.argv[1], sys.argv[2], sys.argv[3]); s.signin(sys.argv[3])
print(s.json("POST", "/api/v1/me/app-passwords", {"name": "compare"})["secret"])
EOF
}
psql_h() { docker exec "$(echo "$svc_rm" | grep -o 'hearth-test-pg-[0-9]*')" psql -U postgres -d hearth -tAc "$1"; }

imp() { # user args...
  local u=$1; shift
  "$work/hearth" import nextcloud --url "$NC" --nc-user nora --password-file "$work/app-password" --user "$u" --copy "$@"
}
PATHS=(/Documents /Photos /Bulk /Private /AdminShared /toplevel.txt)
# Compared deeply: all but /toplevel.txt, which Hearth had first (and
# keeps, step 1 checks).
CMP=(/Documents /Photos /Bulk /Private /AdminShared)
ROOTS=()
for p in "${PATHS[@]}"; do ROOTS+=(--files "$p"); done
ALL=(--calendars --contacts --notes "${ROOTS[@]}")
files_of() { find "$work/files" -type f | wc -l; }
nc_gets() { docker logs --since "$1" "$nc" 2>&1 | grep -c '"GET /remote.php/dav/files/nora/' || true; }
audit_lines() { docker exec "$nc" sh -c 'wc -l < /var/www/html/data/audit.log 2>/dev/null || echo 0'; }
activities() { docker exec "$ncdb" psql -U nextcloud -d nextcloud -tAc "SELECT count(*) FROM oc_activity"; }
jq_() { python3 -c "import json,sys; r=json.load(open(sys.argv[1])); print(eval(sys.argv[2]))" "$@"; }
kind() { jq_ "$1" "[k for k in r['kinds'] if k['kind']=='$2'][0]['$3']"; }

# --- 1. list, dry run, copy, compare ---------------------------------------------
step1() {
  # What Nora already has in Hearth: a file at a path Nextcloud has too.
  curl -fsS -u "nora:$noraapp" -T - "$HU/remote.php/dav/files/nora/toplevel.txt" <<< "Hearth's own" >/dev/null
  py snapshot.py "$NC" nora "$upass" > "$work/before.json"
  audit_lines > "$work/audit0"
  activities > "$work/act0"
  say "1. listing what could be copied"
  imp nora | tee "$work/list.txt"
  grep -q "Bulk" "$work/list.txt" && grep -q "birthdays" "$work/list.txt" || fail "the listing misses folders or the left-out birthdays calendar"
  say "1. dry run"
  n0=$(files_of)
  imp nora "${ALL[@]}" --dry-run --report "$work/dry.json" > "$work/dry.txt"
  cat "$work/dry.txt"
  [ "$(files_of)" = "$n0" ] || fail "the dry run wrote files"
  [ "$(psql_h 'SELECT count(*) FROM import_items WHERE importer = '\''nextcloud'\''')" = 0 ] || fail "the dry run wrote the ledger"
  [ "$(kind "$work/dry.json" files created)" -ge 1000 ] || fail "the dry run planned too few files"
  say "1. copying everything"
  imp nora "${ALL[@]}" --report "$work/r1.json" | tee "$work/r1.txt" || fail "the copy reported failures"
  say "1. comparing Nextcloud with Hearth"
  py compare.py "$NC" nora "$upass" "$HU" nora "$noraapp" "$hpass" "${CMP[@]}" \
    | tee "$work/cmp1.txt" || fail "the copy differs"
  [ "$(curl -fsS -u "nora:$noraapp" "$HU/remote.php/dav/files/nora/toplevel.txt")" = "Hearth's own" ] || fail "Hearth's own file was overwritten"
  grep -q 'toplevel.txt: already in Hearth' "$work/r1.txt" || fail "Hearth's own file not reported as skipped"
  grep -q 'AdminShared: shared with the account' "$work/r1.txt" || fail "the shared folder not reported"
  if [ "$e2ee" = True ]; then grep -q 'Private: end-to-end encrypted' "$work/r1.txt" || fail "the encrypted folder not reported"; fi
}

# --- 2. rerun: nothing duplicated, nothing downloaded again -------------------------
step2() {
  say "2. running again"
  since=$(date +%s)
  sleep 1
  imp nora "${ALL[@]}" --report "$work/r2.json" > "$work/r2.txt" || fail "the rerun reported failures"
  for k in calendars events addressbooks contacts notes folders files; do
    [ "$(kind "$work/r2.json" $k created)" = 0 ] && [ "$(kind "$work/r2.json" $k updated)" = 0 ] || fail "the rerun copied $k again"
  done
  [ "$(nc_gets "$since")" = 0 ] || fail "the rerun downloaded $(nc_gets "$since") files again"
  # Calendars, contacts and notes again (a duplicate would show); files
  # cannot be duplicated (one path each) and none was read again.
  COMPARE=calendars,contacts,notes py compare.py "$NC" nora "$upass" "$HU" nora "$noraapp" "$hpass" > "$work/cmp2.txt" \
    || { cat "$work/cmp2.txt"; fail "after the rerun"; }

  say "1-2. Nextcloud unchanged by the imports"
  py snapshot.py "$NC" nora "$upass" > "$work/after.json"
  cmp -s "$work/before.json" "$work/after.json" || { diff "$work/before.json" "$work/after.json" | head; fail "Nextcloud changed"; }
  [ "$(activities)" = "$(cat "$work/act0")" ] || fail "Nextcloud's activity log grew"
  docker exec "$nc" sh -c "tail -n +$(($(cat "$work/audit0") + 1)) /var/www/html/data/audit.log" > "$work/audit.txt" || true
  # Every request the imports made is in it: sign-ins and reads only (a
  # file "accessed"), never one that writes.
  [ -s "$work/audit.txt" ] || fail "Nextcloud's audit log recorded nothing of the imports"
  python3 - "$work/audit.txt" <<'EOF' || fail "Nextcloud's audit log shows a change during the imports"
import json, re, sys
bad = [l for l in map(json.loads, open(sys.argv[1]))
       if l["method"] not in ("GET", "HEAD", "PROPFIND", "REPORT", "SEARCH", "OPTIONS")
       or re.search(r"created|written|deleted|renamed|moved|copied|restored|shared|updated", l["message"])]
for l in bad:
    print(l["method"], l["url"], l["message"][:200])
print(f"   audit log: {sum(1 for _ in open(sys.argv[1]))} lines during the imports, none a change")
sys.exit(1 if bad else 0)
EOF
}

# --- 3. change the source, rerun ------------------------------------------------------
step3() {
  say "3. changing Nextcloud, running again"
  curl -fsS -u "nora:$upass" -T - "$NC/remote.php/dav/files/nora/Documents/Deep/a/b/deep.txt" <<< "changed in Nextcloud" >/dev/null
  curl -fsS -u "nora:$upass" -T - "$NC/remote.php/dav/files/nora/Documents/new%20file.txt" <<< "new in Nextcloud" >/dev/null
  python3 - "$NC" "$upass" <<'EOF'
import sys
sys.path.insert(0, "scripts/ncimport")
from web import Server
s = Server(sys.argv[1], "nora", sys.argv[2])
p = "/remote.php/dav/calendars/nora/personal/ahead.ics"
_, d, _ = s.call("GET", p)
s.call("PUT", p, d.decode().replace("Planning ahead", "Planning ahead, moved"), {"Content-Type": "text/calendar"})
p = "/remote.php/dav/addressbooks/users/nora/contacts/chidi.vcf"
_, d, _ = s.call("GET", p)
s.call("PUT", p, d.decode().replace("chidi@example.ng", "chidi@example.com"), {"Content-Type": "text/vcard"})
n = [n for n in s.json("GET", "/index.php/apps/notes/api/v1/notes") if n["title"] == "Shopping"][0]
s.json("PUT", f"/index.php/apps/notes/api/v1/notes/{n['id']}", {"content": "# Shopping\n\n- milk\n- bread\n- eggs\n"})
EOF
  imp nora "${ALL[@]}" --report "$work/r3.json" > "$work/r3.txt" || fail "the third run reported failures"
  [ "$(kind "$work/r3.json" files updated)" = 1 ] && [ "$(kind "$work/r3.json" files created)" = 1 ] || { cat "$work/r3.txt"; fail "file changes"; }
  [ "$(kind "$work/r3.json" events updated)" = 1 ] && [ "$(kind "$work/r3.json" contacts updated)" = 1 ] && [ "$(kind "$work/r3.json" notes updated)" = 1 ] \
    || { cat "$work/r3.txt"; fail "calendar, contact or note changes"; }
  py compare.py "$NC" nora "$upass" "$HU" nora "$noraapp" "$hpass" /Documents > "$work/cmp3.txt" \
    || { cat "$work/cmp3.txt"; fail "after changing Nextcloud"; }
}

# --- 4. change copies in Hearth: kept -----------------------------------------------
step4() {
  say "4. changing copies in Hearth and the originals, running again"
  curl -fsS -u "nora:$noraapp" -T - "$HU/remote.php/dav/files/nora/Documents/new%20file.txt" <<< "edited in Hearth" >/dev/null
  curl -fsS -u "nora:$upass" -T - "$NC/remote.php/dav/files/nora/Documents/new%20file.txt" <<< "edited in Nextcloud" >/dev/null
  python3 - "$HU" "$noraapp" "$NC" "$upass" <<'EOF'
import sys
sys.path.insert(0, "scripts/ncimport")
from web import Server
h, n = Server(sys.argv[1], "nora", sys.argv[2]), Server(sys.argv[3], "nora", sys.argv[4])
for srv, home, word in [(h, "/remote.php/dav/calendars/nora/nextcloud-personal/", "Hearth"),
                        (n, "/remote.php/dav/calendars/nora/personal/", "Nextcloud")]:
    _, d, _ = srv.call("GET", home + "allday.ics")
    srv.call("PUT", home + "allday.ics", d.decode().replace("all-day", "all-day, edited in " + word), {"Content-Type": "text/calendar"})
EOF
  imp nora "${ALL[@]}" --report "$work/r4.json" > "$work/r4.txt" || fail "the fourth run reported failures"
  grep -q 'new file.txt: changed in Hearth' "$work/r4.txt" && grep -q 'allday.ics: changed in Hearth' "$work/r4.txt" || { cat "$work/r4.txt"; fail "Hearth's changes not reported"; }
  [ "$(curl -fsS -u "nora:$noraapp" "$HU/remote.php/dav/files/nora/Documents/new%20file.txt")" = "edited in Hearth" ] || fail "Hearth's file overwritten"
  curl -fsS -u "nora:$noraapp" "$HU/remote.php/dav/calendars/nora/nextcloud-personal/allday.ics" | grep -q "edited in Hearth" || fail "Hearth's event overwritten"
}

# --- 5. interrupted and resumed; --max-bytes ------------------------------------------
step5() {
  say "5. killing a run half way through the files, then resuming it"
  timeout -s KILL 8 "$work/hearth" import nextcloud --url "$NC" --nc-user nora --password-file "$work/app-password" --user nora2 --copy \
    --files /Bulk --files /Photos > "$work/r5a.txt" 2>&1 || true
  pending=$(psql_h "SELECT count(*) FROM import_items i JOIN users u ON u.id = i.user_id WHERE u.username = 'nora2' AND i.importer = 'nextcloud'")
  echo "   rows recorded before the kill: $pending"
  [ "$pending" -gt 0 ] && [ "$pending" -lt 1000 ] || fail "the kill did not land half way ($pending rows)"
  imp nora2 --calendars --files /Bulk --files /Photos --report "$work/r5b.json" > "$work/r5b.txt" || fail "the resumed run reported failures"
  nora2app=$(happ nora2)
  COMPARE=calendars,files py compare.py "$NC" nora "$upass" "$HU" nora2 "$nora2app" "$hpass" /Bulk /Photos > "$work/cmp5.txt" \
    || { cat "$work/cmp5.txt"; fail "the resumed copy differs"; }
  say "5. --max-bytes"
  imp nora3 --files /Documents --max-bytes 200 --report "$work/r6.json" > "$work/r6.txt" || fail "the limited run reported failures"
  [ "$(jq_ "$work/r6.json" "r['limitReached']")" = True ] || fail "--max-bytes did not stop the copy"
  [ "$(jq_ "$work/r6.json" "[k for k in r['kinds'] if k['kind']=='files'][0]['bytes'] <= 200")" = True ] || fail "--max-bytes passed"
  [ "$(kind "$work/r6.json" files created)" -ge 1 ] || fail "--max-bytes copied nothing below the limit"
}

# --- 6. nothing sent --------------------------------------------------------------------
step6() {
  say "6. no mail, no invitations, no reminders for the past"
  sleep 3 # the scheduler polls its queue
  [ "$(curl -fsS "$mpapi/api/v1/messages" | python3 -c 'import json,sys; print(json.load(sys.stdin)["total"])')" = 0 ] || fail "mail was sent"
  [ "$(psql_h "SELECT count(*) FROM jobs WHERE kind = 'pim.imip'")" = 0 ] || fail "calendar mail was queued"
  [ "$(psql_h "SELECT count(*) FROM pim_inbox i JOIN users u ON u.id = i.user_id WHERE u.username = 'bob'")" = 0 ] || fail "bob got an invitation"
  [ "$(psql_h "SELECT count(*) FROM pim_alarms WHERE fire_at < now()")" = 0 ] || fail "a reminder was planned in the past"
  [ "$(psql_h "SELECT count(*) FROM notifications WHERE kind = 'calendar'")" = 0 ] || fail "calendar notifications were made"
}

# --- speed ---------------------------------------------------------------------------------
speed() {
  say "speed of the first copy"
  python3 - "$work/r1.json" <<'EOF'
import json, sys
r = json.load(open(sys.argv[1]))
for k in r["kinds"]:
    n = k["created"] + k["updated"]
    print(f"  {k['kind']:13} {n:5} items {k['bytes']/1e6:8.1f} MB {k['seconds']:6.1f} s"
          f"  {n/max(k['seconds'],1e-9):7.1f} items/s {k['bytes']/1e6/max(k['seconds'],1e-9):6.1f} MB/s")
print(f"  whole run: {r['seconds']:.1f} s, {r['itemsPerSecond']:.1f} items/s, {r['mbPerSecond']:.1f} MB/s")
EOF
}

if [ -z "${RESUME:-}" ]; then
  setup
else
  hearth_env
  /usr/local/bin/loadwait go build -o "$work/hearth" ./cmd/hearth
  if ! curl -fsS "$HU/readyz" >/dev/null 2>&1; then start_hearth; fi
fi
noraapp=$(happ nora)
for s in step1 step2 step3 step4 step5 step6 speed; do
  [ "${s#step}" != "$s" ] && [ "${s#step}" -lt "${FROM:-1}" ] && continue
  $s
done
say "PASS"
