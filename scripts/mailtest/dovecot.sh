#!/usr/bin/env bash
# Start a throwaway Dovecot for the IMAP tests, with an SMTP server in
# front of its LMTP (scripts/mailtest/smtpsink), so a mailbox there can
# both send and receive. Any address signs in with the password "pass"
# (internal/imapjmap/testdata/dovecot.conf); its mailbox and the Sent,
# Drafts, Trash, Junk and Archive folders are made on first sign-in.
#
#   scripts/mailtest/dovecot.sh NAME [BIND]
#
# BIND is the address the ports are published on (default 127.0.0.1).
# Prints, for eval:
#   DOVECOT_IMAP, DOVECOT_SMTP, DOVECOT_LMTP, DOVECOT_SIEVE  host:port
# Removing the container (docker rm -f NAME) removes everything, the
# SMTP server included: it runs inside it.
#
# Dovecot replaced GreenMail here (2026-11-24): GreenMail busy-looped on
# connections clients had closed, up to several cores per test run.
set -euo pipefail
name=${1:?container name}
bind=${2:-127.0.0.1}
root=$(cd "$(dirname "$0")/../.." && pwd)
fail() { echo "dovecot.sh: $*" >&2; docker logs "$name" 2>&1 | tail -20 >&2; docker rm -f "$name" >/dev/null 2>&1; exit 1; }

# The SMTP server, built static so it runs in Dovecot's image as it is.
# Built on disk in the checkout, never in /tmp (kept in memory here).
mkdir -p "$root/.work/scratch"
bin=$(mktemp -d "$root/.work/scratch/smtpsink.XXXXXX")
trap 'rm -rf "$bin"' EXIT
(cd "$root" && CGO_ENABLED=0 GOTOOLCHAIN=auto go build -o "$bin/smtpsink" ./scripts/mailtest/smtpsink)

docker run -d --name "$name" -p "$bind::143" -p "$bind::2525" -p "$bind::24" -p "$bind::4190" \
  -v "$root/internal/imapjmap/testdata/dovecot.conf:/etc/dovecot/dovecot.conf:ro" \
  dovecot/dovecot:2.3.21.1 >/dev/null
docker cp "$bin/smtpsink" "$name:/usr/local/bin/smtpsink" >/dev/null
docker exec -d "$name" /usr/local/bin/smtpsink -listen 0.0.0.0:2525 -lmtp 127.0.0.1:24

port() { docker port "$name" "$1/tcp" | grep -F "$bind:" | head -1 | sed 's/.*://'; }
imap=$(port 143) smtp=$(port 2525) lmtp=$(port 24) sieve=$(port 4190)
# Ready when each service has greeted (a greeting is a full line; Dovecot
# and the SMTP server both close cleanly when the client then goes).
greets() { timeout 2 bash -c "exec 3<>/dev/tcp/$bind/$1 && head -c 3 <&3" 2>/dev/null | grep -q .; }
for p in "$imap" "$smtp" "$lmtp" "$sieve"; do
  for _ in $(seq 1 60); do greets "$p" && continue 2; sleep 0.5; done
  fail "port $p never greeted"
done
echo "export DOVECOT_IMAP=$bind:$imap DOVECOT_SMTP=$bind:$smtp DOVECOT_LMTP=$bind:$lmtp DOVECOT_SIEVE=$bind:$sieve"
