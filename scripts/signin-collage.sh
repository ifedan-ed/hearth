#!/usr/bin/env bash
# Makes the sign-in page's collage again from the app as it is now
# (web/src/screens/signin/collage; web/scripts/signin-collage/make.mjs
# says what is in it): throwaway Postgres, Valkey and test mail server, a
# Hearth built from this checkout with an empty database, the invented
# sample account, the pictures, then everything removed. Never a real
# instance or a real account.
#
#   scripts/signin-collage.sh            make the pictures and the manifest
#   scripts/gh-test.sh --collage         the same on GitHub's runner
#
# Run it when web/src/screens/signin/collage.node.test.ts fails (the
# app's look changed), look at the result, and commit it with the change.
# Needs Docker, Go, Node with the web app's packages, ImageMagick,
# avifenc and cwebp. The web app must be built (npm run build in web/).
set -euo pipefail
cd "$(dirname "$0")/.."
port=${E2E_PORT:-18930}
export E2E_PORT=$port E2E_ADMIN_PASSWORD="collage-$(head -c 12 /dev/urandom | od -An -tx1 | tr -d ' \n')"
env=$(scripts/test.sh --keep)
eval "$env"
remove=$(printf '%s\n' "$env" | sed -n 's/^# remove with: //p')
server=
cleanup() {
  # Under set -e a failing last command of an && list ends the trap: the
  # server's wait answers 143 (it was stopped with TERM), which made every
  # run exit 143 and skipped removing the services. Hence the if and || true.
  if [ -n "$server" ] && kill -TERM "$server" 2>/dev/null; then wait "$server" 2>/dev/null || true; fi
  bash -c "$remove" >/dev/null 2>&1 || true
}
trap cleanup EXIT
scripts/e2e-server.sh &
server=$!
until curl -fsS "http://localhost:$port/healthz" >/dev/null 2>&1; do
  kill -0 "$server" 2>/dev/null || { echo "the test server did not start" >&2; exit 1; }
  sleep 0.5
done
(cd web && COLLAGE_URL="http://localhost:$port" node scripts/signin-collage/make.mjs)
