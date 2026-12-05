#!/usr/bin/env bash
# Federated sharing (Open Cloud Mesh) against the reference server
# (scripts/lib/reference-server.sh), both ways:
#
#   1. a user there shares a file with a Hearth user; the Hearth user
#      accepts and reads it through Hearth;
#   2. a Hearth user shares a file with the user there; the reference
#      server accepts it and reads it through its own WebDAV.
#
# Everything is throwaway and on this machine: Postgres, Valkey, the
# reference server (SQLite) in containers, Hearth built from this checkout.
# Both sides speak http here, which only FEDERATION_ALLOW_INSECURE (Hearth)
# and allow_local_remote_servers (the reference server) permit; never on a
# real server.
#
# Addresses: Hearth answers at http://localhost:$H on this host, the
# reference server at http://localhost:$P. Inside its container "localhost:$H" is a
# socat sidecar in its network namespace that forwards to Hearth, so both
# servers know each other by the same names.
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
cd "$(dirname "$0")/.."
export GOTOOLCHAIN=auto
# shellcheck source=lib/reference-server.sh
. scripts/lib/reference-server.sh
id=$$
H=$((20000 + RANDOM % 10000)) P=$((30000 + RANDOM % 10000))
pass=$(head -c 18 /dev/urandom | base64 | tr -d '/+=')
# Scratch on disk in the checkout, never /tmp (kept in memory here; AGENTS.md).
mkdir -p .work/scratch
work=$(mktemp -d "$PWD/.work/scratch/federation.XXXXXX")
ref=hearth-fed-ref-$id side=hearth-fed-side-$id fwd=hearth-fed-fwd-$id
cleanup() {
  # KEEP=1 leaves everything running, to look into a failure.
  if [ -n "${KEEP:-}" ]; then echo "kept: $ref $side $fwd, hearth pid ${hearth_pid:-}, work $work"; return; fi
  [ -n "${hearth_pid:-}" ] && kill "$hearth_pid" 2>/dev/null || true
  docker rm -f "$ref" "$side" "$fwd" >/dev/null 2>&1 || true
  [ -n "${svc_rm:-}" ] && eval "$svc_rm" >/dev/null 2>&1 || true
  rm -rf "$work"
}
trap cleanup EXIT

say() { echo "== $*"; }
fail() { echo "FAIL: $*"; [ -f "$work/hearth.log" ] && tail -20 "$work/hearth.log"; exit 1; }

# --- throwaway Postgres and Valkey -----------------------------------------
# No mail server: federation sends no mail (NO_MAIL_SERVER=1).
eval "$(NO_MAIL_SERVER=1 scripts/test.sh --keep | tee "$work/svc" | grep '^export')"
svc_rm=$(grep -o 'docker rm -f .*' "$work/svc")

# --- the reference server ---------------------------------------------------
say "starting the reference server on localhost:$P"
ref_admin alice "$pass" "localhost localhost:$P"
docker run -d --name "$ref" -p 127.0.0.1:$P:80 --add-host host.docker.internal:host-gateway \
  -e SQLITE_DATABASE=ref "${REF_ARGS[@]}" "$REF_IMAGE" >/dev/null
# Hearth on the host, as the reference server's container sees "localhost:$H".
gw=$(docker network inspect bridge --format '{{(index .IPAM.Config 0).Gateway}}')
docker run -d --name "$side" --network container:"$ref" alpine/socat:1.8.0.3 \
  "TCP-LISTEN:$H,fork,reuseaddr,bind=127.0.0.1" "TCP:$gw:$H" >/dev/null
occ() { ref_occ "$ref" "$@"; }
ref_wait "http://localhost:$P" 120 2 || fail "the reference server did not install"
occ config:system:set allow_local_remote_servers --value=true --type=boolean >/dev/null
occ config:system:set overwrite.cli.url --value="http://localhost:$P" >/dev/null
occ config:system:set overwritehost --value="localhost:$P" >/dev/null
occ config:system:set overwriteprotocol --value=http >/dev/null
occ app:enable federatedfilesharing >/dev/null || true
ref_dav() { curl -fsS -u "alice:$pass" "$@"; }
ocs() { curl -fsS -u "alice:$pass" -H 'OCS-APIRequest: true' -H 'Accept: application/json' "$@"; }

# --- Hearth -------------------------------------------------------------------
say "starting Hearth on localhost:$H"
go build -o "$work/hearth" ./cmd/hearth
head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n' > "$work/master.key"
go run ./scripts/resetdb "$TEST_DATABASE_URL" "$TEST_VALKEY_URL"
export PUBLIC_URL="http://localhost:$H" LISTEN="$gw:$H" DATABASE_URL="$TEST_DATABASE_URL" VALKEY_URL="$TEST_VALKEY_URL"
export MASTER_KEY_FILE="$work/master.key" STORAGE=local STORAGE_DIR="$work/files" SYNC_LINEAGE_DIR="$work/lineage" LOG_LEVEL=info
export FEDERATION=on FEDERATION_ALLOW_INSECURE=true TRUSTED_PROXIES=""
# The API alone is tested here: a bare page stands in for the web app.
mkdir -p "$work/web"
printf '<html data-theme="system"><head><link rel="icon" href="/favicon.svg" type="image/svg+xml" /><!--hearth:boot--></head></html>' > "$work/web/index.html"
export WEB_DIR="$work/web"
printf '%s\n' "$pass" | "$work/hearth" user create --username dan --display-name "Dan Hearth" >/dev/null
"$work/hearth" serve > "$work/hearth.log" 2>&1 &
hearth_pid=$!
# This host reaches Hearth as localhost:$H too.
docker run -d --name "$fwd" --network host alpine/socat:1.8.0.3 \
  "TCP-LISTEN:$H,fork,reuseaddr,bind=127.0.0.1" "TCP:$gw:$H" >/dev/null
for i in $(seq 1 60); do curl -fsS "http://localhost:$H/readyz" >/dev/null 2>&1 && break; sleep 0.5; done
curl -fsS "http://localhost:$H/readyz" >/dev/null || fail "Hearth did not start"
docker exec "$ref" curl -fsS "http://localhost:$H/ocm-provider/" >/dev/null || fail "the reference server cannot reach Hearth"

jar="$work/jar"
csrf=$(curl -fsS -c "$jar" -H "Origin: http://localhost:$H" -H 'Content-Type: application/json' \
  -d "{\"login\":\"dan\",\"password\":\"$pass\"}" "http://localhost:$H/api/v1/auth/signin" | python3 -c 'import json,sys; print(json.load(sys.stdin)["csrf"])')
hearth() { # method path [json]
  curl -sS -b "$jar" -H "Origin: http://localhost:$H" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' \
    -X "$1" "http://localhost:$H/api/v1$2" ${3:+-d "$3"}
}

# --- 1. reference server -> Hearth --------------------------------------------
say "1. alice (reference server) shares fed.txt with dan@localhost:$H"
echo "from the reference server" | ref_dav -T - "http://localhost:$P/remote.php/dav/files/alice/fed.txt"
out=$(ocs -X POST "http://localhost:$P/ocs/v2.php/apps/files_sharing/api/v1/shares" \
  --data-urlencode "path=/fed.txt" -d shareType=6 --data-urlencode "shareWith=dan@http://localhost:$H")
echo "$out" | python3 -c 'import json,sys; d=json.load(sys.stdin); assert d["ocs"]["meta"]["statuscode"] in (100,200), d' \
  || fail "the reference server could not share: $out"
rid=$(hearth GET /shares/remote | python3 -c 'import json,sys; s=json.load(sys.stdin)["shares"]; print(s[0]["id"])') \
  || fail "the share did not arrive in Hearth"
hearth POST "/shares/remote/$rid/accept" >/dev/null
got=$(curl -fsS -b "$jar" "http://localhost:$H/api/v1/files/content?path=/fed.txt") || fail "Hearth cannot read the share"
[ "$got" = "from the reference server" ] || fail "read '$got'"
say "1. OK: dan read '$got' through Hearth"

# --- 2. Hearth -> reference server --------------------------------------------
say "2. dan (Hearth) shares tohere.txt with alice@localhost:$P"
curl -fsS -b "$jar" -H "Origin: http://localhost:$H" -H "X-CSRF-Token: $csrf" -X PUT --data-binary "from hearth" \
  "http://localhost:$H/api/v1/files/content?path=/tohere.txt" >/dev/null
out=$(hearth POST /shares "{\"path\":\"/tohere.txt\",\"type\":\"remote\",\"with\":\"alice@http://localhost:$P\"}")
echo "$out" | grep -q '"type":"remote"' || fail "Hearth could not share: $out"
pid=$(ocs "http://localhost:$P/ocs/v2.php/apps/files_sharing/api/v1/remote_shares/pending" \
  | python3 -c 'import json,sys; print(json.load(sys.stdin)["ocs"]["data"][0]["id"])') || fail "the share did not arrive on the reference server"
ocs -X POST "http://localhost:$P/ocs/v2.php/apps/files_sharing/api/v1/remote_shares/pending/$pid" >/dev/null
got=$(ref_dav "http://localhost:$P/remote.php/dav/files/alice/tohere.txt") || fail "the reference server cannot read the share"
[ "$got" = "from hearth" ] || fail "read '$got'"
say "2. OK: alice read '$got' through the reference server"

# --- 3. a folder, reference server -> Hearth ---------------------------------
say "3. alice shares the folder Album with dan"
ref_dav -X MKCOL "http://localhost:$P/remote.php/dav/files/alice/Album" >/dev/null
echo "one" | ref_dav -T - "http://localhost:$P/remote.php/dav/files/alice/Album/one.txt"
ocs -X POST "http://localhost:$P/ocs/v2.php/apps/files_sharing/api/v1/shares" \
  --data-urlencode "path=/Album" -d shareType=6 --data-urlencode "shareWith=dan@http://localhost:$H" >/dev/null
rid=$(hearth GET /shares/remote | python3 -c 'import json,sys; print([s["id"] for s in json.load(sys.stdin)["shares"] if s["name"]=="Album"][0])') \
  || fail "the folder share did not arrive"
hearth POST "/shares/remote/$rid/accept" >/dev/null
hearth GET "/files/list?path=/Album" | grep -q '"one.txt"' || fail "Hearth cannot list the shared folder"
curl -fsS -b "$jar" -H "Origin: http://localhost:$H" -H "X-CSRF-Token: $csrf" -X PUT --data-binary "two" \
  "http://localhost:$H/api/v1/files/content?path=/Album/two.txt" >/dev/null || fail "Hearth cannot write into the shared folder"
[ "$(ref_dav "http://localhost:$P/remote.php/dav/files/alice/Album/two.txt")" = "two" ] || fail "the write did not reach the reference server"
say "3. OK: dan listed the folder and wrote two.txt into it"

# --- 4. withdrawing, both ways ---------------------------------------------------
say "4. dan stops sharing tohere.txt; alice stops sharing fed.txt"
sid=$(hearth GET /shares/mine | python3 -c 'import json,sys; print([s["id"] for s in json.load(sys.stdin)["shares"] if s["type"]=="remote"][0])')
hearth DELETE "/shares/$sid" >/dev/null
for i in $(seq 1 20); do
  code=$(curl -s -o /dev/null -w '%{http_code}' -u "alice:$pass" "http://localhost:$P/remote.php/dav/files/alice/tohere.txt")
  [ "$code" = 404 ] && break; sleep 1
done
[ "$code" = 404 ] || fail "the reference server still serves tohere.txt ($code)"
nsid=$(ocs "http://localhost:$P/ocs/v2.php/apps/files_sharing/api/v1/shares?path=/fed.txt" | python3 -c 'import json,sys; print(json.load(sys.stdin)["ocs"]["data"][0]["id"])')
ocs -X DELETE "http://localhost:$P/ocs/v2.php/apps/files_sharing/api/v1/shares/$nsid" >/dev/null
for i in $(seq 1 20); do
  code=$(curl -s -o /dev/null -w '%{http_code}' -b "$jar" "http://localhost:$H/api/v1/files/content?path=/fed.txt")
  [ "$code" = 404 ] && break; sleep 1
done
[ "$code" = 404 ] || fail "Hearth still serves fed.txt ($code)"
say "4. OK: both withdrawals reached the other side"
echo "federation: both ways OK"
