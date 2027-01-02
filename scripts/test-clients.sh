#!/usr/bin/env bash
# Prove Hearth's WebDAV with real clients: litmus (every suite) and the
# desktop sync app's command-line engine (sync-engine in
# scripts/clients/Dockerfile), syncing generated
# files up, down, both ways, with a rename and a delete, compared by
# checksum; a 60 MB file with a 10 MB chunk size and a 300 MB file with
# the client's own settings must both go up in chunks (counted in the
# client's own log, with each chunk's size: Hearth's request log names
# the route, never the address). Everything runs against a throwaway
# hearth on throwaway Postgres and Valkey; all of it is removed afterwards.
#
#   scripts/test-clients.sh            litmus and the sync engine
#   SKIP_LITMUS=1 scripts/test-clients.sh
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
cd "$(dirname "$0")/.."
export GOTOOLCHAIN=auto

id=$$
pg=hearth-clients-pg-$id kv=hearth-clients-kv-$id
# Scratch on disk in the checkout, never /tmp (kept in memory here; AGENTS.md).
mkdir -p .work/scratch
work=$(mktemp -d "$PWD/.work/scratch/clients.XXXXXX")
pass=$(head -c 18 /dev/urandom | base64 | tr -d '/+=')
port=$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])')
cleanup() {
  [ -n "${hpid:-}" ] && kill "$hpid" 2>/dev/null || true
  docker rm -f "$pg" "$kv" >/dev/null 2>&1 || true
  docker run --rm -v "$work":/w debian:trixie rm -rf /w/a /w/b /w/c /w/d >/dev/null 2>&1 || true
  rm -rf "$work"
}
trap cleanup EXIT

docker build -q -t hearth-clienttest:local scripts/clients >/dev/null
docker run -d --name "$pg" -e POSTGRES_PASSWORD="$pass" -e POSTGRES_DB=hearth -p 127.0.0.1::5432 --tmpfs /var/lib/postgresql postgres:18.6-alpine >/dev/null
docker run -d --name "$kv" -p 127.0.0.1::6379 valkey/valkey:9.1.2-alpine >/dev/null
pgport=$(docker port "$pg" 5432/tcp | head -1 | sed 's/.*://')
kvport=$(docker port "$kv" 6379/tcp | head -1 | sed 's/.*://')
python3 -I scripts/lib/test-ready.py "$pg" docker exec "$pg" pg_isready -h 127.0.0.1 -U postgres -d hearth
python3 -I scripts/lib/test-ready.py "$kv" docker exec "$kv" sh -c 'test "$(valkey-cli ping)" = PONG'

go build -o "$work/hearth" ./cmd/hearth
mkdir -p "$work/web" "$work/files"
printf '<html data-theme="system"><head><link rel="icon" href="/favicon.svg" type="image/svg+xml" /><!--hearth:boot--></head></html>' > "$work/web/index.html"
head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n' > "$work/master.key"
export PUBLIC_URL="http://localhost:$port" LISTEN="127.0.0.1:$port"
export DATABASE_URL="postgres://postgres:$pass@127.0.0.1:$pgport/hearth?sslmode=disable" VALKEY_URL="redis://127.0.0.1:$kvport/0"
export MASTER_KEY_FILE="$work/master.key" STORAGE=local STORAGE_DIR="$work/files" SYNC_LINEAGE_DIR="$work/lineage" WEB_DIR="$work/web" LOG_LEVEL=info
export SIGNIN_FAILURES_PER_IP=10000
printf '%s\n' "$pass" | "$work/hearth" user create --username dan >/dev/null
"$work/hearth" serve > "$work/hearth.log" 2>&1 &
hpid=$!
python3 -I scripts/lib/test-ready.py "pid=$hpid" curl -fsS --max-time 4 "http://127.0.0.1:$port/readyz"

# An app password, as the web app makes one (sign in, then create it).
apppw=$(python3 - "$port" "$pass" <<'PY'
import json, sys, urllib.request, http.cookiejar
port, pw = sys.argv[1], sys.argv[2]
base = f"http://localhost:{port}"
jar = http.cookiejar.CookieJar()
op = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(jar))
def call(path, body, csrf=""):
    req = urllib.request.Request(base + path, data=json.dumps(body).encode(), method="POST",
        headers={"Content-Type": "application/json", "Origin": base, "X-CSRF-Token": csrf})
    return json.load(op.open(req))
boot = call("/api/v1/auth/signin", {"login": "dan", "password": pw})
print(call("/api/v1/me/app-passwords", {"name": "clients"}, boot["csrf"])["secret"])
PY
)
fail() { echo "FAIL: $*"; exit 1; }
run() { docker run --rm --network host -v "$work":/w hearth-clienttest:local "$@"; }

if [ -z "${SKIP_LITMUS:-}" ]; then
  echo "== litmus"
  start=$(date +%s)
  run litmus "http://localhost:$port/remote.php/dav/files/dan/" dan "$apppw" 2>&1 | tee "$work/litmus.log" | grep -E "^-> running|summary|FAIL|WARNING" || [ "${PIPESTATUS[0]}" = 0 ] || fail "litmus (SKIP_LITMUS=1 runs the sync engine alone)"
  echo "litmus took $(( $(date +%s) - start ))s"
fi

echo "== sync engine"
# sync <local dir in /w> [folder on the server] [docker run options]: one
# run of the client, its debug log kept (the chunk counts are read from it).
sync() {
  local dir=$1 remote=${2:-/Sync}; shift; shift || true
  docker run --rm --network host "$@" -v "$work":/w hearth-clienttest:local \
    sync-engine --non-interactive --logdebug -u dan -p "$apppw" --path "$remote" "/w/$dir" "http://localhost:$port" >> "$work/sync-$dir.log" 2>&1 \
    || { echo "sync-engine failed for $dir:"; tail -20 "$work/sync-$dir.log"; exit 1; }
}
# chunks <local dir> <what> [most bytes a chunk may have]: the chunks the
# client sent from that folder (its PUTs into /remote.php/dav/uploads/) and
# their sizes, as its log has them; fewer than two is a failure, since the
# file then went in one request, and so is a chunk over the size given.
chunks() {
  local n sizes most
  n=$(grep -c 'PUT of "[^"]*/remote.php/dav/uploads/[^"]*" FINISHED WITH STATUS "OK"' "$work/sync-$1.log" || true)
  sizes=$(sed -n 's/.*Chunked upload of \([0-9]*\) bytes took.*/\1/p' "$work/sync-$1.log" | tr '\n' ' ')
  most=$(printf '%s\n' $sizes | sort -n | tail -1)
  echo "$2: $n chunks, bytes each: ${sizes:-none}(largest ${most:-none})"
  [ "$n" -ge 2 ] || { echo "$2 was not sent in chunks"; exit 1; }
  [ -z "${3:-}" ] || [ "${most:-0}" -le "$3" ] || { echo "$2: a chunk over $3 bytes"; exit 1; }
}
# The client's chunk size for the first folder: it sends a file in chunks
# only when it is bigger than that (100 MB by default in 3.16).
small=(-e OWNCLOUD_CHUNK_SIZE=10000000)
sums() { (cd "$work/$1" && find . -type f ! -name '.sync_*' ! -name '.*sync.log' ! -name '*.db*' -print0 | sort -z | xargs -0 sha256sum); }
mkdir -p "$work/a/Deep/Er/Est" "$work/a/Ünïcödé dir" "$work/b"
curl -fsS -u "dan:$apppw" -X MKCOL "http://localhost:$port/remote.php/dav/files/dan/Sync" >/dev/null
head -c 62914560 /dev/urandom > "$work/a/big-60MB.bin"
for i in $(seq 1 40); do head -c $((RANDOM * 7)) /dev/urandom > "$work/a/Deep/file-$i.dat"; done
echo "hello" > "$work/a/Deep/Er/Est/leaf.txt"
echo "ünïcödé" > "$work/a/Ünïcödé dir/naïve café 🍰.txt"
files=$(find "$work/a" -type f | wc -l); bytes=$(du -sb "$work/a" | cut -f1)
t0=$(date +%s.%N); sync a /Sync "${small[@]}"; t1=$(date +%s.%N)
echo "up: $files files, $bytes bytes in $(printf '%.1f' "$(echo "$t1 - $t0" | bc -l 2>/dev/null || python3 -c "print($t1-$t0)")")s"
t0=$(date +%s.%N); sync b /Sync "${small[@]}"; t1=$(date +%s.%N)
echo "down: $(python3 -c "print(round($t1-$t0,1))")s"
diff <(sums a) <(sums b) || fail "up and down: the two folders differ"
echo "up and down: identical ($files files)"
chunks a "60 MB file, 10 MB chunk size"
# A 300 MB file, twice, each into its own folder, read back from the
# server and compared. First with the client's own settings, as a person's
# client has them: it starts at 100 MiB and grows its chunks towards a
# minute each, up to its own limit (5 GB), whatever size the server
# advertises, so on a fast line a chunk is far over 100 MB. Then with the
# client's chunk size and its limit both set to 50 MB (its settings file's
# chunkSize and maxChunkSize; here their variables): every chunk under
# it, which is what a proxy with a 100 MB request cap needs (docs/protocols.md,
# "WebDAV"). The limit alone does nothing: the client raises it to its
# chunk size, and sent three chunks of 100 MiB.
big() { # big <local dir> <folder on the server> <what> <most bytes or ""> [docker run options]
  local dir=$1 remote=$2 what=$3 most=$4; shift 4
  mkdir -p "$work/$dir"
  curl -fsS -u "dan:$apppw" -X MKCOL "http://localhost:$port/remote.php/dav/files/dan$remote" >/dev/null
  head -c 314572800 /dev/urandom > "$work/$dir/big-300MB.bin"
  sync "$dir" "$remote" "$@"
  chunks "$dir" "$what" "$most"
  [ "$(curl -fsS -u "dan:$apppw" "http://localhost:$port/remote.php/dav/files/dan$remote/big-300MB.bin" | sha256sum | cut -d' ' -f1)" = "$(sha256sum < "$work/$dir/big-300MB.bin" | cut -d' ' -f1)" ] \
    || { echo "$what: not the same file on the server"; exit 1; }
  echo "$what: identical on the server"
}
big c /Big "300 MB file, the client's own settings" ""
big d /Capped "300 MB file, the client's chunk size and limit at 50 MB" 50000000 -e OWNCLOUD_CHUNK_SIZE=50000000 -e OWNCLOUD_MAX_CHUNK_SIZE=50000000
# Changes on both sides, a rename and a delete.
echo "changed on a" > "$work/a/Deep/Er/Est/leaf.txt"
echo "new on b" > "$work/b/from-b.txt"
mv "$work/a/Deep/file-1.dat" "$work/a/Deep/file-1-renamed.dat"
rm "$work/a/Deep/file-2.dat"
sync a /Sync "${small[@]}"; sync b /Sync "${small[@]}"; sync a /Sync "${small[@]}"
diff <(sums a) <(sums b) || fail "both ways, rename, delete: the two folders differ"
echo "both ways, rename, delete: identical ($(find "$work/a" -type f | wc -l) files)"
{ test ! -e "$work/b/Deep/file-2.dat" && test -e "$work/b/Deep/file-1-renamed.dat" && test -e "$work/a/from-b.txt"; } || fail "a rename, a delete or a new file did not arrive"
echo "rename and delete arrived"
if [ -n "${SHOW_CALLS:-}" ]; then
  grep -o '"method":"[A-Za-z]*","path":"[^"]*","route":"[^"]*","status":[0-9]*' "$work/hearth.log" | grep -v litmus | sed -E 's#/Sync/.*#/Sync/...#; s#uploads/dan/[^"]*#uploads/dan/...#' | sort | uniq -c | sort -rn | head -25
fi
echo "server errors and warnings: $(grep -cE '"level":"(ERROR|WARN)"' "$work/hearth.log" || true)"
