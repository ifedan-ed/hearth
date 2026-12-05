#!/usr/bin/env bash
# Real CalDAV and CardDAV clients against a throwaway Hearth built from this
# checkout (and, with --nextcloud, against a throwaway Nextcloud 31 for
# comparison): python caldav, vdirsyncer two-way sync, and DAVx5's and
# Thunderbird's request sequences (scripts/dav-clients/clients.py says what
# each proves). Everything it starts is removed at the end.
#
#   scripts/test-dav-clients.sh               Hearth only
#   scripts/test-dav-clients.sh --nextcloud   also Nextcloud 31
#
# DAV_PORT is the Hearth port (a free one the kernel picks unless given;
# fixed ones landed on helpers' test servers); BENCH_NC_PORT (18951) the
# Nextcloud one. Needs TEST_DATABASE_URL and TEST_VALKEY_URL (scripts/test.sh
# --keep) or starts its own.
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
cd "$(dirname "$0")/.."
port=${DAV_PORT:-$(python3 -I -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])')}
nc=false
# Its own Nextcloud, never the benchmark's (scripts/bench/nextcloud.sh).
ncname=hearth-davtest-nc
[ "${1:-}" = --nextcloud ] && nc=true
# Scratch on disk in the checkout, never /tmp (kept in memory here; AGENTS.md).
mkdir -p .work/scratch
work=$(mktemp -d "$PWD/.work/scratch/dav-clients.XXXXXX")
started=""
server_pid=""
cleanup() {
  [ -n "$server_pid" ] && kill "$server_pid" 2>/dev/null && wait "$server_pid" 2>/dev/null
  [ -n "$started" ] && docker rm -f $started >/dev/null 2>&1
  if $nc; then BENCH_NC_NAME=$ncname scripts/bench/nextcloud.sh down; fi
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

run_clients() { # base logins label
  docker run --rm --network host -v "$PWD/scripts/dav-clients:/s:ro" -v "$work:/run/w" \
    hearth-davclients:local python -u /s/clients.py "$1" "/run/w/$2" "$3"
}
status=0
run_clients "http://localhost:$port" hearth.json hearth | tee "$work/hearth.out" || status=1

if $nc; then
  mkdir -p "$work/ncdata"
  url=$(BENCH_NC_NAME=$ncname BENCH_DATA="$work/ncdata" BENCH_NC_PORT=${BENCH_NC_PORT:-18951} BENCH_PASS_FILE="$work/ncpass" scripts/bench/nextcloud.sh up | tail -1)
  python3 - "$work" <<'PY'
import json, os, secrets, subprocess, sys
work = sys.argv[1]
out = {}
for name in ("ada", "bob"):
    pw = secrets.token_urlsafe(18)
    env = dict(os.environ, OC_PASS=pw)
    subprocess.run(["docker", "exec", "-e", "OC_PASS", "-u", "www-data", "hearth-davtest-nc", "php", "occ", "user:add",
                    "--password-from-env", "--display-name", name.title(), name], env=env, check=True, capture_output=True)
    subprocess.run(["docker", "exec", "-u", "www-data", "hearth-davtest-nc", "php", "occ", "user:setting", name, "settings", "email",
                    name + "@example.org"], check=True, capture_output=True)
    out[name] = {"user": name, "password": pw, "email": name + "@example.org"}
fd = os.open(os.path.join(work, "nc.json"), os.O_WRONLY | os.O_CREAT, 0o600)
os.write(fd, json.dumps(out).encode())
os.close(fd)
PY
  run_clients "$url" nc.json nextcloud | tee "$work/nc.out" || true
fi
exit $status
