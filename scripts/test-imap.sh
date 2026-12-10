#!/usr/bin/env bash
# Run internal/imapjmap's tests against a real IMAP server in a throwaway
# container, on 127.0.0.1 only, removed afterwards: Dovecot (CONDSTORE,
# SPECIAL-USE folders, LMTP delivery, ManageSieve with Pigeonhole) with an
# SMTP server in front of its LMTP for sending between test accounts
# (scripts/mailtest/dovecot.sh). Never a real mailbox.
#
#   scripts/test-imap.sh               the package's tests
#   scripts/test-imap.sh -run Watch    anything `go test` takes
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
cd "$(dirname "$0")/.."
export GOTOOLCHAIN=auto
dc=hearth-imaptest-dc-$$
trap 'docker rm -f "$dc" >/dev/null 2>&1 || true' EXIT
eval "$(scripts/mailtest/dovecot.sh "$dc")"
export IMAPTEST_DC_IMAP=$DOVECOT_IMAP IMAPTEST_DC_SMTP=$DOVECOT_SMTP IMAPTEST_DC_SIEVE=$DOVECOT_SIEVE IMAPTEST_DC_LMTP=$DOVECOT_LMTP
/usr/local/bin/loadwait go test -count=1 ${IMAPTEST_RACE--race} ./internal/imapjmap/ "$@"
