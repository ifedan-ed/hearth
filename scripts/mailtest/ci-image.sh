#!/usr/bin/env bash
# Build hearth-mailtest-stalwart:1, the mail server CI's Go job runs as a
# service: the public Stalwart 1.0 image, already set up (Bootstrap, then
# three test mailboxes test1..3@example.org with the passwords
# "<name>-ci-password", and the OAuth client hearth-test), because a
# service container cannot be set up and restarted the way
# scripts/mail-server.sh does. Its public address is http://mail:8080, the
# service's name in .forgejo/workflows/ci.yml. Nothing in it is secret.
#
# Then load it into the CI runner's own Docker (runner README, "Images"):
#   docker save hearth-mailtest-stalwart:1 | docker exec -i -e DOCKER_HOST=unix:///run/user/1000/docker.sock forgejo-runner-dind docker load
set -euo pipefail
cd "$(dirname "$0")/../.."
base=stalwartlabs/stalwart:v1.0
dir=$(mktemp -d) && chmod 755 "$dir"
name=hearth-mailtest-build-$$
trap 'docker rm -f $name >/dev/null 2>&1; rm -rf "$dir"' EXIT
mkdir -p "$dir/etc" "$dir/data" && chmod 777 "$dir/etc" "$dir/data"
port=$(python3 -I -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1])')
run() {
  docker rm -f $name >/dev/null 2>&1 || true
  docker run -d --name $name --dns 127.0.0.1 --add-host github.com:127.0.0.1 --add-host objects.githubusercontent.com:127.0.0.1 \
    -p 127.0.0.1:$port:8080 -e STALWART_PUBLIC_URL=http://127.0.0.1:$port \
    -v "$dir/etc:/etc/stalwart" -v "$dir/data:/var/lib/stalwart" "$@" $base >/dev/null
  for _ in $(seq 1 60); do curl -sf -o /dev/null http://127.0.0.1:$port/healthz/live && return; sleep 0.5; done
  echo "the server never came up" >&2; exit 1
}
boot=$(head -c 18 /dev/urandom | base64 | tr -d '/+=')
run -e STALWART_RECOVERY_ADMIN="admin:$boot"
admin=$(python3 -I scripts/mailtest/setup.py bootstrap http://127.0.0.1:$port "$boot")
run -e STALWART_HTTP_BASIC_AUTH=all
MAIL_TEST_FIXED_PASSWORDS=1 python3 -I scripts/mailtest/setup.py populate http://127.0.0.1:$port "$admin" \
  http://localhost:18930/api/v1/mail/oauth/callback >/dev/null
docker stop $name >/dev/null
cat > "$dir/Dockerfile" <<DOCKER
FROM $base
COPY --chown=2000:2000 etc /etc/stalwart
COPY --chown=2000:2000 data /var/lib/stalwart
ENV STALWART_HTTP_BASIC_AUTH=all STALWART_PUBLIC_URL=http://mail:8080
DOCKER
docker build -q -t hearth-mailtest-stalwart:1 "$dir" >/dev/null
echo "built hearth-mailtest-stalwart:1"
