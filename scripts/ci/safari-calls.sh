#!/usr/bin/env bash
# scripts/ci/safari-calls.sh - three people in one call with one of them
# on the Mac's own Safari (web/e2e-safari/group-call.spec.ts). On a Mac only: an encrypted call
# needs WebKit's encoded transforms, which WebKit's Linux build lacks.
# Expects web/node_modules, Playwright's chromium, and Go.
set -euo pipefail
cd "$(dirname "$0")/../.."
[ "$(uname)" = Darwin ] || { echo "safari-calls: needs a Mac" >&2; exit 2; }
mkdir -p .work/bin
# The live server's LiveKit version (the tag beside the image's pin), from
# its source: LiveKit publishes no binary for macOS.
tag=$(sed -n 's/^FROM livekit\/livekit-server:\(v[0-9.]*\)@.*/\1/p' deploy/livekit/Dockerfile)
if [ ! -x .work/bin/livekit-mac ]; then
  git clone -q --depth 1 --branch "${tag:?no version in deploy/livekit/Dockerfile}" https://github.com/livekit/livekit .work/livekit-src
  (cd .work/livekit-src && go build -o ../bin/livekit-mac ./cmd/server)
fi
# Media on the Mac's own network address, not loopback: until a page has
# the microphone, WebKit keeps its own addresses back and reaches only
# what its default route does, and the call connects before it asks.
ip=$(ipconfig getifaddr "$(route -n get default | awk '/interface:/ {print $2}')")
SAFARI_LIVEKIT_SECRET=$(openssl rand -hex 32)
export SAFARI_LIVEKIT_SECRET SAFARI_LIVEKIT_URL=ws://127.0.0.1:7890
# The deploy's codecs, as the browser tests' LiveKit has them.
codecs=$(grep '^  enabled_codecs: ' scripts/e2e-server.sh)
cat > .work/livekit-mac.yaml <<YAML
port: 7890
bind_addresses: ["127.0.0.1"]
rtc:
  tcp_port: 7891
  udp_port: 7892
  node_ip: $ip
  use_external_ip: false
keys:
  safari: $SAFARI_LIVEKIT_SECRET
room:
$codecs
logging:
  level: info
YAML
.work/bin/livekit-mac --config .work/livekit-mac.yaml > .work/livekit-mac.log 2>&1 &
lk=$!
sudo safaridriver --enable
safaridriver -p 4445 &
sd=$!
trap 'kill "$lk" "$sd" 2>/dev/null || true' EXIT
for url in http://127.0.0.1:7890/ http://127.0.0.1:4445/status; do
  for _ in $(seq 1 60); do curl -fsS "$url" >/dev/null 2>&1 && continue 2; sleep 0.5; done
  echo "safari-calls: $url does not answer" >&2; tail -20 .work/livekit-mac.log >&2; exit 2
done
cd web
npx vite build --config e2e-safari/vite.config.ts
npx playwright test --config e2e-safari/playwright.config.ts "$@" || {
  status=$?
  grep -iE 'warn|error|participant (joined|active)|track published' ../.work/livekit-mac.log | tail -60
  exit "$status"
}
