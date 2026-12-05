#!/usr/bin/env bash
# A throwaway reference server (scripts/lib/reference-server.sh) for the
# speed benchmarks (scripts/bench/README.md), set up as a production one
# is: Postgres, Valkey for locking and cache, APCu, the cron. It gets the
# same folders Hearth gets (BENCH_DATA), as the user "bench".
#
#   scripts/bench/reference-server.sh up      start it, load the data; prints its URL
#   scripts/bench/reference-server.sh down    remove everything
#
# BENCH_REF_APPS: apps to install as well ("calendar contacts").
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=../lib/reference-server.sh
. "$here/../lib/reference-server.sh"
# BENCH_REF_NAME: another name, so two benchmarks can run side by side.
name=${BENCH_REF_NAME:-hearth-bench-ref}
net=$name-net
data=${BENCH_DATA:-/srv/hearth-bench/data}
port=${BENCH_REF_PORT:-18940}
pass_file=${BENCH_PASS_FILE:-/srv/hearth-bench/password}
case "${1:-}" in
down)
  docker rm -f $name $name-db $name-redis >/dev/null 2>&1 || true
  docker network rm $net >/dev/null 2>&1 || true
  exit 0 ;;
up) ;;
*) echo "usage: $0 up|down"; exit 2 ;;
esac
[ -f "$pass_file" ] || (umask 077; head -c 18 /dev/urandom | base64 | tr -d '/+=' > "$pass_file")
pass=$(cat "$pass_file")
docker network create $net >/dev/null 2>&1 || true
docker run -d --name $name-db --network $net -e POSTGRES_PASSWORD="$pass" -e POSTGRES_DB=refserver -e POSTGRES_USER=refserver \
  postgres:17-alpine >/dev/null
docker run -d --name $name-redis --network $net valkey/valkey:9.1.2-alpine >/dev/null
until docker exec $name-db pg_isready -U refserver >/dev/null 2>&1; do sleep 1; done
ref_admin admin "$pass" "localhost 127.0.0.1"
docker run -d --name $name --network $net -p 127.0.0.1:$port:80 \
  -e POSTGRES_HOST=$name-db -e POSTGRES_DB=refserver -e POSTGRES_USER=refserver -e POSTGRES_PASSWORD="$pass" \
  "${REF_ARGS[@]}" -e REDIS_HOST=$name-redis -e PHP_MEMORY_LIMIT=1G \
  "$REF_IMAGE" >/dev/null
until ref_occ $name status 2>/dev/null | grep -q "installed: true"; do sleep 3; done
occ() { ref_occ $name "$@"; }
occ config:system:set memcache.local --value '\OC\Memcache\APCu' >/dev/null
occ config:system:set memcache.distributed --value '\OC\Memcache\Redis' >/dev/null
occ config:system:set memcache.locking --value '\OC\Memcache\Redis' >/dev/null
occ background:cron >/dev/null
# The same test user as Hearth's run, with the same folders.
OC_PASS="$pass" docker exec -e OC_PASS -u www-data $name php occ user:add --password-from-env --display-name Bench bench >/dev/null 2>&1 || true
docker exec $name mkdir -p /var/www/html/data/bench/files
docker cp "$data/." $name:/var/www/html/data/bench/files/
docker exec $name chown -R www-data:www-data /var/www/html/data/bench
occ files:scan bench >/dev/null
for a in ${BENCH_REF_APPS:-}; do occ app:install "$a" >/dev/null 2>&1 || occ app:enable "$a" >/dev/null; done
# Previews are made on first view here (pre-generating them is an app), so
# the benchmark opens each folder once before measuring.
echo "http://localhost:$port"
