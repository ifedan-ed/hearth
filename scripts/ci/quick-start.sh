#!/usr/bin/env bash
# scripts/ci/quick-start.sh TAG - follow docs/manual/admin/quick-start.md
# with this checkout's example files and the local image
# ghcr.io/ifedan-ed/hearth:TAG: the folder, the settings, the start, the
# first administrator, a sign-in, and again after a restart. For the
# release workflow; it needs sudo, Docker and port 8080 free.
set -euo pipefail
tag=${1:?image tag}
here="$(cd "$(dirname "$0")/../.." && pwd)"
dir=$(mktemp -d)
cd "$dir"
end() {
  local rc=$?
  [ "$rc" = 0 ] || docker compose logs --no-color --tail 80 || true
  docker compose down -v >/dev/null 2>&1 || true
  sudo rm -rf "$dir"
  exit "$rc"
}
trap end EXIT

mkdir -p postgres secrets data/files data/sync-lineage
(umask 077 && set -C && openssl rand -hex 32 > secrets/master.key)
sudo chown -R 65532:65532 data/files data/sync-lineage secrets/master.key
sudo chmod 700 data/sync-lineage
cp "$here/deploy/compose/docker-compose.yml" "$here/deploy/compose/livekit.yaml" .
cp "$here/deploy/compose/.env.example" .env
cp "$here/deploy/postgres/postgresql.conf" postgres/
chmod 755 postgres
chmod 644 postgres/postgresql.conf
sed -i "s/^POSTGRES_PASSWORD=.*/POSTGRES_PASSWORD=$(openssl rand -hex 24)/
s/^VALKEY_PASSWORD=.*/VALKEY_PASSWORD=$(openssl rand -hex 32)/
s/^HEARTH_TAG=.*/HEARTH_TAG=$tag/" .env

COMPOSE_PROFILES=office,calls,dialin docker compose config --quiet
docker compose up -d --wait
base=http://127.0.0.1:8080
curl -fsS --retry 60 --retry-connrefused --retry-delay 2 $base/readyz
password=$(openssl rand -base64 24)
docker compose exec -T hearth /hearth user create --username admin --email admin@example.org --admin <<<"$password"

# As the proxy in front of it would send them.
as=(-fsS -H "Host: hearth.example.org" -H "X-Forwarded-Proto: https" -H "Origin: https://hearth.example.org")
signin() {
  curl "${as[@]}" -c jar -H "Content-Type: application/json" \
    -d "{\"login\":\"admin\",\"password\":\"$password\"}" $base/api/v1/auth/signin | jq -re .csrf
}
signin >/dev/null
curl "${as[@]}" $base/ | grep -qi "<!doctype html"
docker compose restart hearth
docker compose up -d --wait
signin >/dev/null
echo "quick start: works with $tag"
