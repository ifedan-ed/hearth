#!/usr/bin/env bash
# Start a hearth for the Playwright tests (web/playwright.config.ts runs
# this): built from this checkout with the web app inside, on localhost,
# against the throwaway Postgres and Valkey named by TEST_DATABASE_URL and
# TEST_VALKEY_URL (scripts/test.sh --keep starts them; CI has them as
# services). The database is emptied first and an admin "admin" made, with
# the password in E2E_ADMIN_PASSWORD.
set -euo pipefail
cd "$(dirname "$0")/.."
export GOTOOLCHAIN=auto
: "${TEST_DATABASE_URL:?}" "${TEST_VALKEY_URL:?}" "${E2E_ADMIN_PASSWORD:?}"
port=${E2E_PORT:-18930}
export E2E_PORT="$port"

# Read only a listener's own readiness file. A helper that failed to
# bind must fail startup immediately, even if another server answers.
wait_listener() {
  local name=$1 pid=$2 file=$3
  until [ -s "$file" ]; do
    kill -0 "$pid" 2>/dev/null || { echo "e2e-server: $name stopped during startup" >&2; return 1; }
    sleep 0.1
  done
}
# The server's folder (the binary, the master key, the files people upload
# in the tests) lives on disk in this checkout, never in /tmp: /tmp is kept
# in memory on Maintainer's server, and a test server that is killed outright
# cannot run its EXIT trap, so its folder stays. On 2026-11-24, 159 such
# folders held 9.4 GB of memory and every heavy job on the server was
# paused. E2E_WORK_ROOT names another place.
root=${E2E_WORK_ROOT:-$PWD/.work/e2e}
mkdir -p "$root"
# Folders left by servers that were killed: older than three hours and
# with no process still running from them.
for old in "$root"/server.*; do
  [ -d "$old" ] || continue
  [ -n "$(find "$old" -maxdepth 0 -mmin +180)" ] || continue
  pgrep -f "^$old/hearth " >/dev/null 2>&1 && continue
  rm -rf "$old"
done
work=$(mktemp -d "$root/server.XXXXXX")
trap '[ -z "${recorder:-}" ] || docker rm -f "$recorder" >/dev/null 2>&1; rm -rf "$work"; for p in ${relay_pid:-} ${registry_pid:-} ${standin_pid:-} ${clamd_pid:-} ${tsa_pid:-} ${translate_pid:-} ${livekit_pid:-} ${immich_pid:-} ${archivebox_pid:-} ${telegram_pid:-}; do kill "$p" 2>/dev/null; done; true' EXIT
go build -o "$work/hearth" ./cmd/hearth
# The jail, beside the binary as in the image (cmd/hearth-jail): it
# confines Typst and sets every engine's limits before it starts.
CGO_ENABLED=0 go build -o "$work/hearth-jail" ./cmd/hearth-jail
head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n' > "$work/master.key"

# A clean start: drop everything the last run left.
go run ./scripts/resetdb "$TEST_DATABASE_URL" "$TEST_VALKEY_URL"

# E2E_PUBLIC_URL: when a proxy in front (the speed comparison's Caddy,
# compressing as live) is where browsers come in.
export PUBLIC_URL="${E2E_PUBLIC_URL:-http://localhost:$port}" LISTEN="127.0.0.1:$port" DATABASE_URL="$TEST_DATABASE_URL" VALKEY_URL="$TEST_VALKEY_URL"
export MASTER_KEY_FILE="$work/master.key" STORAGE=local STORAGE_DIR="$work/files" SYNC_LINEAGE_DIR="$work/lineage" LOG_LEVEL=warn
# Video poster frames and Talk's video stickers: the image's static
# ffmpeg, when scripts/build-image-engine.sh has put it beside the picture
# engine. ffmpeg runs only in the jail, which lets it read no shared
# library, so a machine's own ffmpeg will not do; without the image's,
# videos get no poster frame.
if [ -x imageops/bin/ffmpeg ]; then export FFMPEG_PATH="$PWD/imageops/bin/ffmpeg"; fi
# A server folder admins may mount (the external storage tests).
ext=${E2E_EXTERNAL:-$work/external}
mkdir -p "$ext/media" && printf 'la la' > "$ext/media/song.txt"
export EXTERNAL_LOCAL_ROOTS="$ext"
# The native app builds' folder (empty).
export APP_RELEASES_DIR=$work/app-releases
# Many sign-ins from one address in a short run.
export SIGNIN_FAILURES_PER_IP=10000
# Talk on, with the sealed copy as live has it (web/e2e/talk.spec.ts).
export TALK=true TALK_SEALED_COPY_DEFAULT=true
# A stand-in GIPHY key: the page then allows GIPHY's hosts, and talk.spec
# answers GIPHY's API and media itself (page.route); nothing reaches GIPHY.
export GIPHY_API_KEY=e2e-giphy-standin
# plugNmeet configured, at a server that is not there: booking pages and
# events make its meetings and links (web/e2e/bookings.spec.ts), which ask
# the server nothing until someone joins; the specs that join answer for it.
printf 'e2e-plugnmeet' > "$work/plugnmeet-key"
printf 'e2e-plugnmeet-secret-of-the-test-server' > "$work/plugnmeet-secret"
export PLUGNMEET_URL=https://plugnmeet.hearth.invalid PLUGNMEET_API_KEY_FILE="$work/plugnmeet-key" PLUGNMEET_API_SECRET_FILE="$work/plugnmeet-secret"
# E2E_CALLS=1: Talk's calls through a real LiveKit, the deploy's own
# binary (scripts/fetch-livekit.sh) run as a process on the free ports
# web/playwright.config.ts chose: signalling, ICE over TCP and one UDP
# port, all on 127.0.0.1, its webhooks to this server
# (web/e2e/talk-calls.spec.ts).
if [ -n "${E2E_CALLS_PORT:-}" ]; then
  [ -x .work/bin/livekit-server ] || scripts/fetch-livekit.sh >/dev/null
  # LiveKit keeps its SIP trunks and dispatch rules in Redis, including
  # when the test supplies the caller itself. Use a separate database
  # on this run's throwaway Valkey. resetdb checked the URL above.
  calls_redis=$(node -e '
    const url = new URL(process.env.TEST_VALKEY_URL)
    const db = Number(url.pathname.slice(1)) === 1 ? 2 : 1
    process.stdout.write(JSON.stringify({
      address: url.hostname + ":" + (url.port || 6379), db,
      username: decodeURIComponent(url.username), password: decodeURIComponent(url.password)
    }))
  ')
  # The deploy's own, or others being tried (calls-slow.spec.ts).
  calls_cc=$(cat web/e2e/livekit-cc.yaml 2>/dev/null || printf '    enabled: true\n    allow_pause: true')
  cat > "$work/livekit.yaml" <<YAML
port: $E2E_CALLS_PORT
bind_addresses: ["127.0.0.1"]
redis: $calls_redis
rtc:
  tcp_port: $E2E_CALLS_TCP_PORT
  udp_port: $E2E_CALLS_UDP_PORT
  node_ip: 127.0.0.1
  use_external_ip: false
  enable_loopback_candidate: true
  congestion_control:
$calls_cc
keys:
  e2e-calls: $E2E_CALLS_SECRET
webhook:
  api_key: e2e-calls
  urls: ["http://127.0.0.1:$port/api/v1/talk/calls/hook"]
room:
  empty_timeout: 10
  departure_timeout: 5
  # The deploy's codecs (deploy/livekit/livekit.yaml): no audio/red.
  enabled_codecs: [{mime: audio/opus}, {mime: audio/PCMU}, {mime: audio/PCMA}, {mime: video/VP8}, {mime: video/H264}, {mime: video/VP9}, {mime: video/AV1}, {mime: video/H265}, {mime: video/rtx}]
logging:
  level: warn
YAML
  .work/bin/livekit-server --config "$work/livekit.yaml" &
  livekit_pid=$!
  until curl -fsS "http://127.0.0.1:$E2E_CALLS_PORT/" >/dev/null 2>&1; do
    kill -0 "$livekit_pid" || { echo "e2e-server: LiveKit stopped during startup" >&2; exit 1; }
    sleep 0.1
  done
  # E2E_CALLS_RELAY_PORT: calls-speed.spec.ts's relay in front of the
  # signalling, where the pages come in.
  export CALLS_LIVEKIT_URL=ws://127.0.0.1:${E2E_CALLS_RELAY_PORT:-$E2E_CALLS_PORT} CALLS_LIVEKIT_API_URL=http://127.0.0.1:$E2E_CALLS_PORT
  export CALLS_LIVEKIT_KEY=e2e-calls CALLS_LIVEKIT_SECRET=$E2E_CALLS_SECRET
  # E2E_RECORDER=1 (web/recorder.config.ts): calls recorded by LiveKit's
  # real recorder, the deploy's image, in a container on the host's network
  # as deployed (web/e2e/talk-recording.spec.ts). It writes as a user of its
  # own in the shared folder, which is open to it.
  if [ "${E2E_RECORDER:-}" = 1 ]; then
    mkdir "$work/recordings"
    chmod 777 "$work/recordings"
    recorder=hearth-e2e-recorder-$E2E_RECORDER_PORT
    docker rm -f "$recorder" >/dev/null 2>&1 || true
    docker run -d --name "$recorder" --network host -v "$work/recordings:$work/recordings" -e EGRESS_CONFIG_BODY="
api_key: e2e-calls
api_secret: $E2E_CALLS_SECRET
ws_url: ws://127.0.0.1:$E2E_CALLS_PORT
insecure: true
redis: $calls_redis
template_port: $E2E_RECORDER_PORT
cpu_cost: {room_composite_cpu_cost: 0.1, max_cpu_utilization: 1}
logging: {level: info}
" "$(sed -n 's/^FROM //p' deploy/egress/Dockerfile)" >/dev/null
    export CALLS_RECORDINGS_DIR=$work/recordings
  fi
fi
# The real LiteLLM, when a key file for it is given: Dictate's tests
# (e2e/dictate.spec.ts, a few seconds of speech) and search by meaning.
if [ -n "${E2E_LITELLM_KEY_FILE:-}" ]; then
  export LITELLM_URL=${E2E_LITELLM_URL:-http://127.0.0.1:4000} LITELLM_KEY_FILE=$E2E_LITELLM_KEY_FILE
# Or the stand-in model (scripts/standin-llm) for the Copilot's tests
# (e2e/copilot.spec.ts): fixed answers, streamed a word at a time.
elif [ -n "${E2E_COPILOT_STANDIN:-}" ]; then
  go build -o "$work/standin" ./scripts/standin-llm
  "$work/standin" "127.0.0.1:${E2E_STANDIN_PORT:-0}" "$work/standin.port" &
  standin_pid=$!
  wait_listener standin-llm "$standin_pid" "$work/standin.port"
  sport=$(<"$work/standin.port")
  printf 'standin-key' > "$work/standin.key"
  until curl -fsS -H 'Authorization: Bearer standin-key' "http://127.0.0.1:$sport/model/info" >/dev/null 2>&1; do
    kill -0 "$standin_pid" 2>/dev/null || { echo "e2e-server: standin-llm stopped during startup" >&2; exit 1; }
    sleep 0.1
  done
  export LITELLM_URL=http://127.0.0.1:$sport LITELLM_KEY_FILE=$work/standin.key
  E2E_COPILOT_MODEL=${E2E_COPILOT_MODEL:-standin}
fi
# Uploads from a link (web/e2e/link-upload.spec.ts): the spec's own file
# server is on 127.0.0.1, which only this switch lets the fetcher reach.
export FILES_LINK_ALLOW_PRIVATE=true
# Sharing with other servers (web/e2e/sharing-servers.spec.ts): the spec
# stands in for the other server, on 127.0.0.1 over http.
export FEDERATION_ALLOW_INSECURE=true
# Notes' Save a web page and clipped pictures: the test's own site.
export NOTES_CLIP_ALLOW_PRIVATE=true
# People's own storage and backup targets (web/e2e/personal-backups.spec.ts):
# the throwaway WebDAV server is on 127.0.0.1 too.
export EXTERNAL_OWN_ALLOW_PRIVATE=true
# Mail tests: the throwaway mail server (scripts/mail-server.sh) is on
# 127.0.0.1, which only this switch lets Hearth reach; its registered
# OAuth client is named for its issuer.
if [ -n "${MAIL_TEST_JMAP_URL:-}" ]; then
  export MAIL_ALLOW_PRIVATE_SERVERS=true
  # The mail server's own log (its first container), kept beside the
  # screenshots, which the test machines bring back: when the server
  # stops answering mid-run, the reason is there (a ban, an error),
  # after its container is gone. The follower ends with the container.
  if [ -n "${MAIL_TEST_CONTAINER:-}" ]; then
    mkdir -p web/screenshots
    (docker logs -f "${MAIL_TEST_CONTAINER%% *}" > web/screenshots/mail-server.log 2>&1 &)
  fi
  # Group mailboxes shown in Mail (web/e2e/mail-groups.spec.ts); a person
  # who is in no group sees no difference.
  export MAIL_GROUP_MAILBOXES=${MAIL_GROUP_MAILBOXES:-true}
  # New members' mailboxes (internal/mailprov) are made on the throwaway
  # server with its admin's API key (scripts/mailtest/setup.py).
  if [ -n "${MAIL_TEST_ADMIN_TOKEN:-}" ]; then
    printf '%s' "$MAIL_TEST_ADMIN_TOKEN" > "$work/mail-admin.key"
    export MAIL_PROVISION_URL=$MAIL_TEST_JMAP_URL MAIL_PROVISION_TOKEN_FILE=$work/mail-admin.key
  fi
  # The channel (docs/mail-integration.md, section 2): this Hearth serves
  # its internal listener where the mail server was told it is, with the
  # run's key, as a deployment does. A Hearth Mail build asks it about
  # every password it does not hold; with nothing there each such sign-in
  # was a failure, and after enough of them the server banned the Docker
  # bridge's gateway, where every test connects from (seen 2026-12-05 with
  # hearth-mail:b1547e9227db: every later mail test failed).
  # Upstream Inbuxa ignores the channel settings. Its tests still get
  # the proposed address, which another service can take while the mail
  # server starts. Only a Hearth Mail build needs a listener there.
  if [ -n "${MAIL_TEST_HEARTH_MAIL:-}" ] && [ -n "${MAIL_TEST_HEARTH_URL:-}" ]; then
    export INTERNAL_LISTEN=${MAIL_TEST_HEARTH_URL#http://} MAIL_SERVICE_KEY_FILE=${MAIL_TEST_HEARTH_KEY:?MAIL_TEST_HEARTH_URL without MAIL_TEST_HEARTH_KEY}
  fi
  # Mail's search by meaning is the content index's (its embedding model
  # is the index's admin setting): the throwaway Qdrant given for the
  # mail tests is its vector store.
  if [ -n "${MAIL_TEST_QDRANT_URL:-}" ] && [ -n "${E2E_LITELLM_KEY_FILE:-}" ]; then
    export QDRANT_URL=$MAIL_TEST_QDRANT_URL QDRANT_API_KEY_FILE=$MAIL_TEST_QDRANT_KEY_FILE
  fi
fi
# The content index's vector store: the throwaway Qdrant scripts/test.sh
# --keep starts (mail's own setting above wins when given).
if [ -n "${TEST_QDRANT_URL:-}" ] && [ -z "${QDRANT_URL:-}" ]; then
  printf '%s' "$TEST_QDRANT_KEY" > "$work/qdrant.key"
  export QDRANT_URL=$TEST_QDRANT_URL QDRANT_API_KEY_FILE=$work/qdrant.key
fi
# Office (web/e2e/office.spec.ts): the throwaway engine of
# scripts/office-engines.sh, which reaches this server through a relay on
# its network's gateway (they cannot reach 127.0.0.1 here).
if [ -n "${E2E_OFFICE_RELAY:-}" ]; then
  go build -o "$work/tcprelay" ./scripts/tcprelay
  "$work/tcprelay" "$E2E_OFFICE_RELAY" "127.0.0.1:$port" &
  relay_pid=$!
  export OFFICE_SHARED_DIR=$E2E_OFFICE_DIR OFFICE_ENGINE_KEY=${E2E_OFFICE_ENGINE_KEY:-}
  # Convert to PDF goes through the engine, signed with its JWT secret.
  export OFFICE_JWT_SECRET=${E2E_OFFICE_JWT_SECRET:-}
fi
# Spelling and grammar (web/e2e/office-ai.spec.ts): a throwaway
# LanguageTool server, started by hand on 127.0.0.1 (web/e2e/README.md).
if [ -n "${E2E_LANGUAGETOOL_URL:-}" ]; then
  export LANGUAGETOOL_URL=$E2E_LANGUAGETOOL_URL
fi
# The PDF engine (scripts/build-pdf-engine.sh), when built; the test
# server's own timestamp authority is given by the signing tests.
if [ -x pdf/bin/hearth-pdf ]; then
  export PDF_ENGINE="$PWD/pdf/bin/hearth-pdf" PDF_FONTS_DIR="$PWD/typst/fonts"
  # E2E_PDF_TSA=1: the test timestamp authority (scripts/tsa) on the
  # free port web/playwright.config.ts chose.
  if [ -n "${E2E_PDF_TSA_PORT:-}" ]; then
    go build -o "$work/tsa" ./scripts/tsa
    "$work/tsa" "127.0.0.1:$E2E_PDF_TSA_PORT" &
    tsa_pid=$!
    export PDF_TSA_URL="$E2E_PDF_TSA_URL"
  fi
fi
# The text recognition helper (scripts/build-ocr-helper.sh), when built:
# Recognise text and the content index's reading of scans.
if [ -x ocr/bin/hearth-ocr ]; then
  export OCR_HELPER="$PWD/ocr/bin/hearth-ocr" OCR_MODELS_DIR="$PWD/ocr/bin/models"
fi
# The picture engine (scripts/build-image-engine.sh), when built:
# thumbnails, the editor, batch actions, SVG.
# Typst export, when scripts/fetch-typst.sh has fetched the compiler.
if [ -x typst/bin/typst ]; then
  export TYPST_ENGINE="$PWD/typst/bin/typst" TYPST_FONTS="$PWD/typst/fonts"
fi
# Typst packages: Hearth's mirror in the server's folder, fetching from a
# stand-in registry (scripts/typst-registry) on a port the kernel picks.
go build -o "$work/typst-registry" ./scripts/typst-registry
"$work/typst-registry" 127.0.0.1:0 "$work/registry.port" &
registry_pid=$!
wait_listener typst-registry "$registry_pid" "$work/registry.port"
registry_port=$(<"$work/registry.port")
export TYPST_PACKAGES="$work/typst-packages" TYPST_PACKAGES_URL="http://127.0.0.1:$registry_port"
if [ -x imageops/bin/hearth-image ]; then
  export IMAGE_ENGINE="$PWD/imageops/bin/hearth-image"
fi
# Hearth's own mail (invitations, the weekly summary's preview): a
# throwaway Dovecot's SMTP (scripts/mailtest/dovecot.sh), when one is
# given as E2E_SMTP=host:port; the admin then has an address there.
admin_email=()
if [ -n "${E2E_SMTP:-}" ]; then
  export MAIL_SMTP_HOST=${E2E_SMTP%:*} MAIL_SMTP_PORT=${E2E_SMTP##*:} MAIL_SMTP_TLS=none MAIL_FROM=noreply@hearth.test
  admin_email=(--email admin@hearth.test)
fi
# Passwords: the throwaway Vaultwarden scripts/test.sh --keep starts
# (TEST_VAULTWARDEN_URL and its admin token), when given; its public
# address is the one the browser adds security keys on.
if [ -n "${TEST_VAULTWARDEN_URL:-}" ]; then
  : "${TEST_VAULTWARDEN_PUBLIC_URL:?scripts/test.sh --keep prints it}"
  printf '%s' "$TEST_VAULTWARDEN_ADMIN_TOKEN" > "$work/vw-admin"
  export VAULTWARDEN_URL=$TEST_VAULTWARDEN_URL VAULTWARDEN_ADMIN_TOKEN_FILE=$work/vw-admin \
    VAULTWARDEN_EMAIL_DOMAIN=vault.hearth.test VAULTWARDEN_PUBLIC_URL=$TEST_VAULTWARDEN_PUBLIC_URL
fi
# The virus scan (web/e2e/scanner.spec.ts, E2E_CLAMD=1): a stand-in
# clamd on E2E_CLAMD_PORT that the test stops and starts through
# E2E_CLAMD_CONTROL_PORT (both free ports web/playwright.config.ts chose),
# with a short wait so the outage shows within seconds.
if [ -n "${E2E_CLAMD_PORT:-}" ]; then
  go build -o "$work/clamd-standin" ./scripts/clamd-standin
  "$work/clamd-standin" "127.0.0.1:$E2E_CLAMD_PORT" "127.0.0.1:${E2E_CLAMD_CONTROL_PORT:?}" &
  clamd_pid=$!
  export CLAMAV_ADDRESS=127.0.0.1:$E2E_CLAMD_PORT CLAMAV_RETRY_SECONDS=3
fi
# Browser notifications (web/e2e/web-push.spec.ts): the run's VAPID key
# pair and the stand-in push service's origin, both chosen by
# web/playwright.config.ts.
if [ -n "${E2E_WEBPUSH_PORT:-}" ]; then
  read -r vapid_pub vapid_priv <<<"${E2E_WEBPUSH_VAPID:?web/playwright.config.ts makes it with E2E_WEBPUSH_PORT}"
  export PUSH_WEB_VAPID_PUBLIC_KEY=$vapid_pub PUSH_WEB_VAPID_PRIVATE_KEY=$vapid_priv PUSH_WEB_VAPID_SUBJECT=https://hearth.test \
    PUSH_WEB_TEST_SERVICE=http://127.0.0.1:$E2E_WEBPUSH_PORT
fi
# The server's backup (web/e2e/backups.spec.ts), when
# scripts/fetch-restic.sh has fetched restic: its cache and staging in
# the server's folder, and E2E_BACKUP_ROOT (web/playwright.config.ts) as
# the one folder a backup may go to.
if [ -x .work/bin/restic ]; then
  export BACKUP_RESTIC="$PWD/.work/bin/restic" BACKUP_WORK_DIR="$work/backup-work" BACKUP_LOCAL_ROOTS="${E2E_BACKUP_ROOT:-$work/backups}"
  # The mail beside it (web/e2e/backups-mail.spec.ts).
  if [ -n "${MAIL_TEST_DATABASE_URL:-}" ]; then
    printf '%s' "$MAIL_TEST_DATABASE_URL" > "$work/mail-database-url"
    export BACKUP_MAIL_DATABASE_URL_FILE="$work/mail-database-url"
  fi
fi
# The reader's Look up (web/e2e/reader-lookup.spec.ts): the test
# dictionaries (internal/dict/testdata, made-up definitions in WordNet's
# and kaikki's layouts) and the LibreTranslate stand-in
# (scripts/standin-translate), on the port the kernel gives it.
go build -o "$work/standin-translate" ./scripts/standin-translate
"$work/standin-translate" "$work/translate.addr" &
translate_pid=$!
wait_listener standin-translate "$translate_pid" "$work/translate.addr"
export LIBRETRANSLATE_URL=$(cat "$work/translate.addr")
# The stand-in Bot API (scripts/standin-telegram: made-up sticker sets,
# on the port the kernel gives it) with its bot token, so Talk's sticker
# packs are brought in from it (web/e2e/talk-stickers.spec.ts); nothing
# reaches Telegram.
go build -o "$work/standin-telegram" ./scripts/standin-telegram
"$work/standin-telegram" 127.0.0.1:0 e2e-telegram-token "$work/telegram.addr" &
telegram_pid=$!
wait_listener standin-telegram "$telegram_pid" "$work/telegram.addr"
export TELEGRAM_BOT_TOKEN=e2e-telegram-token TELEGRAM_API_URL="http://$(cat "$work/telegram.addr")"
"$work/hearth" migrate >/dev/null
# The test accounts start with empty files, as the specs expect: no
# folders for new accounts (internal/starterfolders; its own spec,
# admin-new-account-folders.spec.ts, sets a list and empties it again).
"$work/hearth" new-account-folders set --none >/dev/null
# The stand-in Immich (scripts/standin-immich: a made-up library, on the
# port the kernel gives it), the admins' default Immich address, so the
# Immich tests (files-timeline.spec.ts) connect with its key.
go build -o "$work/standin-immich" ./scripts/standin-immich
"$work/standin-immich" 127.0.0.1:0 "$work/immich.addr" &
immich_pid=$!
wait_listener standin-immich "$immich_pid" "$work/immich.addr"
"$work/hearth" immich default "http://$(cat "$work/immich.addr")" >/dev/null
# The stand-in ArchiveBox (scripts/standin-archivebox: made-up saved
# pages); saved-pages.spec.ts connects it in Administration, so its
# address is left where the spec finds it.
go build -o "$work/standin-archivebox" ./scripts/standin-archivebox
"$work/standin-archivebox" 127.0.0.1:0 "$work/archivebox.addr" web/e2e/fixtures/clip.webm &
archivebox_pid=$!
wait_listener standin-archivebox "$archivebox_pid" "$work/archivebox.addr"
cp "$work/archivebox.addr" "$root/archivebox.addr"
for d in wordnet:wordnet.xml wiktionary-en:kaikki-en.jsonl wiktionary-es:kaikki-es.jsonl wiktionary-fr:kaikki-fr.jsonl; do
  "$work/hearth" dict import "${d%%:*}" --version e2e "internal/dict/testdata/${d#*:}" >/dev/null
done
# One minute, so a test can see the password prompt come back.
export CONFIRM_MINUTES=1
printf '%s\n' "$E2E_ADMIN_PASSWORD" | "$work/hearth" user create --username admin --display-name "Ada Admin" "${admin_email[@]}" --admin >/dev/null
# The Copilot's model: the stand-in's, or E2E_COPILOT_MODEL with the real
# LiteLLM (its timings are then real).
if [ -n "${E2E_COPILOT_MODEL:-}" ]; then
  "$work/hearth" copilot set --model "$E2E_COPILOT_MODEL" >/dev/null
fi
# The content index's embedding model (the evaluation's arms 2 to 5, the
# search specs), with no backlog limit: a test waits for nothing else.
# Its meaning cutoff is the calibrated one, or E2E_INDEX_MIN_SCORE.
if [ -n "${E2E_INDEX_EMBED_MODEL:-}" ]; then
  cut=()
  [ -n "${E2E_INDEX_MIN_SCORE:-}" ] && cut=(--min-score "$E2E_INDEX_MIN_SCORE")
  "$work/hearth" index set --embed-model "$E2E_INDEX_EMBED_MODEL" "${cut[@]}" --rate-day 100000 --rate-night 100000 >/dev/null
fi
if [ -n "${E2E_OFFICE_RELAY:-}" ]; then
  "$work/hearth" office set --hearth-office-url "$E2E_OFFICE_URL" --hearth-office-internal-url "$E2E_OFFICE_URL" \
    --wopi-url "http://$E2E_OFFICE_RELAY" >/dev/null
fi
# Photos' scroll test (e2e/photos-bench.spec.ts): a person "photobench"
# with a made-up library of E2E_PHOTOS_COUNT photos, their grid pictures
# in the storage (scripts/photogen).
if [ -n "${E2E_PHOTOS_COUNT:-}" ]; then
  printf '%s\n' "$E2E_ADMIN_PASSWORD" | "$work/hearth" user create --username photobench --display-name "Photo Bench" >/dev/null
  go run ./scripts/photogen "$TEST_DATABASE_URL" photobench "$E2E_PHOTOS_COUNT" "$work/files"
fi
# What scripts/e2e-look-back.sh needs to make a copy of this server.
printf 'work=%q\nDATABASE_URL=%q\nVALKEY_URL=%q\n' "$work" "$DATABASE_URL" "$VALKEY_URL" > "$root/server.env"
# Not exec: the shell stays to remove $work when the server ends (exec
# would drop the EXIT trap and leave a 150 MB folder behind per run). A
# stop signal is passed on and the server's clean shutdown awaited.
# E2E_SPLIT=1: web and jobs apart, as live runs them (HEARTH_ROLE,
# docs/decisions.md "Web and jobs apart"): this server answers the
# browser as web, and a second process of the same binary runs every
# job, its health listener on a port the kernel picks.
jobs_pid=
if [ -n "${E2E_SPLIT:-}" ]; then
  HEARTH_ROLE=jobs LISTEN=127.0.0.1:0 "$work/hearth" serve &
  jobs_pid=$!
  export HEARTH_ROLE=web
fi
"$work/hearth" serve &
pid=$!
trap 'kill -TERM "$pid" $jobs_pid 2>/dev/null' TERM INT
wait "$pid"
# The first wait returns when a signal arrives; this one for the exit.
wait "$pid" $jobs_pid 2>/dev/null
