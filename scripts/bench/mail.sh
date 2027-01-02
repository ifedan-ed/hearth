#!/usr/bin/env bash
# The mail benchmark's server (docs/features.md, "Mail"): a throwaway Hearth
# Mail (scripts/mail-server.sh's default) with test mailboxes, test1's
# Inbox filled with 302 messages (mailbox.py). Nothing here touches a live
# server or mailbox.
#
#   scripts/bench/mail.sh up      start and fill everything; writes $dir/env
#   scripts/bench/mail.sh down    remove everything
#
# The mail server listens on the Docker bridge's address, so a Hearth on the
# host or in a container reaches it at one URL.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../.." && pwd)
dir=${BENCH_MAIL_DIR:-/srv/hearth-bench/mail}

case "${1:-}" in
down)
  if [ -f "$dir/env" ]; then
    # shellcheck disable=SC1091
    . "$dir/env"
    # A list (the server and its PostgreSQL at least): split on purpose.
    # shellcheck disable=SC2086
    docker rm -f $MAIL_TEST_CONTAINER >/dev/null 2>&1 || true
    rm -rf "$MAIL_TEST_DIR"
  fi
  rm -rf "$dir"
  exit 0 ;;
up) ;;
*) echo "usage: $0 up|down"; exit 2 ;;
esac

mkdir -p "$dir"
chmod 700 "$dir"
bridge=$(ip -4 -o addr show docker0 | awk '{print $4}' | cut -d/ -f1)
# Hearth Mail starts only with a Hearth to ask (mail-server.sh): an address
# with nothing behind it is enough, since the front beside it knows the test
# mailboxes' passwords.
port=$(python3 -I -c 'import socket, sys; s = socket.socket(); s.bind((sys.argv[1], 0)); print(s.getsockname()[1])' "$bridge")
head -c 32 /dev/urandom | base64 | tr -d '/+=\n' > "$dir/channel-key"
chmod 644 "$dir/channel-key"
MAIL_TEST_HEARTH_URL=http://$bridge:$port MAIL_TEST_HEARTH_KEY=$dir/channel-key MAIL_TEST_BIND=$bridge "$root/scripts/mail-server.sh" > "$dir/env"
# shellcheck disable=SC1091
. "$dir/env"
user=${MAIL_TEST_USERS%% *}
python3 -I "$here/mailbox.py" "$MAIL_TEST_JMAP_URL" "$user" 300
echo "server up; settings in $dir/env"
