#!/usr/bin/env bash
# scripts/test-scalelite.sh - run the BigBlueButton connector once through a
# real Scalelite (its published images, with Postgres and Redis) that has two
# stand-in BigBlueButton servers behind it: meetings on both, a server that is
# not listed, and a recording imported, fetched and deleted, first open and
# then protected (internal/bigbluebutton/scalelite_test.go). Everything it
# starts is named hearth-scalelite-*, on a network of its own with no open
# port, and removed at the end. For a test machine, never the live server:
#   DOCKER="sudo -n docker" scripts/test-scalelite.sh
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
cd "$(dirname "$0")/.."
read -ra docker <<<"${DOCKER:-docker}"
tag=${SCALELITE_TAG:-v1.9.0.1} image=blindsidenetwks/scalelite n=hearth-scalelite
work=$(mktemp -d "$PWD/.scalelite.XXXXXX")
clean() {
  "${docker[@]}" ps -aq --filter "name=^$n-" | xargs -r "${docker[@]}" rm -fv >/dev/null
  "${docker[@]}" network rm "$n" >/dev/null 2>&1 || true
}
finish() { clean; "${docker[@]}" run --rm -v "$work:/w" alpine:3.24 sh -c 'rm -rf /w/*' || true; rmdir "$work" || true; }
trap finish EXIT
run() { local name=$1; shift; "${docker[@]}" run -d --name "$n-$name" --network "$n" --memory 1g "$@" >/dev/null; }
for protected in false true; do
  clean
  "${docker[@]}" network create "$n" >/dev/null
  d=$work/$protected; mkdir -p "$d/rec/"{spool,published,unpublished,recording/scalelite} "$d/ca"; chmod -R 777 "$d"
  cat >"$d/env" <<ENV
URL_HOST=class.example.org
SECRET_KEY_BASE=$(openssl rand -hex 64)
LOADBALANCER_SECRET=balancer-secret
DATABASE_URL=postgresql://postgres:test@$n-pg:5432/scalelite
REDIS_URL=redis://$n-redis:6379
SCALELITE_API_PORT=3000
NGINX_BEHIND_PROXY=true
POLL_INTERVAL=2
RECORDING_IMPORT_POLL_INTERVAL=2
PROTECTED_RECORDINGS_ENABLED=$protected
SSL_CERT_FILE=/ca/ca.pem
ENV
  openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 2 -subj /CN=test -keyout "$d/ca/key.pem" -out "$d/ca/ca.pem" \
    -addext 'subjectAltName=DNS:class.example.org,DNS:bbb1.example.net,DNS:bbb2.example.net' 2>/dev/null
  chmod 644 "$d/ca/"*
  run pg -e POSTGRES_PASSWORD=test postgres:16-alpine
  run redis redis:8-alpine
  until "${docker[@]}" exec "$n-pg" pg_isready -qU postgres; do sleep 1; done; sleep 2
  mounts=(--env-file "$d/env" -v "$d/rec:/var/bigbluebutton" -v "$d/ca:/ca")
  run api --network-alias scalelite-api "${mounts[@]}" "$image:$tag-api"
  for _ in $(seq 90); do "${docker[@]}" logs "$n-api" 2>&1 | grep -qi 'listening on' && break; sleep 1; done
  for i in 1 2; do
    id=$("${docker[@]}" exec "$n-api" bundle exec rake "servers:add[https://bbb$i.example.net/bigbluebutton/api,secret-of-bbb$i.example.net]" | sed -n 's/^id: //p')
    "${docker[@]}" exec "$n-api" bundle exec rake "servers:enable[$id]" >/dev/null
  done
  run nginx "${mounts[@]}" "$image:$tag-nginx"
  run poller "${mounts[@]}" "$image:$tag-poller"
  run importer "${mounts[@]}" "$image:$tag-recording-importer"
  echo "Scalelite $tag, protected recordings: $protected"
  "${docker[@]}" run --rm --name "$n-test" --network "$n" --network-alias bbb1.example.net --network-alias bbb2.example.net \
    -v "$PWD:/src:ro" -v hearth-scalelite-go:/go -v "$d:/d" -w /src -e GOCACHE=/go/cache -e GOFLAGS=-buildvcs=false -e CGO_ENABLED=0 \
    -e "SCALELITE_URL=http://$n-nginx" -e SCALELITE_CA=/d/ca -e SCALELITE_SECRET=balancer-secret \
    -e SCALELITE_SPOOL=/d/rec/spool -e "SCALELITE_PROTECTED=$protected" golang:1.27-alpine \
    go test ./internal/bigbluebutton -run '^TestRealScalelite$' -count=1 -v || {
    for c in api nginx poller importer; do echo "== $c"; "${docker[@]}" logs --tail 40 "$n-$c" 2>&1 | cut -c1-300; done; exit 1; }
done
