#!/usr/bin/env bash
# Start a throwaway DNS server for the tests of automatic DNS publishing:
# BIND, primary for a few made-up zones under .test, that takes RFC 2136
# updates signed with one TSIG key made here for this run. Hearth Mail
# publishes a domain's records into it and removes them again exactly as
# it would at a real provider, so the tests see the zone change. Never a
# real provider, never a real token.
#
#   scripts/mailtest/dns.sh NAME DIR [BIND]
#
# DIR is a folder of this run (its config and zones go there); BIND is the
# address the query port is published on (default 127.0.0.1). Prints, for
# eval:
#   DNS_SERVER   the server's address on Docker's bridge: what the mail
#                server (another container) sends its updates to
#   DNS_QUERY    host:port the tests ask, over TCP
#   DNS_KEY_NAME, DNS_KEY   the TSIG key (hmac-sha256, base64)
#   DNS_ZONES    the zones, space-separated: each test takes its own, as
#                a domain of that name (the zone is the domain)
# Removing the container (docker rm -f NAME) and DIR removes everything.
set -euo pipefail
name=${1:?container name}
dir=${2:?folder}
bind=${3:-127.0.0.1}
fail() { echo "dns.sh: $*" >&2; docker logs "$name" 2>&1 | tail -20 >&2; docker rm -f "$name" >/dev/null 2>&1; exit 1; }

# Six zones: two for the Go tests, two for each browser project (desktop,
# phone), which run side by side on one mail server.
zones="dns1.test dns2.test dns3.test dns4.test dns5.test dns6.test"
key=$(head -c 32 /dev/urandom | base64)
mkdir -p "$dir/dns"
{
  echo "key \"hearth-test\" { algorithm hmac-sha256; secret \"$key\"; };"
  echo 'options { directory "/var/cache/bind"; listen-on { any; }; listen-on-v6 { none; }; recursion no; dnssec-validation no; };'
  for z in $zones; do
    echo "zone \"$z\" { type primary; file \"/var/lib/bind/$z.db\"; update-policy { grant hearth-test zonesub ANY; }; };"
    # The zone's start: the records every zone has, nothing of the mail server's.
    printf '$TTL 60\n@ IN SOA ns.%s. hostmaster.%s. 1 3600 600 86400 60\n@ IN NS ns.%s.\nns IN A 127.0.0.1\n' "$z" "$z" "$z" > "$dir/dns/$z.db"
  done
} > "$dir/dns/named.conf"
# BIND runs as its own user and writes its journal beside each zone.
chmod 777 "$dir/dns" && chmod 666 "$dir/dns"/*

docker run -d --name "$name" -p "$bind::53/tcp" \
  -v "$dir/dns/named.conf:/etc/bind/named.conf:ro" -v "$dir/dns:/var/lib/bind" \
  internetsystemsconsortium/bind9:9.20 -g -c /etc/bind/named.conf >/dev/null
port=$(docker port "$name" 53/tcp | grep -F "$bind:" | head -1 | sed 's/.*://')
ip=$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$name")
# Ready when it answers for the first zone (dig is in the image).
for _ in $(seq 1 60); do
  docker exec "$name" dig +short +tcp @127.0.0.1 SOA dns1.test 2>/dev/null | grep -q hostmaster && break
  sleep 0.5
done
docker exec "$name" dig +short +tcp @127.0.0.1 SOA dns1.test 2>/dev/null | grep -q hostmaster || fail "it never answered"
[ -n "$ip" ] || fail "no address on Docker's bridge"
echo "export DNS_SERVER=$ip DNS_QUERY=$bind:$port DNS_KEY_NAME=hearth-test DNS_KEY=$key DNS_ZONES='$zones'"
