#!/usr/bin/env bash
# Two builds of Hearth side by side, for measuring a change's cost in speed
# on the same machine at the same time with the same data
# (docs/performance.md; the browser side is web/bench/builds.spec.ts).
#
#   scripts/bench/builds.sh up A B   build revision A and B (a commit, or "."
#                                    for this checkout as it is), start both,
#                                    give each the same account and folders;
#                                    prints the settings for the spec
#   scripts/bench/builds.sh down     stop both and remove everything
#
# Each build runs from its own git worktree on its own port, with its own
# database in one throwaway Postgres and its own Valkey database; nothing
# here touches a live service. The data: the account "bench" with folders
# Big200 and Big5000 (small text files, as web/e2e/files.spec.ts makes).
# Builds go through /usr/local/bin/loadwait.
set -euo pipefail
cd "$(dirname "$0")/../.."
repo=$PWD
export GOTOOLCHAIN=auto
work=${BENCH_BUILDS_DIR:-/srv/hearth-bench/builds}
pg=hearth-bench-builds-pg kv=hearth-bench-builds-kv

down() {
  local pid
  for side in a b; do
    pid=$(cat "$work/$side.pid" 2>/dev/null) || continue
    # Only while the number is still this build's server: after a restart
    # of the machine it can be anybody's.
    [ "/proc/$pid/exe" -ef "$work/$side/hearth" ] && kill -TERM "$pid" || true
  done
  sleep 1
  docker rm -f $pg $kv >/dev/null 2>&1 || true
  for side in a b; do
    [ -d "$work/$side/src" ] && git -C "$repo" worktree remove --force "$work/$side/src" 2>/dev/null || true
  done
  git -C "$repo" worktree prune
  rm -rf "$work"
}

# build REV DIR: the web app and the binary of REV into DIR/hearth.
build() {
  local rev=$1 dir=$2 src
  mkdir -p "$dir"
  if [ "$rev" = . ]; then
    src=$repo
  else
    src=$dir/src
    git -C "$repo" worktree add --detach "$src" "$rev" >/dev/null
    (cd "$src/web" && loadwait npm ci --no-audit --no-fund >/dev/null)
  fi
  (cd "$src/web" && mkdir -p ../internal/web/dist && loadwait npm run build >/dev/null)
  (cd "$src" && loadwait go build -o "$dir/hearth" ./cmd/hearth)
}

case "${1:-}" in
down) down; exit 0 ;;
up) [ $# -eq 3 ] || { echo "usage: $0 up REV_A REV_B"; exit 2; } ;;
*) echo "usage: $0 up REV_A REV_B | down"; exit 2 ;;
esac
down
mkdir -p "$work"
build "$2" "$work/a"
build "$3" "$work/b"

pass=$(head -c 18 /dev/urandom | base64 | tr -d '/+=')
docker run -d --name $pg -e POSTGRES_PASSWORD="$pass" -p 127.0.0.1::5432 --tmpfs /var/lib/postgresql postgres:18.6-alpine >/dev/null
docker run -d --name $kv -p 127.0.0.1::6379 valkey/valkey:9.1.2-alpine >/dev/null
port() { docker port "$1" "$2/tcp" | head -1 | sed 's/.*://'; }
pgport=$(port $pg 5432) kvport=$(port $kv 6379)
until docker exec $pg pg_isready -U postgres >/dev/null 2>&1; do sleep 0.3; done
for side in a b; do docker exec $pg createdb -U postgres "hearth_$side"; done

benchpw=$(head -c 18 /dev/urandom | base64 | tr -d '/+=')
(umask 077; printf '%s' "$benchpw" > "$work/password")
n=0
for side in a b; do
  n=$((n + 1))
  d=$work/$side
  head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n' > "$d/master.key"
  hp=$((18950 + n))
  env="PUBLIC_URL=http://localhost:$hp LISTEN=127.0.0.1:$hp DATABASE_URL=postgres://postgres:$pass@127.0.0.1:$pgport/hearth_$side?sslmode=disable"
  env="$env VALKEY_URL=redis://127.0.0.1:$kvport/$n MASTER_KEY_FILE=$d/master.key STORAGE=local STORAGE_DIR=$d/files SYNC_LINEAGE_DIR=$d/lineage LOG_LEVEL=warn"
  env="$env SIGNIN_FAILURES_PER_IP=10000"
  printf '%s\n' "$env" > "$d/env"
  env $env "$d/hearth" migrate >/dev/null 2>&1 || true
  uid=$(printf '%s\n' "$benchpw" | env $env "$d/hearth" user create --username bench --display-name Bench | sed -n 's/.*(id \([0-9]*\),.*/\1/p')
  # The same folders in both, written straight into the store; Hearth
  # takes them in when the folder is first listed (the warm-up below).
  for count in 200 5000; do
    f=$d/files/users/$uid/files/Big$count
    mkdir -p "$f"
    for ((i = 0; i < count; i++)); do
      printf -v name 'file %04d.txt' "$i"
      head -c $((i % 50)) /dev/zero | tr '\0' x > "$f/$name"
    done
  done
  (env $env "$d/hearth" serve > "$d/log" 2>&1 & echo $! > "$d.pid")
  until curl -fsS "http://localhost:$hp/healthz" >/dev/null 2>&1; do sleep 0.3; done
  # Warm-up: sign in and list each folder once, so both builds start from
  # a filled cache.
  jar=$d/jar
  csrf=$(curl -fsS -c "$jar" -H "Origin: http://localhost:$hp" -H 'Content-Type: application/json' \
    --data-binary @<(printf '{"login":"bench","password":"%s"}' "$benchpw") "http://localhost:$hp/api/v1/auth/signin" | sed 's/.*"csrf":"\([^"]*\)".*/\1/')
  for count in 200 5000; do
    curl -fsS -b "$jar" -H "X-CSRF-Token: $csrf" "http://localhost:$hp/api/v1/files/list?path=%2FBig$count" >/dev/null
  done
  rm -f "$jar"
done
echo "export BENCH_A=http://localhost:18951 BENCH_B=http://localhost:18952 BENCH_USER=bench BENCH_PASS_FILE=$work/password"
