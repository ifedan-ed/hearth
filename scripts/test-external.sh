#!/usr/bin/env bash
# Test the external storage backends against real servers in throwaway
# containers (random passwords, tmpfs, 127.0.0.1 only), removed on exit:
# SFTP, SMB (Samba), FTP, WebDAV (rclone), the reference server (scripts/lib/reference-server.sh) and S3 (Silo, MinIO's maintained fork). The cloud drives
# (Google Drive, OneDrive, Dropbox) run against fake APIs in the tests
# themselves; nothing here talks to the real services.
#
#   scripts/test-external.sh                 every storage package
#   scripts/test-external.sh -run Contract   anything `go test` takes
#   NO_REFERENCE_SERVER=1 scripts/test-external.sh  skip the heavy reference server
#
# On a test machine, `x86run go-test WORKTREE --external [./pkg ...]` runs
# the same servers beside the usual services (scripts/test.sh --external),
# so the API's end-to-end mount tests (internal/httpapi) run too.
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
cd "$(dirname "$0")/.."
export GOTOOLCHAIN=auto
# shellcheck source=lib/external-servers.sh
. scripts/lib/external-servers.sh
trap ext_down EXIT
ext_up

go vet ./internal/storage/...
go test -count=1 ./internal/storage/... "$@"
