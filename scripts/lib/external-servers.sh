# shellcheck shell=bash
# The external storage test servers: SFTP, SMB (Samba), FTP, WebDAV
# (rclone), the reference server (scripts/lib/reference-server.sh) and S3
# (Silo, MinIO's maintained fork), each a throwaway container (random
# password, tmpfs, 127.0.0.1 only). Sourced, not run, by
# scripts/test-external.sh (the storage packages alone) and by
# scripts/test.sh --external (the whole Go suite or the packages given,
# with the API's end-to-end mount tests among them).
#
#   ext_up      starts them and exports TEST_SFTP_*, TEST_SMB_*, TEST_FTP_*,
#               TEST_WEBDAV_*, TEST_REFERENCE_* and, unless TEST_S3_ENDPOINT
#               is already set (test.sh's own S3), TEST_S3_*
#   ext_down    removes exactly the containers ext_up started
#
# NO_REFERENCE_SERVER=1 leaves out the reference server (slow to install).

# shellcheck source=reference-server.sh
. "$(dirname "${BASH_SOURCE[0]}")/reference-server.sh"

EXT_NAMES=()

ext_down() { [ ${#EXT_NAMES[@]} -eq 0 ] || docker rm -f "${EXT_NAMES[@]}" >/dev/null 2>&1 || true; }

ext_run() { # name, then docker run arguments
  local n=$1; shift
  EXT_NAMES+=("$n")
  docker run -d --name "$n" "$@" >/dev/null
}
ext_port() { docker port "$1" "$2/tcp" | head -1 | sed 's/.*://'; }
ext_wait() { # seconds, what, command...
  local s=$1 what=$2; shift 2
  for _ in $(seq 1 "$s"); do "$@" >/dev/null 2>&1 && return 0; sleep 1; done
  echo "$what did not come up" >&2; return 1
}

ext_up() {
  local id=$$ pass s3=false
  pass=$(head -c 18 /dev/urandom | base64 | tr -d '/+=')
  [ -z "${TEST_S3_ENDPOINT:-}" ] && s3=true
  # SFTP: OpenSSH with a chrooted user whose writable folder is "upload".
  ext_run hearth-ext-sftp-$id -p 127.0.0.1::22 atmoz/sftp:alpine@sha256:c5fb9e4beb8b7054a4c0b65c5e11df47cc20da95ad6002e88aecff62bab06372 "tester:$pass:::upload"
  # Samba: one share, one user.
  ext_run hearth-ext-smb-$id -p 127.0.0.1::445 dperson/samba:latest@sha256:66088b78a19810dd1457a8f39340e95e663c728083efa5fe7dc0d40b2478e869 \
    -u "tester;$pass" -s "hearth;/share;yes;no;no;tester;tester;tester" -p
  # FTP: vsftpd with one user and passive ports published 1:1.
  local ftp_pasv=$(( 40000 + id % 1000 * 10 ))
  ext_run hearth-ext-ftp-$id -p 127.0.0.1::21 -p "127.0.0.1:$ftp_pasv-$((ftp_pasv + 9)):$ftp_pasv-$((ftp_pasv + 9))" \
    -e "USERS=tester|$pass|/home/tester" -e ADDRESS=127.0.0.1 -e MIN_PORT=$ftp_pasv -e MAX_PORT=$((ftp_pasv + 9)) \
    delfer/alpine-ftp-server:latest@sha256:b27013e7436cea343826ba7edb77aa3a8b2d22df14e366b82d10a3b0b5ecc880
  # WebDAV: rclone serving a folder.
  ext_run hearth-ext-dav-$id -p 127.0.0.1::8080 --tmpfs /data rclone/rclone:1.68.2@sha256:74c51b8817e5431bd6d7ed27cb2a50d8ee78d77f6807b72a41ef6f898845942b \
    serve webdav /data --addr :8080 --user tester --pass "$pass"
  # S3, when the caller has none of its own.
  $s3 && ext_run hearth-ext-s3-$id -p 127.0.0.1::9000 -e MINIO_ROOT_USER=tester -e MINIO_ROOT_PASSWORD="$pass" --tmpfs /data \
    pgsty/silo:RELEASE.2026-11-12T00-00-00Z server /data
  # The reference server: SQLite, installed at start.
  if [ -z "${NO_REFERENCE_SERVER:-}" ]; then
    ref_admin tester "$pass" "127.0.0.1 localhost"
    ext_run hearth-ext-ref-$id -p 127.0.0.1::80 -e SQLITE_DATABASE=ref "${REF_ARGS[@]}" "$REF_IMAGE"
  fi

  local sftp_port smb_port ftp_port dav_port s3_port ref_port
  sftp_port=$(ext_port hearth-ext-sftp-$id 22)
  ext_wait 60 SFTP bash -c "exec 3<>/dev/tcp/127.0.0.1/$sftp_port && head -c 4 <&3 | grep -q SSH-" || return 1
  export TEST_SFTP_ADDR=127.0.0.1:$sftp_port TEST_SFTP_USER=tester TEST_SFTP_PASSWORD="$pass" TEST_SFTP_ROOT=upload
  # The host key's fingerprint, when ssh-keyscan is at hand; without it
  # the tests accept any key (pinning is proven by the sftp package's own
  # test whenever it is).
  TEST_SFTP_HOSTKEY=
  if command -v ssh-keyscan >/dev/null; then
    ext_wait 30 "SFTP's host key" sh -c "ssh-keyscan -p $sftp_port 127.0.0.1 2>/dev/null | grep -q ed25519" || return 1
    TEST_SFTP_HOSTKEY=$(ssh-keyscan -t ed25519 -p "$sftp_port" 127.0.0.1 2>/dev/null | ssh-keygen -lf - | awk '{print $2}')
  fi
  export TEST_SFTP_HOSTKEY

  smb_port=$(ext_port hearth-ext-smb-$id 445)
  ext_wait 60 SMB bash -c "echo > /dev/tcp/127.0.0.1/$smb_port" || return 1
  export TEST_SMB_ADDR=127.0.0.1:$smb_port TEST_SMB_USER=tester TEST_SMB_PASSWORD="$pass" TEST_SMB_SHARE=hearth

  ftp_port=$(ext_port hearth-ext-ftp-$id 21)
  ext_wait 60 FTP bash -c "exec 3<>/dev/tcp/127.0.0.1/$ftp_port && head -c 3 <&3 | grep -q 220" || return 1
  export TEST_FTP_ADDR=127.0.0.1:$ftp_port TEST_FTP_USER=tester TEST_FTP_PASSWORD="$pass"

  dav_port=$(ext_port hearth-ext-dav-$id 8080)
  ext_wait 60 WebDAV curl -fsS -u "tester:$pass" -X PROPFIND -H "Depth: 0" "http://127.0.0.1:$dav_port/" || return 1
  export TEST_WEBDAV_URL=http://127.0.0.1:$dav_port TEST_WEBDAV_USER=tester TEST_WEBDAV_PASSWORD="$pass"

  if $s3; then
    s3_port=$(ext_port hearth-ext-s3-$id 9000)
    ext_wait 60 S3 curl -fsS "http://127.0.0.1:$s3_port/minio/health/ready" || return 1
    export TEST_S3_ENDPOINT=127.0.0.1:$s3_port TEST_S3_ACCESS_KEY=tester TEST_S3_SECRET_KEY="$pass" TEST_S3_BUCKET=hearth-test
  fi

  if [ -z "${NO_REFERENCE_SERVER:-}" ]; then
    ref_port=$(ext_port hearth-ext-ref-$id 80)
    ref_wait "http://127.0.0.1:$ref_port" 300 1 || { echo "the reference server did not come up" >&2; return 1; }
    export TEST_REFERENCE_URL=http://127.0.0.1:$ref_port TEST_REFERENCE_USER=tester TEST_REFERENCE_PASSWORD="$pass"
  fi
}
