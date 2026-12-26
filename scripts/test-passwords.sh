#!/usr/bin/env bash
# Passwords' compatibility proof: Hearth's protocol code (the browser's
# own, web/src/screens/passwords/bw) and Bitwarden's official CLI on one
# vault, against a throwaway Vaultwarden (the image deploy/vaultwarden
# pins). Hearth makes the account and writes every kind of item, a
# folder, an attachment and an organisation's item; the CLI must show
# all of it as written. Then the CLI writes, and Hearth must read it: on
# an account of Bitwarden's first encryption, of its second, and one moved
# from the first to the second while Hearth has it open
# (web/src/screens/passwords/bw/compat.node.test.ts).
#
# The CLI accepts only https, so Vaultwarden serves TLS here with a
# certificate made for the run. Everything is removed afterwards.
#
#   scripts/test-passwords.sh
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
cd "$(dirname "$0")/.."
bwimage=hearth-test-bw:2026.11.2
vwimage=$(sed -n 's/^FROM //p' deploy/vaultwarden/Dockerfile)
name=hearth-test-vwbw-$$
mkdir -p .work
work=$(mktemp -d "$PWD/.work/passwords-test.XXXXXX")
cleanup() {
  docker rm -f "$name" >/dev/null 2>&1 || true
  rm -rf "$work"
}
trap cleanup EXIT

# The CLI's image (test only), built once from scripts/bw.
docker image inspect "$bwimage" >/dev/null 2>&1 || /usr/local/bin/loadwait docker build -q -t "$bwimage" scripts/bw >/dev/null

openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj /CN=localhost -addext "subjectAltName=DNS:localhost,IP:127.0.0.1" \
  -keyout "$work/key.pem" -out "$work/cert.pem" 2>/dev/null
chmod 644 "$work/key.pem" "$work/cert.pem"
token=$(head -c 32 /dev/urandom | base64 | tr -d '/+=')
# A free port, fixed before the start: Vaultwarden's DOMAIN must name it
# (attachments are fetched from the address it gives).
port=$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])')
docker run -d --name "$name" -p "127.0.0.1:$port:80" --tmpfs /data -v "$work:/ssl:ro" \
  -e ROCKET_TLS='{certs="/ssl/cert.pem",key="/ssl/key.pem"}' -e DOMAIN="https://localhost:$port" \
  -e ADMIN_TOKEN="$token" -e SIGNUPS_ALLOWED=false -e INVITATIONS_ALLOWED=false -e WEB_VAULT_ENABLED=false \
  -e LOGIN_RATELIMIT_MAX_BURST=1000 -e ADMIN_RATELIMIT_MAX_BURST=1000 "$vwimage" >/dev/null
until curl -fsS --cacert "$work/cert.pem" "https://localhost:$port/alive" >/dev/null 2>&1; do sleep 0.3; done

# What the browser gets from Rust: Argon2id, and the second encryption.
[ -f web/src/crypt/pkg/hearth_vault_wasm_bg.wasm ] || scripts/build-crypt.sh >/dev/null

cd web
NODE_EXTRA_CA_CERTS="$work/cert.pem" BW_TEST_VAULTWARDEN_URL="https://localhost:$port" BW_TEST_ADMIN_TOKEN="$token" \
  BW_TEST_IMAGE="$bwimage" BW_TEST_CA="$work/cert.pem" BW_TEST_DIR="$work" \
  /usr/local/bin/loadwait npx vitest run src/screens/passwords/bw/compat.node.test.ts
