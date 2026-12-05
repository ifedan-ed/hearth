#!/usr/bin/env bash
# Run the preview, virus-scan and mail tests against real services: a
# throwaway clamd (ClamAV, which downloads its signatures on start, a few
# minutes the first time) and a mailpit mail catcher offering STARTTLS with
# a certificate made here. Both are removed afterwards. Video previews need
# ffmpeg on the host; without it those tests skip with a message.
#
#   scripts/test-media.sh            everything in internal/{preview,scan,mail,config}
#   scripts/test-media.sh -run Scan  anything `go test` takes
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
cd "$(dirname "$0")/.."
export GOTOOLCHAIN=auto

id=$$
clam=hearth-test-clamd-$id mp=hearth-test-mailpit-$id
# Scratch on disk in the checkout, never /tmp (kept in memory here; AGENTS.md).
mkdir -p .work/scratch
work=$(mktemp -d "$PWD/.work/scratch/media.XXXXXX")
cleanup() { docker rm -f "$clam" "$mp" >/dev/null 2>&1 || true; rm -rf "$work"; }
trap cleanup EXIT

openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 1 -subj /CN=localhost \
  -addext subjectAltName=DNS:localhost -keyout "$work/key.pem" -out "$work/cert.pem" 2>/dev/null
chmod 644 "$work"/*.pem

# Set as deploy/docker-compose.yml sets it where the tests depend on it
# (clamd's limits said, not answered "OK").
docker run -d --name "$clam" -p 127.0.0.1::3310 -e CLAMD_CONF_AlertExceedsMax=yes -e CLAMD_CONF_HeuristicScanPrecedence=no \
  clamav/clamav:1.4@sha256:ac15046e610610347c459afabea6683a52cd041c7a10adf5f050ebb05525d62d >/dev/null
docker run -d --name "$mp" -p 127.0.0.1::1025 -p 127.0.0.1::8025 -v "$work:/certs:ro" \
  axllent/mailpit:v1.21@sha256:81370195cd4a0eab9604d17c2617a7525b0486f9365555253b6c5376c6350f1a \
  --smtp-tls-cert /certs/cert.pem --smtp-tls-key /certs/key.pem >/dev/null
port() { docker port "$1" "$2/tcp" | head -1 | sed 's/.*://'; }
clamport=$(port "$clam" 3310) smtpport=$(port "$mp" 1025) apiport=$(port "$mp" 8025)

until curl -fsS "http://127.0.0.1:$apiport/api/v1/info" >/dev/null 2>&1; do sleep 0.3; done
echo "waiting for clamd to load its signatures..."
for i in $(seq 1 300); do
  if printf 'zPING\0' | timeout 2 bash -c "exec 3<>/dev/tcp/127.0.0.1/$clamport; cat >&3; head -c 4 <&3" 2>/dev/null | grep -q PONG; then break; fi
  sleep 2
done

export TEST_CLAMAV_ADDRESS="127.0.0.1:$clamport"
export TEST_MAILPIT_SMTP="localhost:$smtpport" TEST_MAILPIT_API="http://127.0.0.1:$apiport" TEST_MAILPIT_CA="$work/cert.pem"
go vet ./internal/preview ./internal/scan ./internal/mail ./internal/config
go test -count=1 ./internal/preview ./internal/scan ./internal/mail ./internal/config "$@"
