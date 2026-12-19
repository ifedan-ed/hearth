#!/usr/bin/env bash
# Run the calendar scheduling and mail tests against a real mail catcher:
# a throwaway mailpit (pinned) next to the Postgres, Valkey and MinIO that
# scripts/test.sh starts. Invitations, updates, cancellations and replies
# go out over SMTP and are read back and parsed as a mail client would.
# Everything is removed afterwards.
#
#   scripts/test-scheduling.sh             the mail-catcher tests
#   scripts/test-scheduling.sh -run Round  anything `go test` takes
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
cd "$(dirname "$0")/.."
mp=hearth-test-mailpit-sched-$$
trap 'docker rm -f "$mp" >/dev/null 2>&1 || true' EXIT
docker run -d --name "$mp" -p 127.0.0.1::1025 -p 127.0.0.1::8025 \
  axllent/mailpit:v1.21@sha256:81370195cd4a0eab9604d17c2617a7525b0486f9365555253b6c5376c6350f1a >/dev/null
port() { docker port "$mp" "$1/tcp" | head -1 | sed 's/.*://'; }
smtpport=$(port 1025) apiport=$(port 8025)
for attempt in {1..100}; do
  if curl -fsS --max-time 1 "http://127.0.0.1:$apiport/api/v1/info" >/dev/null 2>&1; then break; fi
  if (( attempt == 100 )); then echo "Mailpit failed to start" >&2; exit 1; fi
  sleep 0.3
done
export TEST_MAILPIT_SMTP="localhost:$smtpport" TEST_MAILPIT_API="http://127.0.0.1:$apiport"
args=("$@")
[ ${#args[@]} -eq 0 ] && args=(-run 'Mailpit')
# Mailpit is these tests' mail server; the JMAP one scripts/test.sh
# would start (and its image) is not used here.
NO_MAIL_SERVER=1 scripts/test.sh "${args[@]}"
