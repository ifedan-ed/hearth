#!/usr/bin/env bash
# The mail speed comparison's servers (README.md, "Mail"): a throwaway
# Hearth Mail (scripts/mail-server.sh's default) with test mailboxes, test1's Inbox filled with 302 messages
# (mailbox.py), and a throwaway Nextcloud 31 (nextcloud.sh) with Tidings
# (from /srv/tidings) and Nextcloud Mail, both connected to
# that mailbox: Tidings over JMAP as a password account on its main
# server (so its first-screen preload runs as on live), Nextcloud Mail
# over IMAP and SMTP with STARTTLS (the test server's certificate is its
# own, so Nextcloud Mail is told not to check it). Nothing here touches a
# live server or mailbox.
#
#   scripts/bench/mail.sh up      start and fill everything; writes $dir/env
#   scripts/bench/mail.sh down    remove everything
#
# The mail server listens on the Docker bridge's address, so the
# Nextcloud container and a Hearth on the host reach it at one URL.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../.." && pwd)
dir=${BENCH_MAIL_DIR:-/srv/hearth-bench/mail}
nc=hearth-bench-ncmail
ncport=${BENCH_NC_PORT:-18941}
tidings=${TIDINGS_DIR:-/srv/tidings}
export BENCH_NC_NAME=$nc BENCH_NC_PORT=$ncport BENCH_DATA=$dir/files BENCH_PASS_FILE=$dir/nc-password

case "${1:-}" in
down)
  "$here/nextcloud.sh" down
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

mkdir -p "$dir/files"
chmod 700 "$dir"
bridge=$(ip -4 -o addr show docker0 | awk '{print $4}' | cut -d/ -f1)
MAIL_TEST_BIND=$bridge "$root/scripts/mail-server.sh" > "$dir/env"
# shellcheck disable=SC1091
. "$dir/env"
user=${MAIL_TEST_USERS%% *}
email=${user%%:*} pass=${user#*:}
python3 -I "$here/mailbox.py" "$MAIL_TEST_JMAP_URL" "$user" 300

BENCH_NC_APPS=mail "$here/nextcloud.sh" up >/dev/null
occ() { docker exec -u www-data $nc php occ "$@"; }
occ app:disable firstrunwizard >/dev/null 2>&1 || true
# Both apps reach the mail server on the Docker bridge: a private address.
occ config:system:set allow_local_remote_servers --value true --type boolean >/dev/null

# Tidings as its deploy.sh installs it (its front end built if missing).
if [ ! -f "$tidings/js/tidings-main.mjs" ]; then
  (cd "$tidings" && /usr/local/bin/loadwait npm ci && /usr/local/bin/loadwait npx vite build)
fi
docker exec $nc mkdir -p /var/www/html/custom_apps/tidings
for d in appinfo lib templates img js css LICENSE; do docker cp "$tidings/$d" $nc:/var/www/html/custom_apps/tidings/; done
docker exec $nc chown -R www-data:www-data /var/www/html/custom_apps/tidings
occ app:enable tidings >/dev/null
occ config:app:set tidings jmap_url --value="$MAIL_TEST_JMAP_URL" >/dev/null
docker cp "$here/tidings-account.php" $nc:/tmp/tidings-account.php
docker exec -u www-data -e TG_SERVER="$MAIL_TEST_JMAP_URL" -e TG_USER="$email" -e TG_PASS="$pass" $nc php /tmp/tidings-account.php >/dev/null

# Nextcloud Mail over IMAP and SMTP, then its first sync, timed: a new
# account in Nextcloud Mail has no inbox to show until it is done.
occ config:system:set app.mail.verify-tls-peer --value false --type boolean >/dev/null
occ mail:account:create bench "Test One" "$email" "$bridge" "${MAIL_TEST_IMAP#*:}" tls "$email" "$pass" \
  "$bridge" "${MAIL_TEST_SMTP#*:}" tls "$email" "$pass" >/dev/null
start=$(date +%s.%N)
occ mail:account:sync 1 >/dev/null
end=$(date +%s.%N)
python3 -c "print(f'Nextcloud Mail first sync: {$end - $start:.2f} s')"
echo "export NC_URL=http://localhost:$ncport NC_USER=bench NC_PASS_FILE=$dir/nc-password" >> "$dir/env"
echo "servers up; settings in $dir/env"
