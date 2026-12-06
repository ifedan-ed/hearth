#!/usr/bin/env bash
# Start a throwaway JMAP mail server for the mail tests: Hearth Mail, with
# no internet (it resolves no name, and GitHub's point at loopback, so it
# fetches nothing at first start), on 127.0.0.1 only, its data in a
# temporary folder. Never a live server, never a live mailbox.
#
# The image is the Hearth Mail build scripts/mail-image names
# (hearth-mail:<12 characters of a Hearth Mail commit>; that file is the
# one place, changed when Hearth Mail's main moves). It is built by Hearth
# Mail's ci/build-image.sh at that commit and loaded on the machine that
# runs the tests; when it is not there this script stops and says so. It never pulls another server
# instead. MAIL_TEST_IMAGE names another image on purpose: another Hearth
# Mail build, or another JMAP server (scripts/mail-image-upstream is the
# Inbuxa release Hearth Mail was forked from; Stalwart), as an extra run
# that proves nothing about Hearth Mail.
#
# When the server is a Hearth Mail build (its image says so in its title
# label) the settings include MAIL_TEST_HEARTH_MAIL=<image>, and then no
# mail test may skip for want of a setting: the Go tests
# (internal/testenv Mail) and the browser tests (web/e2e/mail.ts needMail)
# fail instead, and so does this script if the server lacks a part the
# tests use (the OAuth client, the API key, the plain listeners).
#
# Its store is a throwaway PostgreSQL beside it (<name>-pg, on the same
# Docker bridge, its data in memory), with data, search, message bodies
# and short-lived keys all in it: the one store Hearth Mail supports and
# tests (its README, "Stores"; postgres:16-alpine, the image its own test
# bed uses). Hearth Mail does not start on RocksDB with ActiveSync on, and
# this script neither falls back to RocksDB nor turns ActiveSync off.
#
# It is set up through its own setup step (x:Bootstrap/set, which names
# that PostgreSQL), restarted configured, and given three test accounts
# and an OAuth client for Hearth's sign-in test. The last lines are the
# settings for the tests (MAIL_TEST_CONTAINER lists every container this
# run started, the PostgreSQL among them):
#
#   eval "$(scripts/mail-server.sh)"     # then go test, Playwright, ...
#   docker rm -f $MAIL_TEST_CONTAINER; rm -rf "$MAIL_TEST_DIR"   # clean up
#
# With MAIL_TEST_DOVECOT=1 a Dovecot (plain IMAP, and SMTP through
# scripts/mailtest/smtpsink; any address with the password "pass", its
# mailbox made on first sign-in) starts beside it, for the browser tests of
# IMAP mailboxes: MAIL_TEST_DOVECOT_IMAP and _SMTP.
#
# With MAIL_TEST_CONSOLE=1 (a Hearth Mail build only: refused otherwise) the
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
# With MAIL_TEST_HEARTH_URL and MAIL_TEST_HEARTH_KEY (both or neither) the
# server is pointed at a Hearth's internal listener, the channel of
# docs/mail-integration.md, section 2: the URL (http://<address>:<port>,
# an address the container reaches, so the Docker bridge's, never
# 127.0.0.1) becomes its INBUXA_HEARTH_URL and the key file (a path here)
# its INBUXA_HEARTH_KEY_FILE. A test then serves Hearth's channel there
# with the same key (scripts/test.sh picks both; TestMailChannelEndToEnd).
# A server built before the channel ignores the two settings.
#
# With MAIL_TEST_HEARTH_DAV_URL as well (only with the channel) the
# server's ActiveSync bridge is on and points there, as a live Hearth
# Mail's points at Hearth (docs/mail-integration.md, section 7.5): the
# URL (http://<bridge address>:<port>/remote.php/dav) becomes its
# INBUXA_DAV_URL with INBUXA_DAV_AUTH=passthrough,
# INBUXA_DAV_SCHEDULING=server, INBUXA_DAV_MISSING_FOLDERS=leave and
# INBUXA_DAV_PRIVATE_NETWORK=true. A phone's Exchange account then
# carries calendars and contacts from the Hearth a test serves there
# (TestPhoneExchangeAccountEndToEnd).
#
# With the channel, the server also gets a DNS stand-in (Unbound, on the
# Docker bridge) as its only resolver: it answers for example.net, whose
# SPF allows the bridge's gateway (where connections to the published
# ports come from) and which publishes DMARC, and "no such name" for
# every other name, so the server still reaches nothing outside. Mail
# from an @example.net address sent to MAIL_TEST_MX (port 25, not signed
# in) is then from a sender verified by DMARC, the kind Hearth Mail asks
# Hearth about; the channel's proof sends its spam test there
# (TestMailChannelEndToEnd). Hearth Mail never runs its spam filter on a
# signed-in sender's mail, so submission cannot prove it.
#
# With MAIL_TEST_INTERNET=cloudflare the server can also reach one name,
# api.cloudflare.com (its address looked up here and given to the
# container; every other name still resolves to nothing), for the one
# test of a DNS provider refusing a publish (TestMailAdminDNSFailed,
# mail-dns.spec): Cloudflare's address is fixed in the server, so its
# refusal can only come from Cloudflare (without this the server reaches
# nothing, tries again for some minutes and fails as unreachable). What goes there is a made-up
# token and a made-up name under .test, nothing real. Off by default;
# any other value stops the script.
#
#   scripts/mail-server.sh --check   only the image check below, nothing
#                                    started (scripts/test.sh runs it first,
#                                    before any of its own services)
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
here=$(cd "$(dirname "$0")" && pwd)
image=${MAIL_TEST_IMAGE:-$(tr -d '[:space:]' < "$here/mail-image")}
# The default image and every hearth-mail:* image must be a Hearth Mail
# build, on this machine, with the title label Hearth Mail's
# ci/image.Dockerfile gives it. Without the label the run would quietly
# lose its strict mode (MAIL_TEST_HEARTH_MAIL below) and let mail tests
# skip, so that is a stop too. Checked before anything is started.
title() { docker image inspect -f '{{index .Config.Labels "org.opencontainers.image.title"}}' "$1" 2>/dev/null; }
must=
case "$image" in hearth-mail:*) must=1 ;; esac
[ -z "${MAIL_TEST_IMAGE:-}" ] && must=1
if [ -n "$must" ]; then
  docker image inspect "$image" >/dev/null 2>&1 || {
    echo "mail-server.sh: the mail server image $image is not on this machine." >&2
    echo "  Build it in a Hearth Mail checkout at that commit with ci/build-image.sh (hearth-mail, docs/building.md) and load it here." >&2
    echo "  scripts/mail-image names the default; MAIL_TEST_IMAGE=<image> runs another server on purpose." >&2
    exit 1; }
  [ "$(title "$image")" = "Hearth Mail" ] || {
    echo "mail-server.sh: $image is not labelled a Hearth Mail build (org.opencontainers.image.title is '$(title "$image")')." >&2
    echo "  Build it with Hearth Mail's ci/build-image.sh; MAIL_TEST_IMAGE=<image> runs another server on purpose." >&2
    exit 1; }
fi
[ "${1:-}" = --check ] && { echo "mail-server.sh: $image${must:+ (Hearth Mail)}" >&2; exit 0; }
# How long the start takes, said at the end (README, "Mail": the number to
# compare when the setup changes).
started=$(date +%s%N)
# MAIL_TEST_INTERNET: the one name the server may reach, if any.
internet=()
case "${MAIL_TEST_INTERNET:-}" in
  "") ;;
  cloudflare)
    cf=$(python3 -I -c 'import socket; print(socket.gethostbyname("api.cloudflare.com"))') || {
      echo "mail-server.sh: MAIL_TEST_INTERNET=cloudflare, but api.cloudflare.com did not resolve here" >&2; exit 1; }
    internet=(--add-host "api.cloudflare.com:$cf") ;;
  *) echo "mail-server.sh: MAIL_TEST_INTERNET=${MAIL_TEST_INTERNET}: only 'cloudflare' is known" >&2; exit 1 ;;
esac
# Unique per run, and so every container named after it (<name>-pg,
# -dns, -dc, ...): PIDs repeat between the test machines' job
# containers, which share one Docker.
name=hearth-mailtest-$$-$(head -c 4 /dev/urandom | od -An -tx1 | tr -d ' \n')
# Which server a run was proven against is part of its proof: said on
# stderr (stdout is the settings the caller evals).
echo "mail-server.sh: image $image" >&2
# The server's data on disk in this checkout, never in /tmp (kept in memory
# on Maintainer's server), like scripts/e2e-server.sh's folders.
root=$(cd "$(dirname "$0")/.." && pwd)/.work/mail
mkdir -p "$root"
dir=$(mktemp -d "$root/server.XXXXXX")
mkdir -p "$dir/etc" "$dir/data" && chmod 777 "$dir/etc" "$dir/data"
boot=$(head -c 18 /dev/urandom | base64 | tr -d '/+=')
nsname=
fail() { echo "mail-server.sh: $*" >&2; docker logs "$name" 2>&1 | tail -20 >&2; docker rm -f "$name" "$name-pg" "$name-console" "$name-gate" "$name-dns" "$name-dc" "$name-qd" ${nsname:+"$nsname"} >/dev/null 2>&1; rm -rf "$dir"; exit 1; }

# The store, started first so its first-start setup (initdb) runs while
# the mail server boots; waited for just before the bootstrap names it.
# On the default bridge like the server, reached by its address (the
# bridge has no names), published nowhere. Data in memory: a throwaway
# that goes with its container. The password is made for this run.
pgimage=postgres:16-alpine@sha256:0cefaabd882e42bcb2a2f3dc56d3ce4770560ba62fd7f197f1a2e008fd5731ab
pgpass=$(head -c 18 /dev/urandom | base64 | tr -d '/+=')
docker run -d --name "$name-pg" --memory 1g --shm-size 256m --tmpfs /var/lib/postgresql/data \
  -e POSTGRES_DB=inbuxa -e POSTGRES_USER=inbuxa -e POSTGRES_PASSWORD="$pgpass" "$pgimage" >/dev/null || fail "PostgreSQL did not start"
pghost=$(docker inspect -f '{{(index .NetworkSettings.Networks "bridge").IPAddress}}' "$name-pg" || true)
[ -n "$pghost" ] || fail "PostgreSQL has no address on the bridge"
# Over TCP, not the socket: the image's first start runs a temporary
# server on the socket only, then restarts; TCP answers only after that.
pgready() {
  for _ in $(seq 1 120); do docker exec "$name-pg" pg_isready -q -h 127.0.0.1 -U inbuxa -d inbuxa && return; sleep 0.25; done
  fail "PostgreSQL never became ready"
}

# MAIL_TEST_BIND: the address to serve on (default 127.0.0.1). The speed
# benchmark uses the Docker bridge's address, so a reference server in a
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

# The channel to a Hearth (see the top): both settings or neither, the key
# file mounted read-only where the server is told to read it.
channel=()
if [ -n "${MAIL_TEST_HEARTH_URL:-}" ] || [ -n "${MAIL_TEST_HEARTH_KEY:-}" ]; then
  [ -n "${MAIL_TEST_HEARTH_URL:-}" ] && [ -n "${MAIL_TEST_HEARTH_KEY:-}" ] || { rm -rf "$dir"; echo "mail-server.sh: MAIL_TEST_HEARTH_URL and MAIL_TEST_HEARTH_KEY go together" >&2; exit 1; }
  [ -r "$MAIL_TEST_HEARTH_KEY" ] || { rm -rf "$dir"; echo "mail-server.sh: MAIL_TEST_HEARTH_KEY: cannot read $MAIL_TEST_HEARTH_KEY" >&2; exit 1; }
  channel=(-e INBUXA_HEARTH_URL="$MAIL_TEST_HEARTH_URL" -e INBUXA_HEARTH_KEY_FILE=/run/hearth-channel-key
    -v "$(realpath "$MAIL_TEST_HEARTH_KEY"):/run/hearth-channel-key:ro")
fi

# The bridge to Hearth's DAV (see the top): only beside the channel, as
# its passthrough sign-in is Hearth's app passwords, which only the
# channel checks.
dav=()
if [ -n "${MAIL_TEST_HEARTH_DAV_URL:-}" ]; then
  [ ${#channel[@]} -gt 0 ] || { rm -rf "$dir"; echo "mail-server.sh: MAIL_TEST_HEARTH_DAV_URL needs MAIL_TEST_HEARTH_URL and MAIL_TEST_HEARTH_KEY" >&2; exit 1; }
  dav=(-e INBUXA_DAV_URL="$MAIL_TEST_HEARTH_DAV_URL" -e INBUXA_DAV_AUTH=passthrough -e INBUXA_DAV_SCHEDULING=server
    -e INBUXA_DAV_MISSING_FOLDERS=leave -e INBUXA_DAV_PRIVATE_NETWORK=true)
fi

# Hearth's address as the server sees it: the bridge's gateway, where
# connections to the published ports come from (Hearth runs on the host
# here). The setup below makes it an allowed address (x:AllowedIp), as
# the live role does for Hearth's container, so Hearth's retries for
# removed mailboxes never block it; the waits of each account still apply.
gateway=$(docker network inspect bridge -f '{{(index .IPAM.Config 0).Gateway}}')
[ -n "$gateway" ] || fail "the Docker bridge has no gateway address"

# The resolver: none (127.0.0.1, where nothing answers), or with the
# channel the DNS stand-in described at the top.
resolver=127.0.0.1
if [ ${#channel[@]} -gt 0 ]; then
  cat > "$dir/unbound.conf" <<UNBOUND
server:
    do-daemonize: no
    username: ""
    chroot: ""
    pidfile: ""
    logfile: ""
    use-syslog: no
    directory: "/tmp"
    interface: 0.0.0.0
    port: 53
    access-control: 0.0.0.0/0 allow
    do-ip6: no
    module-config: "iterator"
    # Every name but the test zone: "no such name" at once.
    local-zone: "." static
    local-zone: "example.net." static
    local-data: 'example.net. 60 IN TXT "v=spf1 ip4:$gateway -all"'
    local-data: '_dmarc.example.net. 60 IN TXT "v=DMARC1; p=reject"'
    local-data: "client.example.net. 60 IN A $gateway"
    local-data-ptr: "$gateway client.example.net."
UNBOUND
  chmod 644 "$dir/unbound.conf"
  docker run -d --name "$name-dns" --user 101:102 --sysctl net.ipv4.ip_unprivileged_port_start=53 --read-only --tmpfs /tmp \
    --cap-drop ALL --memory 64m -v "$dir/unbound.conf:/etc/unbound/unbound.conf:ro" \
    klutchell/unbound:v1.26.2@sha256:de8e624f84337bdb2d16540c0b203d5df2a981180421cb50ab4212b67542d8b4 >/dev/null || fail "the DNS stand-in did not start"
  resolver=$(docker inspect -f '{{(index .NetworkSettings.Networks "bridge").IPAddress}}' "$name-dns" || true)
  [ -n "$resolver" ] || fail "the DNS stand-in has no address"
fi

# Both names: Hearth Mail and Inbuxa read INBUXA_*, Stalwart STALWART_*.
run() {
  docker rm -f "$name" >/dev/null 2>&1 || true
  docker run -d --name "$name" --dns "$resolver" --add-host github.com:127.0.0.1 \
    --add-host objects.githubusercontent.com:127.0.0.1 \
    -p $bind:$port:8080 -p $bind:$smtp:587 -p $bind:$imap:143 -p $bind:$mx:25 \
    -e INBUXA_PUBLIC_URL="http://$bind:$port" -e STALWART_PUBLIC_URL="http://$bind:$port" \
    -v "$dir/etc:/etc/inbuxa" -v "$dir/etc:/etc/stalwart" -v "$dir/data:/var/lib/inbuxa" -v "$dir/data:/var/lib/stalwart" \
    "${channel[@]}" "${dav[@]}" "${internet[@]}" "$@" "$image" >/dev/null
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
pgready
admin=$(python3 -I "$(dirname "$0")/mailtest/setup.py" bootstrap "http://$bind:$port" "$boot" "$pghost" "$pgpass") || fail "bootstrap failed"
# JMAP takes passwords as well as tokens only with this switch (inbuxa's
# live server has it too: INBUXA_HTTP_BASIC_AUTH=all).
run -e INBUXA_HTTP_BASIC_AUTH=all -e STALWART_HTTP_BASIC_AUTH=all
redirects=${MAIL_TEST_REDIRECTS:-http://localhost:${E2E_PORT:-18930}/api/v1/mail/oauth/callback}
out=$(python3 -I "$(dirname "$0")/mailtest/setup.py" populate "http://$bind:$port" "$admin" "$redirects" "$gateway") || fail "setup failed"
# A Hearth Mail build (its image's title; ci/image.Dockerfile there) has
# every part the tests use, or this run is not the proof it is taken for.
hearthmail=
if [ "$(title "$image")" = "Hearth Mail" ]; then
  hearthmail=$image
  case "$out" in *"MAIL_TEST_OAUTH_CLIENT= "*) fail "Hearth Mail registered no OAuth client" ;; esac
  case "$out" in *"MAIL_TEST_ADMIN_TOKEN=''"*) fail "Hearth Mail gave no API key" ;; esac
  case "$out" in *plain-listeners*) ;; *) fail "Hearth Mail made no plain IMAP and submission listeners" ;; esac
  case "$out" in *allowed-hearth*) ;; *) fail "Hearth Mail did not take Hearth's address ($gateway) as allowed" ;; esac
fi
# Only Hearth Mail lets Hearth sign its console in.
[ -n "${MAIL_TEST_CONSOLE:-}" ] && [ -z "$hearthmail" ] && fail "MAIL_TEST_CONSOLE=1 needs a Hearth Mail build; $image is not one"
# The new listeners open on a restart.
run -e INBUXA_HTTP_BASIC_AUTH=all -e STALWART_HTTP_BASIC_AUTH=all "${console[@]}"
containers="$name $name-pg"
[ ${#channel[@]} -gt 0 ] && containers="$containers $name-dns"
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
  containers="$containers $name-console $name-gate"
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
# With a Hearth Mail image, a throwaway DNS server too
# (scripts/mailtest/dns.sh), for the tests of the DNS records the mail
# server publishes and removes: only Hearth Mail keeps the list of what it
# published. MAIL_TEST_DNS_SERVER is its address for the mail server,
# MAIL_TEST_DNS_QUERY for the tests (TCP), MAIL_TEST_DNS_ZONES its zones,
# MAIL_TEST_DNS_CONTAINER its container (tests change a zone with nsupdate
# there, as someone at the provider would).
# (The image, internetsystemsconsortium/bind9:9.20, is named here too: the
# test machines are given this server's copy of the images named here.)
if [ -n "$hearthmail" ]; then
  # A name of its own: PIDs repeat between the test machines' job
  # containers, and a name taken by another run's container (left or
  # running) would stop this one, or, removed first, stop that run.
  nsname=$name-dns-$(head -c 4 /dev/urandom | od -An -tx1 | tr -d ' \n')
  ns=$("$(dirname "$0")/mailtest/dns.sh" "$nsname" "$dir" "$bind") || fail "the DNS server did not start"
  eval "$ns"
  containers="$containers $nsname"
  echo "export MAIL_TEST_DNS_SERVER=$DNS_SERVER MAIL_TEST_DNS_QUERY=$DNS_QUERY MAIL_TEST_DNS_KEY_NAME=$DNS_KEY_NAME MAIL_TEST_DNS_KEY=$DNS_KEY MAIL_TEST_DNS_ZONES='$DNS_ZONES' MAIL_TEST_DNS_CONTAINER=$nsname"
fi
echo "export MAIL_TEST_CONTAINER='$containers' MAIL_TEST_DIR=$dir"
echo "mail-server.sh: $image on PostgreSQL ready after $(( ($(date +%s%N) - started) / 1000000 )) ms" >&2
# Where the server was told Hearth's channel is, for the test that serves it.
[ ${#channel[@]} -gt 0 ] && echo "export MAIL_TEST_HEARTH_URL=$MAIL_TEST_HEARTH_URL MAIL_TEST_HEARTH_KEY=$(realpath "$MAIL_TEST_HEARTH_KEY")"
[ ${#dav[@]} -gt 0 ] && echo "export MAIL_TEST_HEARTH_DAV_URL=$MAIL_TEST_HEARTH_DAV_URL"
[ -n "$hearthmail" ] && echo "export MAIL_TEST_HEARTH_MAIL=$hearthmail"
echo "export MAIL_TEST_JMAP_URL=http://$bind:$port MAIL_TEST_MX=$bind:$mx MAIL_TEST_REDIRECTS='$redirects'"
# IMAP and submission only where the plain listeners were made.
case "$out" in *plain-listeners*) echo "export MAIL_TEST_SMTP=$bind:$smtp MAIL_TEST_IMAP=$bind:$imap" ;; esac
echo "$out"
