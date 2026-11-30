#!/usr/bin/env bash
# Measure that background text recognition never slows the app
# (docs/performance.md, "Text recognition in the background"): one test
# server (scripts/e2e-server.sh, with the PDF engine and the stand-in
# model), the speed specs run on it twice, first idle, then while the
# "ocr" lane reads a backlog of scans made by web/e2e/backlog-ocr.spec.ts.
# The budgets are the specs' own; the figures of both runs are printed.
#
#   E2E_PORT=18966 scripts/ocr-speed.sh [backlog scans, default 30] [specs...]
#
# Needs the test services (`E2E_PORT=... scripts/test.sh --keep`, its
# exports in the environment), pdf/bin (scripts/build-pdf-engine.sh) and
# the built web app. Heavy: run through /usr/local/bin/loadwait.
set -euo pipefail
cd "$(dirname "$0")/.."
: "${E2E_PORT:?the port of this run}" "${TEST_DATABASE_URL:?}"
n=${1:-30}
shift || true
specs=("$@")
# Playwright's file filters are patterns: anchored, or speed.spec.ts
# would take every *-speed spec too.
[ ${#specs[@]} -gt 0 ] || specs=('e2e/(copilot-speed|speed|files)\.spec\.ts$')
out=$PWD/.work/ocr-speed
mkdir -p "$out"
export E2E_ADMIN_PASSWORD="e2e-admin-$RANDOM$RANDOM" E2E_COPILOT_STANDIN=1
# The worst case: the lane never pauses for the machine's load here, so
# recognition runs through both measurements' second half whatever else
# the shared server is doing (only the idle priority keeps it out of
# the way).
export JOBS_PAUSE_CPU_PERCENT=100 JOBS_PAUSE_MEMORY_PERCENT=100
E2E_STANDIN_PORT=$(node -e "const s=require('net').createServer().listen(0,'127.0.0.1',()=>{console.log(s.address().port);s.close()})")
export E2E_STANDIN_PORT
scripts/e2e-server.sh > "$out/server.log" 2>&1 &
server=$!
trap 'kill "$server" 2>/dev/null; wait "$server" 2>/dev/null; true' EXIT
until curl -fsS "http://localhost:$E2E_PORT/healthz" >/dev/null 2>&1; do
  kill -0 "$server" 2>/dev/null || { echo "the test server stopped:"; tail -20 "$out/server.log"; exit 1; }
  sleep 1
done
cd web
export E2E_BASE_URL="http://localhost:$E2E_PORT"
run() { npx playwright test "${specs[@]}" --project=desktop --workers=1 2>&1 | tee "$out/$1.log" | grep -E '✓|✘|ms|passed|failed' || true; }
echo "== idle"
run ocr-speed-idle
echo "== making a backlog of $n scans"
E2E_OCR_BACKLOG=$n npx playwright test "e2e/backlog-ocr\.spec\.ts$" --project=desktop --workers=1 2>&1 | tail -3
left() {
  curl -fsS -c "$out/jar" -H "Origin: $E2E_BASE_URL" -H 'Content-Type: application/json' \
    -d "{\"login\":\"admin\",\"password\":\"$E2E_ADMIN_PASSWORD\"}" "$E2E_BASE_URL/api/v1/auth/signin" >/dev/null
  curl -fsS -b "$out/jar" "$E2E_BASE_URL/api/v1/admin/index" | node -e 'let d="";process.stdin.on("data",c=>d+=c).on("end",()=>{const s=JSON.parse(d);console.log(`to recognise ${s.toRecognise}, pages read ${s.pagesRead}, recognised ${s.recognised}, paused: ${s.ocrHeld||"no"}`)})'
}
left
echo "== while recognising"
run ocr-speed-busy
left
