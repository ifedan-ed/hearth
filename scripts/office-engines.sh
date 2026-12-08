#!/usr/bin/env bash
# A throwaway office engine for the browser tests (web/e2e/office.spec.ts):
# Hearth Office from the pinned image, on its own Docker network,
# published on 127.0.0.1 only and capped in memory. Never a live engine.
# Names and ports are this checkout's own: the container and network are
# named for E2E_PORT (hearth-e2e-office-<port>-ho), and the published
# port and the relay's port are free ports the kernel picks, so helpers
# on other E2E_PORTs never collide.
#
# Start it afresh before each test run: the engine keeps a document's
# editing cache under its file id, and every run's database counts its
# file ids from 1 again.
#
#   scripts/office-engines.sh up      start it; prints the settings for
#                                     scripts/e2e-server.sh (eval them)
#   scripts/office-engines.sh swap IMAGE   the same engine from another
#                                     image (an engine update)
#   scripts/office-engines.sh down    remove it, the network and the folder
#
# E2E_OFFICE_PLUGINS names a folder of add-ins (each a folder, as in
# hearth-office-plugins' sdkjs-plugins/content) mounted over the image's
# own, so a change to an add-in is tried without building an image.
#
# The themes folder Hearth writes replaces the image's whole themes folder
# (the engine lists that folder only, not folders inside it, and the
# image's own file there lists no theme).
#
# Only the test server's pages may frame the editor, as live
# (HEARTH_FRAME_ANCESTORS, deploy/docker-compose.yml): under both names a
# test may use for it.
#
# Hearth (the test server, on 127.0.0.1) is reached by the engine through
# scripts/tcprelay on the network's gateway address, which e2e-server.sh
# starts when E2E_OFFICE_RELAY is set.
set -euo pipefail
# E2E_OFFICE_NAME names the container and network (by default this
# E2E_PORT's own); E2E_OFFICE_ENGINE_PORT pins the engine's port on
# 127.0.0.1, which is otherwise a free port the kernel picks, so two
# helpers' engines never collide.
port=${E2E_PORT:-18930}
name=${E2E_OFFICE_NAME:-hearth-e2e-office-$port}
net=$name
image=${HEARTH_OFFICE_IMAGE:-ghcr.io/ifedan-ed/hearth-office@sha256:75b85e4c6a50eb33c15bbe40a7f0629b9175935e43e842362ad045be6282cda1}
dir=${E2E_OFFICE_DIR:?set E2E_OFFICE_DIR to a work folder}
# start IMAGE: runs the engine with the settings in args and waits until
# it answers on eport.
start() {
  docker run -d "${args[@]}" "$1" >/dev/null
  for _ in $(seq 120); do
    curl -sf http://127.0.0.1:$eport/healthcheck >/dev/null && break
    sleep 3
  done
  curl -sf http://127.0.0.1:$eport/healthcheck >/dev/null || { echo "Hearth Office did not start" >&2; exit 1; }
}
case "${1:-}" in
up)
  docker network inspect "$net" >/dev/null 2>&1 || docker network create "$net" >/dev/null
  gw=$(docker network inspect "$net" --format '{{(index .IPAM.Config 0).Gateway}}')
  mkdir -p "$dir/themes" "$dir/fonts"
  chmod 0777 "$dir" "$dir/themes" "$dir/fonts"
  docker rm -f "$name-ho" >/dev/null 2>&1 || true
  # Free ports: Hearth Office's on 127.0.0.1, the relay's on the network's
  # gateway.
  read -r eport relay < <(python3 -I -c '
import socket, sys
s = [socket.socket() for _ in range(2)]
s[0].bind(("127.0.0.1", 0)); s[1].bind((sys.argv[1], 0))
print(*[x.getsockname()[1] for x in s])' "$gw")
  eport=${E2E_OFFICE_ENGINE_PORT:-$eport}
  # The assistant's route as live (deploy/docker-compose.yml): the engine's
  # /ai-proxy calls Hearth's gateway with a throwaway engine key.
  key=$(head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n')
  # The engine's JWT secret, which Hearth signs its conversions to PDF
  # with (OFFICE_JWT_SECRET): throwaway, this run's own.
  jwt=$(head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n')
  model='{"id":"hearth-office-assistant","name":"Hearth","object":"model","endpoints":[1],"options":{}}'
  act() { printf '"%s":{"name":"%s","icon":"","model":"hearth-office-assistant","capabilities":1}' "$1" "$1"; }
  ai="{\"aiSettings\":{\"version\":3,\"providers\":{\"OpenAI\":{\"name\":\"OpenAI\",\"url\":\"http://$gw:$relay/api/v1/office/ai\",\"addon\":\"v1\",\"key\":\"$key\",\"models\":[$model]}},\"models\":[{\"id\":\"hearth-office-assistant\",\"name\":\"Hearth\",\"provider\":\"OpenAI\",\"capabilities\":1}],\"actions\":{$(act Chat),$(act Summarization),$(act Translation),$(act TextAnalyze)}}}"
  plugins=()
  if [ -n "${E2E_OFFICE_PLUGINS:-}" ]; then
    for p in "$E2E_OFFICE_PLUGINS"/*/; do
      plugins+=(-v "${p%/}:/var/www/euro-office/documentserver/sdkjs-plugins/$(basename "$p"):ro")
    done
  fi
  # The container's settings, kept for swap (one per line, the image
  # last but given by swap).
  args=(--name "$name-ho" --network "$net" --memory 4g --cpus 4 -p 127.0.0.1:$eport:80 "${plugins[@]}"
    -v "$dir/themes:/var/www/euro-office/documentserver/web-apps/apps/common/main/resources/themes:ro"
    -v "$dir/fonts:/usr/share/fonts/truetype/hearth:ro"
    -e JWT_SECRET="$jwt" -e WOPI_ENABLED=true -e EXAMPLE_ENABLED=false -e ALLOW_PRIVATE_IP_ADDRESS=true
    -e HEARTH_FRAME_ANCESTORS="http://localhost:$port http://127.0.0.1:$port"
    -e NODE_CONFIG="$ai")
  printf '%s\n' "${args[@]}" > "$dir/run.args"
  printf '%s\n' "$eport" > "$dir/run.port"
  start "$image"
  echo "export E2E_OFFICE_URL=http://127.0.0.1:$eport E2E_OFFICE_RELAY=$gw:$relay E2E_OFFICE_DIR=$dir E2E_OFFICE_ENGINE_KEY=$key E2E_OFFICE_JWT_SECRET=$jwt"
  ;;
swap)
  # The same engine (address, secrets, folders) from another image: an
  # engine update as a deploy makes it (web/e2e/office-engine-update.spec.ts).
  [ -n "${2:-}" ] || { echo "usage: $0 swap IMAGE" >&2; exit 2; }
  [ -f "$dir/run.args" ] || { echo "no engine of this checkout's to swap (up first)" >&2; exit 1; }
  mapfile -t args < "$dir/run.args"
  eport=$(cat "$dir/run.port")
  docker rm -f "$name-ho" >/dev/null
  start "$2"
  ;;
down)
  docker rm -f "$name-ho" >/dev/null 2>&1 || true
  docker network rm "$net" >/dev/null 2>&1 || true
  rm -rf "$dir"
  ;;
*)
  echo "usage: $0 up|swap IMAGE|down" >&2; exit 2 ;;
esac
