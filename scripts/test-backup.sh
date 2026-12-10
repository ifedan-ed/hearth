#!/usr/bin/env bash
# The backup tests (internal/backup and its packages) against everything
# they restore to and copy to, in throwaway containers (tmpfs, random
# passwords, 127.0.0.1 only), removed on exit: Postgres, Valkey, Silo (an
# S3 target: MinIO's maintained fork), SFTP (OpenSSH) and WebDAV (rclone). restic is fetched at the
# image's version first (scripts/fetch-restic.sh).
#
#   scripts/test-backup.sh                 every backup test
#   scripts/test-backup.sh -run Whole      anything `go test` takes
#   scripts/test-backup.sh --keep          start the services, print their
#                                          settings (for the browser tests)
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
cd "$(dirname "$0")/.."
export GOTOOLCHAIN=auto
scripts/fetch-restic.sh >/dev/null

id=$$
pass=$(head -c 18 /dev/urandom | base64 | tr -d '/+=')
keep=false
[ "${1:-}" = --keep ] && { keep=true; shift; }
names=(hearth-bk-pg-$id hearth-bk-kv-$id hearth-bk-s3-$id hearth-bk-sftp-$id hearth-bk-dav-$id)
cleanup() { docker rm -f "${names[@]}" >/dev/null 2>&1 || true; }
$keep || trap cleanup EXIT
docker run -d --name "${names[0]}" -e POSTGRES_PASSWORD="$pass" -e POSTGRES_DB=hearth -p 127.0.0.1::5432 \
  --tmpfs /var/lib/postgresql postgres:18.6-alpine >/dev/null
docker run -d --name "${names[1]}" -p 127.0.0.1::6379 valkey/valkey:9.1.2-alpine >/dev/null
docker run -d --name "${names[2]}" -p 127.0.0.1::9000 -e MINIO_ROOT_USER=hearthtest -e MINIO_ROOT_PASSWORD="$pass" \
  --tmpfs /data pgsty/silo:RELEASE.2026-11-12T00-00-00Z server /data >/dev/null
docker run -d --name "${names[3]}" -p 127.0.0.1::22 \
  atmoz/sftp:alpine@sha256:c5fb9e4beb8b7054a4c0b65c5e11df47cc20da95ad6002e88aecff62bab06372 "tester:$pass:::upload" >/dev/null
docker run -d --name "${names[4]}" -p 127.0.0.1::8080 --tmpfs /data \
  rclone/rclone:1.68.2@sha256:74c51b8817e5431bd6d7ed27cb2a50d8ee78d77f6807b72a41ef6f898845942b \
  serve webdav /data --addr :8080 --user tester --pass "$pass" >/dev/null
port() { docker port "$1" "$2/tcp" | head -1 | sed 's/.*://'; }
wait_for() { local s=$1; shift; for _ in $(seq 1 "$s"); do "$@" >/dev/null 2>&1 && return 0; sleep 1; done; echo "not up: $*" >&2; return 1; }
pgport=$(port "${names[0]}" 5432) kvport=$(port "${names[1]}" 6379) s3port=$(port "${names[2]}" 9000)
sftpport=$(port "${names[3]}" 22) davport=$(port "${names[4]}" 8080)
wait_for 60 docker exec "${names[0]}" pg_isready -U postgres -d hearth
wait_for 30 sh -c "docker exec ${names[1]} valkey-cli ping | grep -q PONG"
wait_for 60 curl -fsS "http://127.0.0.1:$s3port/minio/health/ready"
wait_for 60 sh -c "ssh-keyscan -p $sftpport 127.0.0.1 2>/dev/null | grep -q ed25519"
wait_for 60 curl -fsS -u "tester:$pass" -X PROPFIND -H "Depth: 0" "http://127.0.0.1:$davport/"

export TEST_DATABASE_URL="postgres://postgres:$pass@127.0.0.1:$pgport/hearth?sslmode=disable"
export TEST_VALKEY_URL="redis://127.0.0.1:$kvport/0"
export TEST_S3_ENDPOINT="127.0.0.1:$s3port" TEST_S3_ACCESS_KEY=hearthtest TEST_S3_SECRET_KEY="$pass"
export TEST_SFTP_ADDR="127.0.0.1:$sftpport" TEST_SFTP_USER=tester TEST_SFTP_PASSWORD="$pass" TEST_SFTP_ROOT=upload
TEST_SFTP_HOSTKEY=$(ssh-keyscan -t ed25519 -p "$sftpport" 127.0.0.1 2>/dev/null | ssh-keygen -lf - | awk '{print $2}')
export TEST_SFTP_HOSTKEY
export TEST_WEBDAV_URL="http://127.0.0.1:$davport" TEST_WEBDAV_USER=tester TEST_WEBDAV_PASSWORD="$pass"
export TEST_RESTIC="$PWD/.work/bin/restic"
if $keep; then
  for v in TEST_DATABASE_URL TEST_VALKEY_URL TEST_S3_ENDPOINT TEST_S3_ACCESS_KEY TEST_S3_SECRET_KEY TEST_SFTP_ADDR TEST_SFTP_USER \
    TEST_SFTP_PASSWORD TEST_SFTP_ROOT TEST_SFTP_HOSTKEY TEST_WEBDAV_URL TEST_WEBDAV_USER TEST_WEBDAV_PASSWORD TEST_RESTIC; do
    printf 'export %s=%q\n' "$v" "${!v}"
  done
  echo "# remove with: docker rm -f ${names[*]}"
  exit 0
fi
go test -count=1 -p 1 ./internal/backup/... ./internal/mounts/... "$@"
