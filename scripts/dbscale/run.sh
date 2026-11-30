#!/usr/bin/env bash
# Measure Hearth's hot queries on a test database filled by fill.sql
# (docs/performance.md, "The database at scale").
#
#   scripts/dbscale/run.sh CONTAINER fill          fill.sql into it (once)
#   scripts/dbscale/run.sh CONTAINER [SECONDS] [CLIENTS] [QUERY...]
#                                                  each query in bench/
#                                                  for SECONDS (default 10)
#                                                  with CLIENTS at once
#                                                  (default 1); prints
#                                                  p50, p95, p99 in ms and
#                                                  transactions a second
#   scripts/dbscale/run.sh CONTAINER explain QUERY EXPLAIN (ANALYZE,
#                                                  BUFFERS) of one query
#
# CONTAINER is a Postgres container with the database hearth and the role
# hearth. pgbench runs inside it (its own binary, no network between), and
# each query is one pgbench script: \set lines pick parameters, the
# statements are the app's own SQL with them filled in. A live container
# is refused: these runs read a lot and the fill writes. DBSCALE_BENCH
# names another folder of scripts (an absolute path), to compare a
# query's old form with its new one.
set -euo pipefail
cd "$(dirname "$0")"
bench=${DBSCALE_BENCH:-$PWD/bench}
c=${1:?container}
shift
case "$c" in hearth-postgres | *live*) echo "refusing $c: test containers only" >&2; exit 1 ;; esac
psql() { docker exec -i "$c" psql -U hearth -d hearth -X -q "$@"; }

if [ "${1:-}" = fill ]; then
  psql < fill.sql
  exit
fi
docker exec "$c" rm -rf /tmp/dbscale
docker cp "$bench" "$c":/tmp/dbscale >/dev/null
if [ "${1:-}" = explain ]; then
  q=${2:?query}
  # The script's \set lines become fixed values (their lower bound), so
  # the statements run as plain SQL.
  docker exec "$c" sh -c "sed -E -e 's/^\\\\set ([a-z]+) random\\(([0-9]+), [0-9]+\\)/\\\\set \\1 \\2/' \
    -e '/^[A-Z(]/,/;\$/ s/^(SELECT|WITH)/EXPLAIN (ANALYZE, BUFFERS, COSTS OFF) \\1/' /tmp/dbscale/$q.sql |
    psql -U hearth -d hearth -X -q -v ON_ERROR_STOP=1"
  exit
fi

secs=${1:-10} clients=${2:-1}
shift $(( $# >= 2 ? 2 : $# ))
queries=("$@")
[ ${#queries[@]} -gt 0 ] || queries=($(cd "$bench" && ls *.sql | sed 's/\.sql$//'))
printf '%-20s %8s %8s %8s %8s\n' query p50_ms p95_ms p99_ms tps
for q in "${queries[@]}"; do
  docker exec "$c" sh -c "cd /tmp/dbscale && rm -f log.* && pgbench -U hearth -d hearth -n -M prepared -f $q.sql -c $clients -j $clients -T $secs -l --log-prefix=log >/dev/null 2>&1 &&
    cat log.* | awk '{print \$3}' | sort -n | awk -v s=$secs '{a[NR]=\$1} END {printf \"%8.2f %8.2f %8.2f %8.0f\n\", a[int(NR*0.5)+1]/1000, a[int(NR*0.95)+1]/1000, a[int(NR*0.99)+1]/1000, NR/s}'" |
    xargs printf "%-20s %8s %8s %8s %8s\n" "$q"
done
