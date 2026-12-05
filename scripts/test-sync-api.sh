#!/usr/bin/env bash
# The sync API's conformance check (docs/sync-api.md): scripts/syncconform
# drives the contract end to end as a client would and prints one line per
# check, naming the contract's section. The sync engine's simulated server
# is held to the same checks.
#
#   scripts/test-sync-api.sh
#       against a throwaway Hearth built from this checkout, on throwaway
#       Postgres, Valkey and MinIO (scripts/test.sh --keep), with an
#       account made for the run; includes cursor expiry by a new epoch.
#   scripts/test-sync-api.sh --url URL --user NAME --password-file FILE
#           [--sharer NAME --sharer-password-file FILE]
#       against a running Hearth, with a temporary account made for the
#       run (it creates and deletes files, devices and an app password
#       there), and a second one to share a folder with it. No epoch is
#       changed.
#
# Exit status 0 when every check passed.
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
cd "$(dirname "$0")/.."
export GOTOOLCHAIN=auto

if [ "${1:-}" = --url ]; then
  exec go run ./scripts/syncconform "$@"
fi

# The throwaway server's folder lives in this checkout (not /tmp, which is
# memory on Maintainer's server); removed at the end with the containers.
work=$PWD/.work/syncconform.$$
mkdir -p "$work"
stop=
cleanup() {
  [ -n "${pid:-}" ] && kill "$pid" 2>/dev/null && wait "$pid" 2>/dev/null
  [ -n "$stop" ] && eval "$stop" >/dev/null 2>&1
  rm -rf "$work"
}
trap cleanup EXIT
env=$(NO_MAIL_SERVER=1 scripts/test.sh --keep)
eval "$(printf '%s\n' "$env" | grep '^export')"
stop=$(printf '%s\n' "$env" | sed -n 's/^# remove with: //p')
# A free port the kernel picks unless given: fixed ones landed on
# helpers' test servers.
port=${SYNC_TEST_PORT:-$(python3 -I -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])')}
go build -o "$work/hearth" ./cmd/hearth
head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n' > "$work/master.key"
go run ./scripts/resetdb "$TEST_DATABASE_URL" "$TEST_VALKEY_URL"
export PUBLIC_URL="http://localhost:$port" LISTEN="127.0.0.1:$port" DATABASE_URL="$TEST_DATABASE_URL" VALKEY_URL="$TEST_VALKEY_URL"
export MASTER_KEY_FILE="$work/master.key" STORAGE=local STORAGE_DIR="$work/files" SYNC_LINEAGE_DIR="$work/lineage" LOG_LEVEL=warn
"$work/hearth" serve > "$work/server.log" 2>&1 &
pid=$!
until curl -fsS "http://localhost:$port/healthz" >/dev/null 2>&1; do
  kill -0 "$pid" 2>/dev/null || { cat "$work/server.log"; exit 1; }
  sleep 0.2
done
head -c 18 /dev/urandom | base64 | tr -d '/+=' > "$work/password"
"$work/hearth" user create --username syncconform --display-name "Sync Conformance" < "$work/password" >/dev/null
# A second account shares a folder with the first (a mount on another
# storage: 8.1, changelog (m)).
"$work/hearth" user create --username syncconform2 --display-name "Sync Conformance Sharer" < "$work/password" >/dev/null
go run ./scripts/syncconform --url "http://localhost:$port" --user syncconform --password-file "$work/password" \
  --sharer syncconform2 --sharer-password-file "$work/password" \
  --epoch-cmd "'$work/hearth' sync new-epoch"
