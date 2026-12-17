#!/usr/bin/env bash
# Real CalDAV and CardDAV clients against a throwaway Hearth built from this
# checkout: python caldav, vdirsyncer two-way sync, and DAVx5's and
# Thunderbird's request sequences (scripts/dav-clients/clients.py says what
# each proves). Everything it starts is removed at the end.
#
#   scripts/test-dav-clients.sh
#
# DAV_PORT is the Hearth port (a free one the kernel picks unless given;
# fixed ones landed on helpers' test servers). Needs TEST_DATABASE_URL and
# TEST_VALKEY_URL (scripts/test.sh --keep) or starts its own.
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
cd "$(dirname "$0")/.."
port=${DAV_PORT:-$(python3 -I -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])')}
# Scratch on disk in the checkout, never /tmp (kept in memory here; AGENTS.md).
mkdir -p .work/scratch
work=$(mktemp -d "$PWD/.work/scratch/dav-clients.XXXXXX")
started=""
server_pid=""
cleanup() {
  [ -n "$server_pid" ] && kill "$server_pid" 2>/dev/null && wait "$server_pid" 2>/dev/null
  [ -n "$started" ] && docker rm -f $started >/dev/null 2>&1
  rm -rf "$work"
}
trap cleanup EXIT

if [ -z "${TEST_DATABASE_URL:-}" ]; then
  # No mail server: the clients sync calendars and contacts only.
  NO_MAIL_SERVER=1 scripts/test.sh --keep > "$work/env"
  # shellcheck disable=SC1090
  source <(grep '^export' "$work/env")
  started=$(sed -n 's/.*docker rm -f //p' "$work/env")
fi

# The server refuses to start without the web app inside it.
[ -f internal/web/dist/index.html ] || { echo "build the web app first: cd web && npm run build"; exit 1; }
docker build -q -t hearth-davclients:local scripts/dav-clients >/dev/null

head -c 18 /dev/urandom | base64 | tr -d '/+=' > "$work/admin"
chmod 600 "$work/admin"
E2E_PORT=$port E2E_ADMIN_PASSWORD=$(cat "$work/admin") scripts/e2e-server.sh > "$work/server.log" 2>&1 &
server_pid=$!
up=false
for _ in $(seq 1 600); do
  curl -fsS "http://127.0.0.1:$port/healthz" >/dev/null 2>&1 && { up=true; break; }
  kill -0 "$server_pid" 2>/dev/null || break
  sleep 1
done
if ! $up; then echo "the test Hearth did not start:"; tail -20 "$work/server.log"; exit 1; fi
python3 scripts/dav-clients/setup_hearth.py "http://localhost:$port" "$work/admin" "$work/hearth.json"

docker run --rm --network host -v "$PWD/scripts/dav-clients:/s:ro" -v "$work:/run/w" \
  hearth-davclients:local python -u /s/clients.py "http://localhost:$port" /run/w/hearth.json
