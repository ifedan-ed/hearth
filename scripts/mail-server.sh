#!/usr/bin/env bash
# Start a throwaway JMAP mail server for the mail tests: inbuxa (Maintainer's
# server; MAIL_TEST_IMAGE picks Stalwart or another build of it), with no
# internet (GitHub resolves to loopback, so it fetches nothing at first
# start), on 127.0.0.1 only, its data in a temporary folder. Never a live
# server, never a live mailbox.
#
# It is set up through its own setup step (x:Bootstrap/set), restarted
# configured, and given three test accounts and an OAuth client for
# Hearth's sign-in test. The last lines are the settings for the tests:
#
#   eval "$(scripts/mail-server.sh)"     # then go test, Playwright, ...
#   docker rm -f $MAIL_TEST_CONTAINER; rm -rf "$MAIL_TEST_DIR"   # clean up
#
# With MAIL_TEST_DOVECOT=1 a Dovecot (plain IMAP, and SMTP through
# scripts/mailtest/smtpsink; any address with the password "pass", its
# mailbox made on first sign-in) starts beside it, for the browser tests of
# IMAP mailboxes: MAIL_TEST_DOVECOT_IMAP and _SMTP.
#
# With MAIL_TEST_CONSOLE=1 (and MAIL_TEST_IMAGE a Hearth Mail image) the
# server's admin console is set up as it is behind Hearth: the server
# lets Hearth sign the console in (INBUXA_CONSOLE_SIGNIN=hearth, with a
# key pair made here), the console's pages run beside it, and Caddy stands
# before them with Hearth's gate, as README's "Hearth Mail's admin
# console" lays it out. Hearth is the browser tests' server on E2E_PORT.
# MAIL_TEST_CONSOLE_URL (the console's address, through the gate),
# MAIL_TEST_CONSOLE_ACCOUNT, MAIL_TEST_CONSOLE_KEY_FILE (Hearth's private
# key) and MAIL_TEST_CONSOLE_DIRECT (the console's pages behind the gate,
# to prove nothing there signs in without Hearth).
#
#   MAIL_TEST_JMAP_URL     http://127.0.0.1:<port> (JMAP, OAuth pages)
#   MAIL_TEST_SMTP         127.0.0.1:<port> (submission, plain: test only)
#   MAIL_TEST_IMAP         127.0.0.1:<port>
#   MAIL_TEST_USERS        "test1@example.org:pass1 test2@...:pass2 ..."
#   MAIL_TEST_OAUTH_CLIENT the registered client id
#   MAIL_TEST_REDIRECTS    its redirect URIs (space-separated): as given, or
#                          the callback of the browser tests' server on
#                          E2E_PORT (default 18930, as web/playwright.config.ts)
#
# The redirect URI must name the port the browser tests' Hearth runs on,
# so start this with the same E2E_PORT as Playwright: a server on another
# port is refused by the sign-in page ("Temporary server failure"), and the
# mail spec's own-page sign-in test checks this first.
set -euo pipefail
image=${MAIL_TEST_IMAGE:-registry.coffeylabs.org/inbuxa/inbuxa-server:27.1-rc.39}
name=hearth-mailtest-$$
# The server's data on disk in this checkout, never in /tmp (kept in memory
# on Maintainer's server), like scripts/e2e-server.sh's folders.
root=$(cd "$(dirname "$0")/.." && pwd)/.work/mail
mkdir -p "$root"
dir=$(mktemp -d "$root/server.XXXXXX")
mkdir -p "$dir/etc" "$dir/data" && chmod 777 "$dir/etc" "$dir/data"
boot=$(head -c 18 /dev/urandom | base64 | tr -d '/+=')
fail() { echo "mail-server.sh: $*" >&2; docker logs "$name" 2>&1 | tail -20 >&2; docker rm -f "$name" "$name-console" "$name-gate" >/dev/null 2>&1; rm -rf "$dir"; exit 1; }

# MAIL_TEST_BIND: the address to serve on (default 127.0.0.1). The speed
# comparison uses the Docker bridge's address, so a Nextcloud in a
# container and Hearth on the host reach the server at the same URL.
bind=${MAIL_TEST_BIND:-127.0.0.1}

# Fixed free ports, chosen now: the server must know its own public URL
# (its session's URLs are absolute), so the HTTP port cannot be Docker's
# random pick.
read -r port smtp imap mx cport aport < <(python3 -I -c '
import socket
s=[socket.socket() for _ in range(6)]
[x.bind(("'"$bind"'",0)) for x in s]
print(*[x.getsockname()[1] for x in s])')

# Both names: inbuxa reads INBUXA_*, Stalwart STALWART_*.
run() {
  docker rm -f "$name" >/dev/null 2>&1 || true
  docker run -d --name "$name" --dns 127.0.0.1 --add-host github.com:127.0.0.1 \
    --add-host objects.githubusercontent.com:127.0.0.1 \
    -p $bind:$port:8080 -p $bind:$smtp:587 -p $bind:$imap:143 -p $bind:$mx:25 \
    -e INBUXA_PUBLIC_URL="http://$bind:$port" -e STALWART_PUBLIC_URL="http://$bind:$port" \
    -v "$dir/etc:/etc/inbuxa" -v "$dir/etc:/etc/stalwart" -v "$dir/data:/var/lib/inbuxa" -v "$dir/data:/var/lib/stalwart" \
    "$@" "$image" >/dev/null
  for _ in $(seq 1 60); do curl -sf -o /dev/null "http://$bind:$port/healthz/live" && return; sleep 0.5; done
  fail "the server never came up"
}

# MAIL_TEST_CONSOLE=1: the server's side of the console behind Hearth.
# The key pair is made here for this run; the console's address is
# Caddy's, on 127.0.0.1 while Hearth is on localhost, so the two never
# share a cookie, as two hosts do not.
console=()
hearth=http://localhost:${E2E_PORT:-18930}
if [ -n "${MAIL_TEST_CONSOLE:-}" ]; then
  openssl genpkey -algorithm ed25519 -out "$dir/console.key" 2>/dev/null || fail "openssl made no key"
  openssl pkey -in "$dir/console.key" -pubout -out "$dir/console.pub" && chmod 644 "$dir/console.key" "$dir/console.pub"
  console=(-v "$dir/console.pub:/run/hearth-console.pub:ro" -e INBUXA_CONSOLE_SIGNIN=hearth -e INBUXA_ADMIN_URL="http://127.0.0.1:$cport"
    -e INBUXA_CONSOLE_HEARTH_URL="$hearth" -e INBUXA_CONSOLE_HEARTH_KEY_FILE=/run/hearth-console.pub)
fi

run -e INBUXA_RECOVERY_ADMIN="admin:$boot" -e STALWART_RECOVERY_ADMIN="admin:$boot"
admin=$(python3 -I "$(dirname "$0")/mailtest/setup.py" bootstrap "http://$bind:$port" "$boot") || fail "bootstrap failed"
# JMAP takes passwords as well as tokens only with this switch (inbuxa's
# live server has it too: INBUXA_HTTP_BASIC_AUTH=all).
run -e INBUXA_HTTP_BASIC_AUTH=all -e STALWART_HTTP_BASIC_AUTH=all
redirects=${MAIL_TEST_REDIRECTS:-http://localhost:${E2E_PORT:-18930}/api/v1/mail/oauth/callback}
out=$(python3 -I "$(dirname "$0")/mailtest/setup.py" populate "http://$bind:$port" "$admin" "$redirects") || fail "setup failed"
# The new listeners open on a restart.
run -e INBUXA_HTTP_BASIC_AUTH=all -e STALWART_HTTP_BASIC_AUTH=all "${console[@]}"
containers=$name
if [ -n "${MAIL_TEST_CONSOLE:-}" ]; then
  # The console's pages (they call the server's API from the browser), on
  # a port only the gate uses.
  docker run -d --name "$name-console" -p "127.0.0.1:$aport:8080" -e API_BASE_URL="http://$bind:$port" \
    registry.coffeylabs.org/inbuxa/inbuxa-admin:27.1-rc.24@sha256:7c03ef137f5f0d599d5735f72e5c28ae90851f7906afd206df240a3a86b95afe >/dev/null || fail "the console did not start"
  # The gate: README's Caddy site, with this run's addresses.
  cat > "$dir/Caddyfile" <<CADDY
{
	admin off
	auto_https off
}
http://127.0.0.1:$cport {
	bind 127.0.0.1
	handle /.hearth/enter {
		rewrite * /api/v1/mail-console/enter
		reverse_proxy 127.0.0.1:${E2E_PORT:-18930}
	}
	handle {
		forward_auth 127.0.0.1:${E2E_PORT:-18930} {
			uri /api/v1/admin/forward-auth
			@closed status 401
			handle_response @closed {
				redir * $hearth/admin/mailboxes 302
			}
		}
		handle /.hearth/authorize {
			rewrite * /login
			reverse_proxy $bind:$port
		}
		handle {
			reverse_proxy 127.0.0.1:$aport
		}
	}
}
CADDY
  # Host network: the gate reaches Hearth, which runs on the host.
  docker run -d --name "$name-gate" --network host -v "$dir/Caddyfile:/etc/caddy/Caddyfile:ro" caddy:2.11.2-alpine >/dev/null || fail "Caddy did not start"
  for _ in $(seq 1 60); do curl -s -o /dev/null "http://127.0.0.1:$cport/" && break; sleep 0.5; done
  containers="$name $name-console $name-gate"
  echo "export MAIL_TEST_CONSOLE_URL=http://127.0.0.1:$cport MAIL_TEST_CONSOLE_DIRECT=http://127.0.0.1:$aport"
  echo "export MAIL_TEST_CONSOLE_ACCOUNT=admin@example.org MAIL_TEST_CONSOLE_KEY_FILE=$dir/console.key"
fi
if [ -n "${MAIL_TEST_DOVECOT:-}" ]; then
  dc=$("$(dirname "$0")/mailtest/dovecot.sh" "$name-dc" "$bind") || fail "Dovecot did not start"
  eval "$dc"
  containers="$containers $name-dc"
  echo "export MAIL_TEST_DOVECOT_IMAP=$DOVECOT_IMAP MAIL_TEST_DOVECOT_SMTP=$DOVECOT_SMTP"
fi
# With MAIL_TEST_QDRANT=1 a throwaway Qdrant too, for search by meaning
# in the browser tests (its key in $dir/qdrant-key).
if [ -n "${MAIL_TEST_QDRANT:-}" ]; then
  qp=$(python3 -I -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1])')
  (umask 077; head -c 24 /dev/urandom | base64 | tr -d '/+=' > "$dir/qdrant-key")
  docker run -d --name "$name-qd" -p "127.0.0.1:$qp:6333" -v "$dir/qdrant-key:/run/k:ro" --entrypoint bash qdrant/qdrant:v1.20.2 \
    -c 'export QDRANT__SERVICE__API_KEY="$(cat /run/k)" && exec ./entrypoint.sh' >/dev/null
  for _ in $(seq 1 60); do curl -sf -o /dev/null "http://127.0.0.1:$qp/readyz" && break; sleep 0.5; done
  containers="$containers $name-qd"
  echo "export MAIL_TEST_QDRANT_URL=http://127.0.0.1:$qp MAIL_TEST_QDRANT_KEY_FILE=$dir/qdrant-key"
fi
echo "export MAIL_TEST_CONTAINER='$containers' MAIL_TEST_DIR=$dir"
echo "export MAIL_TEST_JMAP_URL=http://$bind:$port MAIL_TEST_MX=$bind:$mx MAIL_TEST_REDIRECTS='$redirects'"
# IMAP and submission only where the plain listeners were made.
case "$out" in *plain-listeners*) echo "export MAIL_TEST_SMTP=$bind:$smtp MAIL_TEST_IMAP=$bind:$imap" ;; esac
echo "$out"
