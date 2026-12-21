#!/usr/bin/env bash
# Run the Go checks and tests against throwaway Postgres, Valkey, S3 (Silo) and
# Qdrant containers (tmpfs, random passwords), removed afterwards. Never a live
# service. CI runs the same tests with service containers instead
# (.forgejo/workflows/ci.yml).
#
#   scripts/test.sh                 vet, sqlc check, every test
#   scripts/test.sh -run Signin     anything `go test` takes
#   TEST_NO_RACE=1 scripts/test.sh  without -race (speed budgets)
#   scripts/test.sh --keep          start the services and print their
#                                   settings, for the web tests (web/e2e/README.md)
#   TEST_PLAN=FILE scripts/test.sh  only the tests FILE lists, one `go test`
#                                   per line: "PACKAGE [RUN-REGEX]". The
#                                   GitHub workflow's Go shards run this way
#                                   (scripts/ci/go-plan.py writes the files);
#                                   the sqlc check and vet are then left to
#                                   the workflow's checks job, which runs
#                                   them once for all shards.
#   scripts/test.sh --fidelity [options]
#                                   the whole-corpus PDF fidelity harness
#                                   (scripts/test-pdf-fidelity.sh, with its
#                                   options) instead of the suite. It needs
#                                   none of the services below. Here so a
#                                   test machine's runner, which starts
#                                   this script only, can run the harness:
#                                   `the test runner go-test WORKTREE --fidelity`
#                                   (AGENTS.md, "Running tests on the test machine").
#   scripts/test.sh --external [go test args]
#                                   also start the external storage test
#                                   servers (scripts/lib/external-servers.sh:
#                                   SFTP, SMB, FTP, WebDAV), so the
#                                   storage backends' and the
#                                   API's mount tests run against them:
#                                   `x86run go-test WORKTREE --external
#                                   ./internal/storage/... ./internal/httpapi`.
#   scripts/test.sh --scheduling    run calendar mail through a private Mailpit
#                                   (the test runner go-test WORKTREE ./internal/pim/sched --scheduling).
#   scripts/test.sh --dialin        the phone dial-in proof
#                                   (scripts/test-dialin.sh) instead:
#                                   `the test runner go-test WORKTREE --dialin`.
#   scripts/test.sh --detect [options]
#                                   the whole detection corpus
#                                   (scripts/test-pdf-detect.sh), the same
#                                   way: `x86run go-test WORKTREE --detect`.
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
cd "$(dirname "$0")/.."
export GOTOOLCHAIN=auto
[ "${1:-}" = --fidelity ] && { shift; exec scripts/test-pdf-fidelity.sh "$@"; }
[ "${1:-}" = --detect ] && { shift; exec scripts/test-pdf-detect.sh "$@"; }

id=$$
pg=hearth-test-pg-$id kv=hearth-test-kv-$id s3=hearth-test-s3-$id vw=hearth-test-vw-$id qd=hearth-test-qdrant-$id
pass=$(head -c 18 /dev/urandom | base64 | tr -d '/+=')
# --clients: the real-client proof instead (scripts/test-clients.sh:
# litmus and the desktop sync app's engine against a throwaway hearth), so a test machine's
# runner, which starts this script only, can run it: `the test runner go-test
# WORKTREE --clients`. It starts its own services, none of those below.
[ "${1:-}" = --clients ] && { shift; exec scripts/test-clients.sh "$@"; }
# --dialin: the phone dial-in proof instead (scripts/test-dialin.sh: the
# dial-in agent's module and the chain of LiveKit, its SIP service, the
# agent and a phone, in containers), so a test machine's runner can run
# it: `the test runner go-test WORKTREE --dialin`.
[ "${1:-}" = --dialin ] && { shift; exec scripts/test-dialin.sh "$@"; }
[ "${1:-}" = --scheduling ] && { shift; exec scripts/test-scheduling.sh "$@"; }
# --expand-contract --base-rev REV | --base-dir DIR: the previous release
# on this tree's schema (scripts/test-expand-contract.sh) instead of the
# suite, with Postgres and Valkey only: `the test runner go-test WORKTREE
# --expand-contract --base-dir DIR`.
expand=false
[ "${1:-}" = --expand-contract ] && { expand=true; shift; }
external=false
[ "${1:-}" = --external ] && { external=true; shift; }
keep=false
[ "${1:-}" = --keep ] && { keep=true; shift; }
mailc= maild= chkey=
cleanup() {
  docker rm -f "$pg" "$kv" "$s3" "$vw" "$qd" >/dev/null 2>&1 || true
  # $mailc is a list (the mail server, and Dovecot or Qdrant when asked for): split
  # on purpose. Quoted, it named one container that did not exist, and every
  # run with MAIL_TEST_DOVECOT=1 left both mail containers running.
  # shellcheck disable=SC2086
  [ -n "$mailc" ] && docker rm -f $mailc >/dev/null 2>&1
  [ -n "$maild" ] && rm -rf "$maild"
  [ -n "$chkey" ] && rm -f "$chkey"
  declare -F ext_down >/dev/null && ext_down
  true
}
$keep || trap cleanup EXIT

# The mail server's image first, before any service starts: a missing or
# unlabelled Hearth Mail image stops the run here, not after five
# containers were started for nothing (scripts/mail-server.sh --check).
[ -z "${NO_MAIL_SERVER:-}" ] && { scripts/mail-server.sh --check || exit 1; }

# Postgres on live's settings (deploy/postgres/postgresql.conf: the
# planner's costs, JIT off, pg_stat_statements and auto_explain loaded),
# so a test sees the plans live sees; only its memory is the default's and
# its connections more, since several suites' pools share one server.
docker run -d --name "$pg" -e POSTGRES_PASSWORD="$pass" -e POSTGRES_DB=hearth -p 127.0.0.1::5432 \
  --tmpfs /var/lib/postgresql --shm-size 256m -v "$PWD/deploy/postgres/postgresql.conf:/etc/postgresql/postgresql.conf:ro" \
  postgres:18.6-alpine postgres -c config_file=/etc/postgresql/postgresql.conf \
  -c shared_buffers=128MB -c max_connections=200 >/dev/null
docker run -d --name "$kv" -p 127.0.0.1::6379 valkey/valkey:9.1.2-alpine >/dev/null
port() { docker port "$1" "$2/tcp" | head -1 | sed 's/.*://'; }
# pg_kv_ready: wait for Postgres and Valkey and name them for the tests.
pg_kv_ready() {
  python3 -I scripts/lib/test-ready.py "$pg" docker exec "$pg" pg_isready -h 127.0.0.1 -U postgres -d hearth
  python3 -I scripts/lib/test-ready.py "$kv" docker exec "$kv" sh -c 'test "$(valkey-cli ping)" = PONG'
  export TEST_DATABASE_URL="postgres://postgres:$pass@127.0.0.1:$(port "$pg" 5432)/hearth?sslmode=disable"
  export TEST_VALKEY_URL="redis://127.0.0.1:$(port "$kv" 6379)/0"
}
if $expand; then
  pg_kv_ready
  scripts/test-expand-contract.sh "$@"
  exit
fi
# S3: Silo, the maintained fork of MinIO's server (MinIO's own is archived,
# with no images and no security fixes; docs/decisions.md, "The S3 test
# server: Silo"). Same settings, health check and API as MinIO.
docker run -d --name "$s3" -p 127.0.0.1::9000 -e MINIO_ROOT_USER=hearthtest -e MINIO_ROOT_PASSWORD="$pass" \
  --tmpfs /data pgsty/silo:RELEASE.2026-11-12T00-00-00Z server /data >/dev/null
# Passwords' Vaultwarden, as deploy/docker-compose.yml runs it (sign-ups,
# invitations and mail off; only the WebAuthn connector pages and Hearth's
# key page served), with a plain admin token (the live one keeps only its
# hash). Its image is built from deploy/vaultwarden, with Hearth's address
# the web tests use (E2E_PORT, as web/playwright.config.ts) as the one
# place its key page hands back to. DOMAIN names the published port, so
# a browser on this machine can add and use security keys on it
# (TEST_VAULTWARDEN_PUBLIC_URL; WebAuthn takes http on localhost).
# Search by meaning's vector store (internal/vectors, internal/index,
# internal/index/mailsrc).
docker run -d --name "$qd" -e QDRANT__SERVICE__API_KEY="$pass" -e QDRANT__TELEMETRY_DISABLED=true \
  -p 127.0.0.1::6333 --tmpfs /qdrant/storage qdrant/qdrant:v1.20.2 >/dev/null
vwimage=hearth-test-vaultwarden:local
/usr/local/bin/loadwait docker build -q -t "$vwimage" --build-arg HEARTH_URL="http://localhost:${E2E_PORT:-18930}" deploy/vaultwarden >/dev/null
vwport=$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])')
docker run -d --name "$vw" -p "127.0.0.1:$vwport:80" --tmpfs /data -e ADMIN_TOKEN="$pass$pass" -e SIGNUPS_ALLOWED=false \
  -e INVITATIONS_ALLOWED=false -e WEB_VAULT_ENABLED=true -e WEB_VAULT_FOLDER=/vault-pages -e DOMAIN="http://localhost:$vwport" \
  -e ADMIN_RATELIMIT_SECONDS=60 -e ADMIN_RATELIMIT_MAX_BURST=30 -e IP_HEADER=X-Forwarded-For \
  -e LOGIN_RATELIMIT_MAX_BURST=1000 -e UNAUTHENTICATED_RATELIMIT_MAX_BURST=1000 "$vwimage" >/dev/null
s3port=$(port "$s3" 9000) qdport=$(port "$qd" 6333)
pg_kv_ready
python3 -I scripts/lib/test-ready.py "$s3" curl -fsS --max-time 4 "http://127.0.0.1:$s3port/minio/health/ready"
python3 -I scripts/lib/test-ready.py "$vw" curl -fsS --max-time 4 "http://127.0.0.1:$vwport/alive"
python3 -I scripts/lib/test-ready.py "$qd" curl -fsS --max-time 4 "http://127.0.0.1:$qdport/readyz"

export TEST_VAULTWARDEN_URL="http://127.0.0.1:$vwport" TEST_VAULTWARDEN_ADMIN_TOKEN="$pass$pass" TEST_VAULTWARDEN_PUBLIC_URL="http://localhost:$vwport"
export TEST_QDRANT_URL="http://127.0.0.1:$qdport" TEST_QDRANT_KEY="$pass"
export TEST_S3_ENDPOINT="127.0.0.1:$s3port" TEST_S3_ACCESS_KEY=hearthtest TEST_S3_SECRET_KEY="$pass" TEST_S3_BUCKET=hearth-test
# The PDF engine, when scripts/build-pdf-engine.sh has built it (its tests
# skip otherwise).
if $external; then
  # shellcheck source=lib/external-servers.sh
  . scripts/lib/external-servers.sh
  ext_up || exit 1
fi

if [ -x pdf/bin/hearth-pdf ]; then
  export TEST_PDF_ENGINE="$PWD/pdf/bin/hearth-pdf"
  # The fonts a visible signature draws other scripts with: Typst's.
  export TEST_PDF_FONTS="$PWD/typst/fonts"
fi

# The text recognition helper and its models, when
# scripts/build-ocr-helper.sh has built them (its tests skip otherwise).
if [ -x ocr/bin/hearth-ocr ]; then
  export TEST_OCR_HELPER="$PWD/ocr/bin/hearth-ocr" TEST_OCR_MODELS="$PWD/ocr/bin/models"
fi

# The picture engine, when scripts/build-image-engine.sh has built it
# (its tests skip otherwise).
if [ -x imageops/bin/hearth-image ]; then
  export TEST_IMAGE_ENGINE="$PWD/imageops/bin/hearth-image"
fi

# The image's static ffmpeg, which scripts/build-image-engine.sh puts
# beside the picture engine: the sticker converter runs ffmpeg in the
# jail, where a test machine's own (not static) ffmpeg cannot start. The
# video-sticker tests skip without it.
if [ -x imageops/bin/ffmpeg ]; then
  export TEST_STICKER_FFMPEG="$PWD/imageops/bin/ffmpeg"
fi

# restic, when scripts/fetch-restic.sh has fetched it (the backup tests
# skip otherwise; scripts/test-backup.sh fetches it and adds SFTP and
# WebDAV targets).
if [ -x .work/bin/restic ]; then
  export TEST_RESTIC="$PWD/.work/bin/restic"
fi

# The typst compiler, when scripts/fetch-typst.sh has fetched it, with
# the bundled fonts (its tests skip otherwise).
if [ -x typst/bin/typst ]; then
  export TEST_TYPST="$PWD/typst/bin/typst" TEST_TYPST_FONTS="$PWD/typst/fonts"
fi

# A throwaway mail server with three test mailboxes: Hearth Mail, the
# build scripts/mail-image names (scripts/mail-server.sh). The run stops
# if it does not start: `eval "$(...)"` alone went on without it, and
# every mail test skipped without a word. NO_MAIL_SERVER=1 leaves it out
# on purpose (the mail tests then skip).
if [ -z "${NO_MAIL_SERVER:-}" ]; then
  # The mail server is told where Hearth's internal listener will be (the
  # channel, docs/mail-integration.md section 2): a free port on the
  # Docker bridge's address, which its container reaches and the tests
  # (on the host's network) can serve, and a key made now. The
  # internal/httpapi tests listen there for their whole run, as a Hearth
  # that knows nobody, and the channel's proofs lend it a real Hearth's
  # channel (TestMailChannelEndToEnd, TestMailAppPasswordEndToEnd; they
  # run whenever the server is a Hearth Mail build, the default); a
  # server without the channel ignores both settings.
  bridge=$(docker network inspect bridge -f '{{(index .IPAM.Config 0).Gateway}}')
  # Hearth's CalDAV and CardDAV for the server's ActiveSync bridge, on a
  # port of its own beside the channel (a live Hearth serves them on its
  # public listener, never the channel's): internal/httpapi answers 401
  # there for its whole run and TestPhoneExchangeAccountEndToEnd lends it
  # a real Hearth.
  # Hold the three sockets together so their numbers are distinct. A
  # connection to the reachability probe can keep its port busy after
  # the probe exits. Neither Hearth listener should have to reuse it.
  read -r chport davport probeport < <(python3 -I - "$bridge" <<'PY'
import socket, sys
ports = [socket.socket() for _ in range(3)]
for sock in ports:
    sock.bind((sys.argv[1], 0))
print(*(sock.getsockname()[1] for sock in ports))
PY
  )
  # Can a container reach this machine at the bridge's address at all? A
  # host firewall that drops what comes in from docker0 (ufw with INPUT
  # DROP, on the test machine 2026-12-07) leaves the mail server unable to reach
  # the channel and DAV ports above: every channel proof and every app
  # password sign-in then fails with 503 or "sign-in temporarily
  # unavailable", which says nothing of the cause. It is said here, once.
  python3 -I -c 'import socket,sys,time; s=socket.socket(); s.bind((sys.argv[1], int(sys.argv[2]))); s.listen(1); s.settimeout(8)
try: s.accept()
except OSError: pass' "$bridge" "$probeport" &
  probe=$!
  if ! docker run --rm postgres:18.6-alpine sh -c "nc -z -w 4 $bridge $probeport" >/dev/null 2>&1; then
    echo "test.sh: containers cannot reach this machine at $bridge (a host firewall drops what comes in from the Docker bridge):" >&2
    echo "  Hearth Mail cannot reach Hearth's channel or DAV here, so the channel proofs and Hearth app-password sign-ins fail." >&2
    echo "  Allow it on this machine, for example: ufw allow in on docker0 from 172.17.0.0/16 to $bridge" >&2
  fi
  wait "$probe" 2>/dev/null || true
  mkdir -p .work/mail
  chkey=$(mktemp "$PWD/.work/mail/channel-key.XXXXXX")
  head -c 32 /dev/urandom | base64 | tr -d '/+=\n' > "$chkey" && chmod 644 "$chkey"
  mailenv=$(MAIL_TEST_HEARTH_URL="http://$bridge:$chport" MAIL_TEST_HEARTH_KEY="$chkey" MAIL_TEST_HEARTH_DAV_URL="http://$bridge:$davport/remote.php/dav" scripts/mail-server.sh) || { echo "test.sh: the mail server did not start (scripts/mail-server.sh); NO_MAIL_SERVER=1 runs without it" >&2; exit 1; }
  eval "$mailenv"
  mailc=$MAIL_TEST_CONTAINER maild=$MAIL_TEST_DIR
  [ -n "${MAIL_TEST_HEARTH_MAIL:-}" ] || echo "test.sh: note: the mail server is not Hearth Mail ($MAIL_TEST_IMAGE): the channel's proofs (TestMailChannelEndToEnd, TestMailAppPasswordEndToEnd) are skipped" >&2
fi

if $keep; then
  echo "export TEST_DATABASE_URL='$TEST_DATABASE_URL' TEST_VALKEY_URL='$TEST_VALKEY_URL'"
  echo "export TEST_QDRANT_URL='$TEST_QDRANT_URL' TEST_QDRANT_KEY='$TEST_QDRANT_KEY'"
  echo "export TEST_VAULTWARDEN_URL='$TEST_VAULTWARDEN_URL' TEST_VAULTWARDEN_ADMIN_TOKEN='$TEST_VAULTWARDEN_ADMIN_TOKEN' TEST_VAULTWARDEN_PUBLIC_URL='$TEST_VAULTWARDEN_PUBLIC_URL'"
  # Every mail setting mail-server.sh gave (Dovecot's and Qdrant's
  # included): a hand-picked list here dropped the
  # Dovecot ones, and their browser tests skipped without a word.
  for v in "${!MAIL_TEST_@}"; do printf 'export %s=%q\n' "$v" "${!v}"; done
  echo "# remove with: docker rm -f $pg $kv $s3 $vw $qd $mailc; rm -rf $maild $chkey"
  exit 0
fi

race=-race
[ "$(go env CGO_ENABLED)" = 1 ] || race=
# TEST_NO_RACE=1 (the test runner's RUNNER_NO_RACE=1): without the race detector,
# for speed budgets it would distort (TestTablesBudgets). Everyday runs
# keep -race.
[ "${TEST_NO_RACE:-}" = 1 ] && race=
# -p 1: the integration tests share one database and empty it per test.
# -timeout 45m: internal/httpapi alone takes 10 to 12 minutes with -race
# on a busy server, past go test's 10-minute default, and internal/files
# (its crash tests start a process per case) 16 minutes at a load of 50
# and more than 30 at a load of 80 (2026-11-27).
gotest=(go test -count=1 -p 1 -timeout 45m $race)

if [ -n "${TEST_PLAN:-}" ]; then
  # Every line runs, also after a failure, so one shard reports all its
  # failing packages; the exit code is the worst.
  rc=0 n=0
  while read -r pkg run <&3; do
    case "$pkg" in ''|'#'*) continue ;; esac
    n=$((n + 1))
    "${gotest[@]}" "$pkg" ${run:+-run "$run"} "$@" </dev/null || rc=1
  done 3<"$TEST_PLAN"
  [ "$n" -gt 0 ] || { echo "test.sh: $TEST_PLAN lists no tests" >&2; exit 2; }
  exit "$rc"
fi

sqlc diff
go vet ./...
"${gotest[@]}" ./... "$@"
