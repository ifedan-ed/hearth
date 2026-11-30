#!/usr/bin/env bash
# Start a throwaway OpenID Connect provider for the sign-in tests of
# docs/plans/organisations.md, O10a (Hearth as an OIDC client only):
# Keycloak or Zitadel, on 127.0.0.1 only, its data in this checkout's
# .work/idp (never /tmp: it is kept in memory on Maintainer's server). Never a
# live provider, never a real person.
#
#   eval "$(scripts/idp-server.sh keycloak)"   # or zitadel; then go test, Playwright
#   docker rm -f $IDP_TEST_CONTAINER; rm -rf "$IDP_TEST_DIR"   # clean up
#
# It is configured through the provider's own admin API
# (scripts/idptest/setup.py): one confidential client for Hearth (code flow,
# client secret, PKCE allowed, refresh tokens, offline_access), a groups
# claim (Keycloak's "groups" mapper over the groups staff and ward-4;
# Zitadel's project roles staff and ward-4 in
# urn:zitadel:iam:org:project:roles), and three people with made-up
# passwords: alice (alice@example.org, verified, staff and ward-4), bob
# (bob@example.org, verified, no groups), carol (carol@example.org, address
# NOT verified). internal/testenv/idptest drives it from Go tests.
#
# The issuer is fixed before the start (a free port chosen now), because
# both providers write their own address into every token. Each container
# can reach the host as host.docker.internal, for back-channel logout to a
# Hearth test server there.
#
#   IDP_TEST_REDIRECTS   Hearth's callbacks (space-separated); default the
#                        browser tests' server on E2E_PORT (default 18930),
#                        as localhost and as 127.0.0.1
#   IDP_TEST_POST_LOGOUT where the provider may send the browser after its
#                        sign-out; default http://localhost:$E2E_PORT/
#   IDP_TEST_HOST        the host name in the issuer (default
#                        127.0.0.1); the browser tests use localhost, where
#                        WebKit keeps Keycloak's Secure cookies on plain http
#   IDP_TEST_LOG_LEVEL   Keycloak's KC_LOG_LEVEL, to see what it sends (for
#                        example "INFO,org.keycloak.services.managers:debug")
#
# The last lines are the settings for the tests:
#
#   IDP_TEST_KIND          keycloak or zitadel
#   IDP_TEST_ISSUER        the issuer (discovery under /.well-known/...)
#   IDP_TEST_CLIENT_ID     Hearth's client, and IDP_TEST_CLIENT_SECRET
#   IDP_TEST_USERS         "alice:<pw> bob:<pw> carol:<pw>"
#   IDP_TEST_ADMIN_URL     the admin API's base
#   IDP_TEST_ADMIN         Keycloak: "admin:<password>"; Zitadel: an
#                          instance owner's personal access token
#   IDP_TEST_LOGIN_TOKEN   Zitadel only: the login client's token (the
#                          Session API a login UI uses)
#   IDP_TEST_CONTAINER     the containers, by exact name
#   IDP_TEST_DIR           the data folder
set -euo pipefail
kind=${1:-}
case "$kind" in keycloak | zitadel) ;; *) echo "usage: $0 keycloak|zitadel" >&2; exit 2 ;; esac

keycloak_image=quay.io/keycloak/keycloak:26.4.2
zitadel_image=ghcr.io/zitadel/zitadel:v4.19.5
postgres_image=postgres:17-alpine

here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/.." && pwd)/.work/idp
mkdir -p "$root"
dir=$(mktemp -d "$root/$kind.XXXXXX")
name=hearth-idptest-$kind-$$
containers=$name
secret() { head -c 18 /dev/urandom | base64 | tr -d '/+='; }
fail() {
  echo "idp-server.sh: $*" >&2
  for c in $containers; do docker logs "$c" 2>&1 | tail -15 >&2; done
  docker rm -f $containers >/dev/null 2>&1 || true
  rm -rf "$dir"
  exit 1
}

port=$(python3 -I -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1])')
base=http://${IDP_TEST_HOST:-127.0.0.1}:$port
e2e=${E2E_PORT:-18930}
redirects=${IDP_TEST_REDIRECTS:-http://localhost:$e2e/api/v1/auth/sso/callback http://127.0.0.1:$e2e/api/v1/auth/sso/callback}
postlogout=${IDP_TEST_POST_LOGOUT:-http://localhost:$e2e/}
# Waits for a URL to answer 200, up to $2 seconds, giving up at once
# when one of the containers has stopped.
wait_for() {
  for _ in $(seq 1 $(($2 * 2))); do
    curl -sf -o /dev/null "$1" && return 0
    for c in $containers; do [ "$(docker inspect -f '{{.State.Running}}' "$c" 2>/dev/null)" = true ] || return 1; done
    sleep 0.5
  done
  return 1
}

if [ "$kind" = keycloak ]; then
  adminpw=$(secret)
  # start-dev: plain http, the hostname fixed so the issuer is the one the
  # tests reach from the host.
  docker run -d --name "$name" --add-host host.docker.internal:host-gateway -p 127.0.0.1:$port:8080 \
    -e KC_BOOTSTRAP_ADMIN_USERNAME=admin -e KC_BOOTSTRAP_ADMIN_PASSWORD="$adminpw" \
    -e KC_HOSTNAME="$base" -e KC_HEALTH_ENABLED=true ${IDP_TEST_LOG_LEVEL:+-e KC_LOG_LEVEL=$IDP_TEST_LOG_LEVEL} \
    "$keycloak_image" start-dev >/dev/null || fail "Keycloak did not start"
  wait_for "$base/realms/master/.well-known/openid-configuration" 180 || fail "Keycloak never came up"
  out=$(python3 -I "$here/idptest/setup.py" keycloak "$base" "admin:$adminpw" "$redirects" "$postlogout") || fail "Keycloak setup failed"
  admin="admin:$adminpw"
else
  # Zitadel and its own Postgres share one network namespace (the API
  # joins the database's), so nothing else is made that would need
  # cleaning up: the port is published on the database's container.
  pg=$name-db
  containers="$name $pg"
  dbpw=$(secret)
  mkdir -p "$dir/bootstrap" && chmod 777 "$dir/bootstrap"
  docker run -d --name "$pg" --add-host host.docker.internal:host-gateway -p 127.0.0.1:$port:8080 \
    -e POSTGRES_USER=zitadel -e POSTGRES_PASSWORD="$dbpw" -e POSTGRES_DB=zitadel "$postgres_image" >/dev/null || fail "Postgres did not start"
  for _ in $(seq 1 60); do docker exec "$pg" pg_isready -q -d zitadel -U zitadel && break; sleep 0.5; done
  # Exactly 32 bytes, as Zitadel requires.
  masterkey=$(head -c 16 /dev/urandom | od -An -tx1 | tr -d ' \n')
  # The deny lists keep Zitadel from calling private addresses (its
  # default); the tests' back-channel logout goes to the host's, so here,
  # in a throwaway only, they list a name that does not exist instead.
  # The login UI (v2) is not run: internal/testenv/idptest signs in through
  # the Session API, as that UI does, with the login client's token.
  docker run -d --name "$name" --network "container:$pg" --user 0 -v "$dir/bootstrap:/zitadel/bootstrap" \
    -e ZITADEL_PORT=8080 -e ZITADEL_EXTERNALDOMAIN=${IDP_TEST_HOST:-127.0.0.1} -e ZITADEL_EXTERNALPORT=$port -e ZITADEL_EXTERNALSECURE=false \
    -e ZITADEL_TLS_ENABLED=false \
    -e ZITADEL_HTTPCLIENT_DENYLIST=denied.invalid -e ZITADEL_ACTIONS_HTTP_DENYLIST=denied.invalid \
    -e ZITADEL_EXECUTIONS_DENYLIST=denied.invalid \
    -e ZITADEL_DATABASE_POSTGRES_DSN="postgresql://zitadel:$dbpw@localhost:5432/zitadel?sslmode=disable" \
    -e ZITADEL_FIRSTINSTANCE_INSTANCENAME=idptest -e ZITADEL_FIRSTINSTANCE_ORG_NAME=Example \
    -e ZITADEL_FIRSTINSTANCE_ORG_HUMAN_USERNAME=root -e ZITADEL_FIRSTINSTANCE_ORG_HUMAN_PASSWORD="Aa1!$(secret)" \
    -e ZITADEL_FIRSTINSTANCE_ORG_HUMAN_PASSWORDCHANGEREQUIRED=false \
    -e ZITADEL_FIRSTINSTANCE_PATPATH=/zitadel/bootstrap/setup.pat \
    -e ZITADEL_FIRSTINSTANCE_ORG_MACHINE_MACHINE_USERNAME=idptest-setup -e ZITADEL_FIRSTINSTANCE_ORG_MACHINE_MACHINE_NAME=Setup \
    -e ZITADEL_FIRSTINSTANCE_ORG_MACHINE_PAT_EXPIRATIONDATE=2099-01-01T00:00:00Z \
    -e ZITADEL_FIRSTINSTANCE_LOGINCLIENTPATPATH=/zitadel/bootstrap/login-client.pat \
    -e ZITADEL_FIRSTINSTANCE_ORG_LOGINCLIENT_MACHINE_USERNAME=login-client \
    -e ZITADEL_FIRSTINSTANCE_ORG_LOGINCLIENT_MACHINE_NAME=Login \
    -e ZITADEL_FIRSTINSTANCE_ORG_LOGINCLIENT_PAT_EXPIRATIONDATE=2099-01-01T00:00:00Z \
    "$zitadel_image" start-from-init --masterkey "$masterkey" >/dev/null || fail "Zitadel did not start"
  wait_for "$base/.well-known/openid-configuration" 240 || fail "Zitadel never came up"
  for _ in $(seq 1 60); do [ -s "$dir/bootstrap/setup.pat" ] && [ -s "$dir/bootstrap/login-client.pat" ] && break; sleep 0.5; done
  admin=$(cat "$dir/bootstrap/setup.pat")
  login=$(cat "$dir/bootstrap/login-client.pat")
  out=$(python3 -I "$here/idptest/setup.py" zitadel "$base" "$admin" "$redirects" "$postlogout") || fail "Zitadel setup failed"
fi

echo "export IDP_TEST_KIND=$kind IDP_TEST_CONTAINER='$containers' IDP_TEST_DIR=$dir"
echo "export IDP_TEST_ADMIN_URL=$base IDP_TEST_ADMIN='$admin'"
if [ "$kind" = zitadel ]; then echo "export IDP_TEST_LOGIN_TOKEN='$login'"; fi
echo "$out"
