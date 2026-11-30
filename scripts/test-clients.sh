#!/usr/bin/env bash
# Prove Hearth's WebDAV with real clients: litmus (every suite) and the
# Nextcloud desktop client's sync engine (nextcloudcmd), syncing generated
# files up, down, both ways, with a rename and a delete, compared by
# checksum. Everything runs against a throwaway hearth on throwaway
# Postgres and Valkey; all of it is removed afterwards.
#
#   scripts/test-clients.sh            litmus and nextcloudcmd
#   SKIP_LITMUS=1 scripts/test-clients.sh
set -euo pipefail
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
  docker run --rm -v "$work":/w debian:trixie rm -rf /w/a /w/b >/dev/null 2>&1 || true
  rm -rf "$work"
}
trap cleanup EXIT

docker build -q -t hearth-clienttest:local scripts/clients >/dev/null
docker run -d --name "$pg" -e POSTGRES_PASSWORD="$pass" -e POSTGRES_DB=hearth -p 127.0.0.1::5432 --tmpfs /var/lib/postgresql postgres:18.6-alpine >/dev/null
docker run -d --name "$kv" -p 127.0.0.1::6379 valkey/valkey:9.1.2-alpine >/dev/null
pgport=$(docker port "$pg" 5432/tcp | head -1 | sed 's/.*://')
kvport=$(docker port "$kv" 6379/tcp | head -1 | sed 's/.*://')
until docker exec "$pg" pg_isready -U postgres -d hearth >/dev/null 2>&1; do sleep 0.3; done
until docker exec "$kv" valkey-cli ping 2>/dev/null | grep -q PONG; do sleep 0.2; done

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
until curl -fsS "http://127.0.0.1:$port/readyz" >/dev/null 2>&1; do sleep 0.3; done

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
# The client sends a file in chunks only when it is bigger than its chunk
# size (100 MB by default in 3.16): 10 MB here, so the 60 MB file goes as
# six chunks through Nextcloud's chunked upload.
run() { docker run --rm --network host -e OWNCLOUD_CHUNK_SIZE=10000000 -v "$work":/w hearth-clienttest:local "$@"; }

if [ -z "${SKIP_LITMUS:-}" ]; then
  echo "== litmus"
  start=$(date +%s)
  run litmus "http://localhost:$port/remote.php/dav/files/dan/" dan "$apppw" 2>&1 | tee "$work/litmus.log" | grep -E "^-> running|summary|FAIL|WARNING" || true
  echo "litmus took $(( $(date +%s) - start ))s"
fi

echo "== nextcloudcmd"
sync() { # sync <local dir in /w>; NC_DEBUG=1 keeps the client's debug log
  local quiet=--silent
  [ -n "${NC_DEBUG:-}" ] && quiet=--logdebug
  run nextcloudcmd --non-interactive "$quiet" -u dan -p "$apppw" --path /Sync "/w/$1" "http://localhost:$port" >> "$work/sync-$1.log" 2>&1 \
    || { echo "nextcloudcmd failed for $1:"; tail -20 "$work/sync-$1.log"; exit 1; }
}
sums() { (cd "$work/$1" && find . -type f ! -name '.sync_*' ! -name '.nextcloudsync.log' ! -name '*.db*' -print0 | sort -z | xargs -0 sha256sum); }
mkdir -p "$work/a/Deep/Er/Est" "$work/a/Ünïcödé dir" "$work/b"
curl -fsS -u "dan:$apppw" -X MKCOL "http://localhost:$port/remote.php/dav/files/dan/Sync" >/dev/null
head -c 62914560 /dev/urandom > "$work/a/big-60MB.bin"
for i in $(seq 1 40); do head -c $((RANDOM * 7)) /dev/urandom > "$work/a/Deep/file-$i.dat"; done
echo "hello" > "$work/a/Deep/Er/Est/leaf.txt"
echo "ünïcödé" > "$work/a/Ünïcödé dir/naïve café 🍰.txt"
files=$(find "$work/a" -type f | wc -l); bytes=$(du -sb "$work/a" | cut -f1)
t0=$(date +%s.%N); sync a; t1=$(date +%s.%N)
echo "up: $files files, $bytes bytes in $(printf '%.1f' "$(echo "$t1 - $t0" | bc -l 2>/dev/null || python3 -c "print($t1-$t0)")")s"
t0=$(date +%s.%N); sync b; t1=$(date +%s.%N)
echo "down: $(python3 -c "print(round($t1-$t0,1))")s"
diff <(sums a) <(sums b) && echo "up and down: identical ($files files)"
# Changes on both sides, a rename and a delete.
echo "changed on a" > "$work/a/Deep/Er/Est/leaf.txt"
echo "new on b" > "$work/b/from-b.txt"
mv "$work/a/Deep/file-1.dat" "$work/a/Deep/file-1-renamed.dat"
rm "$work/a/Deep/file-2.dat"
sync a; sync b; sync a
diff <(sums a) <(sums b) && echo "both ways, rename, delete: identical ($(find "$work/a" -type f | wc -l) files)"
test ! -e "$work/b/Deep/file-2.dat" && test -e "$work/b/Deep/file-1-renamed.dat" && test -e "$work/a/from-b.txt" && echo "rename and delete arrived"
echo "chunked upload requests: $(grep -c '"path":"/remote.php/dav/uploads/' "$work/hearth.log" || true)"
if [ -n "${NC_DEBUG:-}" ]; then
  grep -E "OCC::PropagateUpload[A-Za-z]*|big-60MB.bin.*(PUT|MOVE|MKCOL)" "$work/sync-a.log" | head -30 || true
fi
if [ -n "${SHOW_CALLS:-}" ]; then
  grep -o '"method":"[A-Za-z]*","path":"[^"]*","route":"[^"]*","status":[0-9]*' "$work/hearth.log" | grep -v litmus | sed -E 's#/Sync/.*#/Sync/...#; s#uploads/dan/[^"]*#uploads/dan/...#' | sort | uniq -c | sort -rn | head -25
fi
echo "server errors and warnings: $(grep -cE '"level":"(ERROR|WARN)"' "$work/hearth.log" || true)"
