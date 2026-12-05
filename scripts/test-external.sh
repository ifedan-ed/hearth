#!/usr/bin/env bash
# Test the external storage backends against real servers in throwaway
# containers (random passwords, tmpfs, 127.0.0.1 only), removed on exit:
# SFTP, SMB (Samba), FTP, WebDAV (rclone), Nextcloud and S3 (Silo, MinIO's maintained fork). The cloud drives
# (Google Drive, OneDrive, Dropbox) run against fake APIs in the tests
# themselves; nothing here talks to the real services.
#
#   scripts/test-external.sh                 every storage package
#   scripts/test-external.sh -run Contract   anything `go test` takes
#   NO_NEXTCLOUD=1 scripts/test-external.sh  skip the heavy Nextcloud server
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
cd "$(dirname "$0")/.."
export GOTOOLCHAIN=auto

id=$$
pass=$(head -c 18 /dev/urandom | base64 | tr -d '/+=')
names=()
cleanup() { [ ${#names[@]} -eq 0 ] || docker rm -f "${names[@]}" >/dev/null 2>&1 || true; }
trap cleanup EXIT
run() { # name, then docker run arguments
  local n=$1; shift
  names+=("$n")
  docker run -d --name "$n" "$@" >/dev/null
}
port() { docker port "$1" "$2/tcp" | head -1 | sed 's/.*://'; }
wait_for() { # seconds, what, command...
  local s=$1 what=$2; shift 2
  for _ in $(seq 1 "$s"); do "$@" >/dev/null 2>&1 && return 0; sleep 1; done
  echo "$what did not come up" >&2; return 1
}

# SFTP: OpenSSH with a chrooted user whose writable folder is "upload".
run hearth-ext-sftp-$id -p 127.0.0.1::22 atmoz/sftp:alpine@sha256:c5fb9e4beb8b7054a4c0b65c5e11df47cc20da95ad6002e88aecff62bab06372 "tester:$pass:::upload"
# Samba: one share, one user.
run hearth-ext-smb-$id -p 127.0.0.1::445 dperson/samba:latest@sha256:66088b78a19810dd1457a8f39340e95e663c728083efa5fe7dc0d40b2478e869 \
  -u "tester;$pass" -s "hearth;/share;yes;no;no;tester;tester;tester" -p
# FTP: vsftpd with one user and passive ports published 1:1.
ftp_pasv=$(( 40000 + id % 1000 * 10 ))
run hearth-ext-ftp-$id -p 127.0.0.1::21 -p "127.0.0.1:$ftp_pasv-$((ftp_pasv + 9)):$ftp_pasv-$((ftp_pasv + 9))" \
  -e "USERS=tester|$pass|/home/tester" -e ADDRESS=127.0.0.1 -e MIN_PORT=$ftp_pasv -e MAX_PORT=$((ftp_pasv + 9)) \
  delfer/alpine-ftp-server:latest@sha256:b27013e7436cea343826ba7edb77aa3a8b2d22df14e366b82d10a3b0b5ecc880
# WebDAV: rclone serving a folder.
run hearth-ext-dav-$id -p 127.0.0.1::8080 --tmpfs /data rclone/rclone:1.68.2@sha256:74c51b8817e5431bd6d7ed27cb2a50d8ee78d77f6807b72a41ef6f898845942b \
  serve webdav /data --addr :8080 --user tester --pass "$pass"
# S3: Silo (MinIO's maintained fork), so the whole storage suite runs here too.
run hearth-ext-s3-$id -p 127.0.0.1::9000 -e MINIO_ROOT_USER=tester -e MINIO_ROOT_PASSWORD="$pass" --tmpfs /data \
  pgsty/silo:RELEASE.2026-11-12T00-00-00Z server /data
# Nextcloud: the real server, SQLite, installed at start.
if [ -z "${NO_NEXTCLOUD:-}" ]; then
  run hearth-ext-nc-$id -p 127.0.0.1::80 -e SQLITE_DATABASE=nc -e NEXTCLOUD_ADMIN_USER=tester \
    -e NEXTCLOUD_ADMIN_PASSWORD="$pass" -e NEXTCLOUD_TRUSTED_DOMAINS="127.0.0.1 localhost" \
    nextcloud:31.0.9-apache@sha256:fdab7bfc1b35255e442ed207bca277a45495fb115f297a97711e0880167f833b
fi

sftp_port=$(port hearth-ext-sftp-$id 22)
wait_for 60 SFTP sh -c "ssh-keyscan -p $sftp_port 127.0.0.1 2>/dev/null | grep -q ed25519"
export TEST_SFTP_ADDR=127.0.0.1:$sftp_port TEST_SFTP_USER=tester TEST_SFTP_PASSWORD="$pass" TEST_SFTP_ROOT=upload
TEST_SFTP_HOSTKEY=$(ssh-keyscan -t ed25519 -p "$sftp_port" 127.0.0.1 2>/dev/null | ssh-keygen -lf - | awk '{print $2}')
export TEST_SFTP_HOSTKEY

smb_port=$(port hearth-ext-smb-$id 445)
wait_for 60 SMB bash -c "echo > /dev/tcp/127.0.0.1/$smb_port"
export TEST_SMB_ADDR=127.0.0.1:$smb_port TEST_SMB_USER=tester TEST_SMB_PASSWORD="$pass" TEST_SMB_SHARE=hearth

ftp_port=$(port hearth-ext-ftp-$id 21)
wait_for 60 FTP bash -c "exec 3<>/dev/tcp/127.0.0.1/$ftp_port && head -c 3 <&3 | grep -q 220"
export TEST_FTP_ADDR=127.0.0.1:$ftp_port TEST_FTP_USER=tester TEST_FTP_PASSWORD="$pass"

dav_port=$(port hearth-ext-dav-$id 8080)
wait_for 60 WebDAV curl -fsS -u "tester:$pass" -X PROPFIND -H "Depth: 0" "http://127.0.0.1:$dav_port/"
export TEST_WEBDAV_URL=http://127.0.0.1:$dav_port TEST_WEBDAV_USER=tester TEST_WEBDAV_PASSWORD="$pass"

s3_port=$(port hearth-ext-s3-$id 9000)
wait_for 60 MinIO curl -fsS "http://127.0.0.1:$s3_port/minio/health/ready"
export TEST_S3_ENDPOINT=127.0.0.1:$s3_port TEST_S3_ACCESS_KEY=tester TEST_S3_SECRET_KEY="$pass" TEST_S3_BUCKET=hearth-test

if [ -z "${NO_NEXTCLOUD:-}" ]; then
  nc_port=$(port hearth-ext-nc-$id 80)
  wait_for 300 Nextcloud sh -c "curl -fsS http://127.0.0.1:$nc_port/status.php | grep -q '\"installed\":true'"
  export TEST_NEXTCLOUD_URL=http://127.0.0.1:$nc_port TEST_NEXTCLOUD_USER=tester TEST_NEXTCLOUD_PASSWORD="$pass"
fi

go vet ./internal/storage/...
go test -count=1 ./internal/storage/... "$@"
