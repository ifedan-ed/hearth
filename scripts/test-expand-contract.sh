#!/usr/bin/env bash
# The previous release must keep working on the schema this tree's
# migrations make (AGENTS.md, "Migrations: expand and contract";
# docs/migrations.md). Kubernetes' migration Job and any rolling deploy
# run the new migrations while the previous release's servers still
# serve; this proves those servers survive it.
#
#   scripts/test-expand-contract.sh --base-rev REV
#       the previous release is commit REV of this repository
#   scripts/test-expand-contract.sh --base-dir DIR
#       the previous release's source tree is DIR (a copy without .git:
#       a test machine's run, `the test runner go-test WORKTREE --expand-contract
#       --base-dir DIR`, with DIR inside the worktree and outside .work)
#
# Which commit is the previous release: for a branch, main's head (what is
# live, or about to be: each merge is deployed); for a push to main, the
# commit main was at before it. CI passes it (.github/workflows/tests.yml,
# .forgejo/workflows/ci.yml).
#
# Needs TEST_DATABASE_URL (a superuser of a throwaway Postgres: it makes
# and drops its own databases) and TEST_VALKEY_URL (emptied between runs);
# scripts/test.sh --expand-contract starts both.
#
# Steps, for the migrations this tree adds to the previous release's:
#   0. none added (and none changed or missing): say so and stop, passed.
#   1. lint: the destructive statements in them (expandcheck lint).
#   2. build the previous release's binary from its own source.
#   3. two databases: one migrated by that binary (its own schema), one by
#      this tree (the new schema, as `hearth migrate` makes it).
#   4. queries: every SQL statement the previous release's source sends,
#      described and planned on both; one that fails or changes shape on
#      the new schema fails the run.
#   5. start-and-smoke, twice, the same binary doing the same things: on
#      its own schema (the baseline), then on the new one. Sign-in, files
#      over WebDAV, shares and a public link, every parameterless GET of
#      its API, every timed job run once, database errors in its log. Any
#      difference for the worse fails the run.
# Every step runs even after an earlier one failed, so one run shows
# everything. A new migration that declares breaks-previous-release with
# its reason is a reviewed exception: the run prints what broke, names
# the declaration and passes.
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
cd "$(dirname "$0")/.."
export GOTOOLCHAIN=auto
: "${TEST_DATABASE_URL:?a throwaway Postgres superuser (scripts/test.sh --expand-contract starts one)}"
: "${TEST_VALKEY_URL:?a throwaway Valkey (scripts/test.sh --expand-contract starts one)}"

case "${1:-}" in
  --base-rev) rev=${2:?--base-rev needs a commit}; dir= ;;
  --base-dir) dir=${2:?--base-dir needs a folder}; rev= ;;
  *) echo "usage: $0 --base-rev REV | --base-dir DIR" >&2; exit 2 ;;
esac

# Scratch on disk in the checkout, never /tmp (memory on the build server).
mkdir -p .work/expand-contract
work=$(mktemp -d "$PWD/.work/expand-contract/run.XXXXXX")
export GOTMPDIR=$work/gotmp
mkdir -p "$GOTMPDIR"
pids=() dbs=()
cleanup() {
  for p in "${pids[@]}"; do kill "$p" 2>/dev/null || true; done
  wait 2>/dev/null || true
  for d in "${dbs[@]}"; do "$work/expandcheck" dropdb --admin "$TEST_DATABASE_URL" --name "$d" || true; done
  # The logs stay for a look after a failure; the rest goes.
  find "$work" -mindepth 1 -maxdepth 1 ! -name '*.log' ! -name '*.json' -exec rm -rf {} +
  echo "expand-contract: logs in $work"
}
trap cleanup EXIT

if [ -n "$rev" ]; then
  name=$(git rev-parse --short=12 "$rev^{commit}")
  mkdir -p "$work/base"
  git archive "$rev" | tar -x -C "$work/base"
  dir=$work/base
else
  [ -d "$dir/internal/db/migrations" ] || { echo "expand-contract: $dir has no internal/db/migrations" >&2; exit 2; }
  dir=$(cd "$dir" && pwd)
  name=$dir
fi

go build -o "$work/expandcheck" ./scripts/expandcheck
ec="$work/expandcheck"
migs=(--base "$dir/internal/db/migrations" --head internal/db/migrations)
mapfile -t new < <("$ec" new "${migs[@]}")
lint_out=$("$ec" lint "${migs[@]}") && lint_rc=0 || lint_rc=$?
[ "$lint_rc" -le 1 ] || exit "$lint_rc"
if [ ${#new[@]} -eq 0 ] && [ -z "$lint_out" ]; then
  echo "expand-contract: no migration added since the previous release ($name): nothing to check (skipped)"
  exit 0
fi
echo "expand-contract: previous release $name; ${#new[@]} new migration(s): ${new[*]:-none}"
fail=()

echo "== lint"
if [ -n "$lint_out" ]; then echo "$lint_out"; fi
[ "$lint_rc" = 0 ] || fail+=(lint)

echo "== the previous release's binary"
(cd "$dir" && go build -o "$work/hearth-old" ./cmd/hearth)
"$work/hearth-old" openapi > "$work/openapi.json"

echo "== its own schema and the new one"
tag=ec_$$
olddb=$("$ec" createdb --admin "$TEST_DATABASE_URL" --name "${tag}_old"); dbs+=("${tag}_old")
newdb=$("$ec" createdb --admin "$TEST_DATABASE_URL" --name "${tag}_new"); dbs+=("${tag}_new")
head -c 18 /dev/urandom | base64 | tr -d '/+=' > "$work/password"
# prepare RUN DATABASE_URL VALKEY_DB: the settings of one run of the
# previous release's binary (RUN.env): its database, its own Valkey
# database (the baseline's sessions and leases stay out of the
# candidate's way), a free port, its own folders and master key, and
# migrations left to the Job, as the Kubernetes chart runs it.
prepare() {
  local run=$1 db=$2 kvdb=$3 port
  port=$("$ec" freeport)
  mkdir -p "$work/$run/web"
  printf '<html data-theme="system"><head><link rel="icon" href="/favicon.svg" type="image/svg+xml" /><!--hearth:boot--></head></html>' > "$work/$run/web/index.html"
  head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n' > "$work/$run/master.key"
  cat > "$work/$run.env" <<ENV
export PUBLIC_URL=http://localhost:$port LISTEN=127.0.0.1:$port DATABASE_URL='$db' VALKEY_URL='${TEST_VALKEY_URL%/*}/$kvdb'
export MASTER_KEY_FILE='$work/$run/master.key' STORAGE=local STORAGE_DIR='$work/$run/files' SYNC_LINEAGE_DIR='$work/$run/lineage'
export WEB_DIR='$work/$run/web' LOG_LEVEL=info SIGNIN_FAILURES_PER_IP=10000 MIGRATE_ON_START=false
ENV
}
prepare baseline "$olddb" 14
prepare candidate "$newdb" 15
# old RUN ARGS...: the previous release's binary with RUN's settings.
old() { (source "$work/$1.env" && exec "$work/hearth-old" "${@:2}"); }
old baseline migrate
"$ec" migrate --db "$newdb"

echo "== queries"
"$ec" queries --old-src "$dir" --old-db "$olddb" --new-db "$newdb" || fail+=(queries)

echo "== start and smoke"
# smoke RUN: the previous release's binary with RUN's settings, two
# accounts made by its own command, then serving, driven by expandcheck
# smoke into RUN.json.
smoke() {
  local run=$1 pid rc=0
  (
    source "$work/$run.env"
    "$work/hearth-old" user create --username alice --admin < "$work/password" >/dev/null
    "$work/hearth-old" user create --username bob < "$work/password" >/dev/null
    exec "$work/hearth-old" serve
  ) > "$work/$run.log" 2>&1 &
  pid=$!; pids+=("$pid")
  local url db
  url=$(source "$work/$run.env" && echo "$PUBLIC_URL")
  db=$(source "$work/$run.env" && echo "$DATABASE_URL")
  for _ in $(seq 1 300); do
    curl -fsS "$url/readyz" >/dev/null 2>&1 && break
    kill -0 "$pid" 2>/dev/null || { echo "$run: the server stopped:"; tail -5 "$work/$run.log"; break; }
    sleep 0.2
  done
  "$ec" smoke --url "$url" --db "$db" --log "$work/$run.log" --openapi "$work/openapi.json" \
    --password-file "$work/password" --out "$work/$run.json" || rc=$?
  kill "$pid" 2>/dev/null; wait "$pid" 2>/dev/null || true
  return "$rc"
}
if smoke baseline && smoke candidate; then
  "$ec" compare --baseline "$work/baseline.json" --candidate "$work/candidate.json" || fail+=(smoke)
else
  echo "expand-contract: the smoke itself stopped (above)"
  fail+=(smoke)
fi

if [ ${#fail[@]} -eq 0 ]; then
  echo "expand-contract: passed: the previous release ($name) works on the new schema"
  exit 0
fi
declared=$("$ec" exceptions "${migs[@]}")
if [ -n "$declared" ]; then
  echo "expand-contract: failed (${fail[*]}), accepted by the declared exception(s) below; deploy this release with the previous one stopped first:"
  echo "$declared"
  exit 0
fi
echo "expand-contract: FAILED (${fail[*]}): the previous release ($name) breaks on the new schema; split the change into expand and contract (docs/migrations.md)"
exit 1
