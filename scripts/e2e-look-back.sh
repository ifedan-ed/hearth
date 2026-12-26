#!/usr/bin/env bash
# A copy to look back at of the browser tests' server, on PORT, for
# web/e2e/look-back.spec.ts: backs that server up with its own command,
# restores the run with --look-back into a database, a Valkey database and
# a folder of the copy's own, and serves it until stopped. The test has
# added the place NAME (Administration, Backups) before.
#
#   scripts/e2e-look-back.sh PORT NAME
set -euo pipefail
cd "$(dirname "$0")/.."
export GOTOOLCHAIN=auto
port=$1 name=look_back_$2
. "${E2E_WORK_ROOT:-$PWD/.work/e2e}/server.env"
own=$work/$name
rm -rf "$own"
mkdir -p "$own/lineage"
export LISTEN=127.0.0.1:0 PUBLIC_URL=http://localhost:$port MASTER_KEY_FILE=$work/master.key STORAGE=local LOG_LEVEL=warn
export BACKUP_RESTIC=$PWD/.work/bin/restic BACKUP_WORK_DIR=$own/work BACKUP_LOCAL_ROOTS=$E2E_BACKUP_ROOT SIGNIN_FAILURES_PER_IP=10000
if [ -x imageops/bin/hearth-image ]; then export IMAGE_ENGINE=$PWD/imageops/bin/hearth-image; fi
if [ -x pdf/bin/hearth-pdf ]; then export PDF_ENGINE=$PWD/pdf/bin/hearth-pdf PDF_FONTS_DIR=$PWD/typst/fonts; fi
run() { "$work/hearth" "$@"; }
source_db=$DATABASE_URL source_kv=$VALKEY_URL
export STORAGE_DIR=$work/files SYNC_LINEAGE_DIR=$work/lineage DATABASE_URL VALKEY_URL
run backup run > /dev/null
run backup kit > "$own/kit.json"
# The copy's own: the last part of each address changed. Valkey's
# databases 1 and 2 are the calls' (scripts/e2e-server.sh).
DATABASE_URL=$(sed -E "s#(://[^/]+/)[^?]*#\1$name#" <<<"$source_db")
VALKEY_URL=$(sed -E 's#(://[^/]+)(/.*)?$#\1/9#' <<<"$source_kv")
go run ./scripts/resetdb "$source_db" "$VALKEY_URL" "$name"
export STORAGE_DIR=$own/files SYNC_LINEAGE_DIR=$own/lineage LISTEN=127.0.0.1:$port
run backup restore-server --kit "$own/kit.json" --place "$2" --look-back > /dev/null
exec "$work/hearth" serve
