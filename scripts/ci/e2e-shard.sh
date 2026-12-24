#!/usr/bin/env bash
# scripts/ci/e2e-shard.sh [playwright test arguments] - one shard of the
# browser suite on a GitHub runner: the test services, the switches of a
# complete run, then `npx playwright test` with the arguments given (the
# workflow passes --project and --shard).
#
# This is web/e2e/README.md's "A complete local run" in one script, the
# steps the test runner's Playwright job takes too: the services come from
# scripts/test.sh --keep (Postgres, Valkey, S3 (Silo), Vaultwarden, Qdrant,
# the mail server (the workflow names upstream Inbuxa in MAIL_TEST_IMAGE:
# no runner has a Hearth Mail image), and Dovecot with its SMTP for
# Hearth's own mail), and the stand-in model, timestamp authority, clamd and LiveKit
# (Talk's calls) from their switches. Office (its own run), the real model
# and the 100,000-photo library stay out, as in a complete local run.
#
# Expects the engines and WebAssembly parts in place, the web app built
# into internal/web/dist and web/node_modules installed (the workflow's
# earlier jobs), and E2E_SAMPLES naming the folder of public sample books.
# Writes the shard's blob report to web/blob-report (PLAYWRIGHT_BLOB_FILE_NAME
# names it) and failures' traces and screenshots to web/test-results.
set -euo pipefail
cd "$(dirname "$0")/../.."
# One runner, one Hearth: the default port is free here.
port=18930
env=$(E2E_PORT=$port MAIL_TEST_DOVECOT=1 MAIL_TEST_QDRANT=1 scripts/test.sh --keep) || {
  echo "e2e-shard: scripts/test.sh --keep failed" >&2; exit 2; }
eval "$env"
export E2E_PORT=$port E2E_SMTP=${MAIL_TEST_DOVECOT_SMTP:?Dovecot gave no SMTP address}
export E2E_COPILOT_STANDIN=1 E2E_PDF_TSA=1 E2E_CLAMD=1
# Talk's calls through a real LiveKit: the live deploy's own server, the
# image pinned by digest in deploy/livekit/Dockerfile, its binary taken
# out once (scripts/fetch-livekit.sh) and run by scripts/e2e-server.sh on
# ports Playwright's config picks. Before this, talk-calls.spec ran only
# on the test machine (2026-12-04: the test machine short of disk held a fix back).
export E2E_CALLS=1
scripts/fetch-livekit.sh
export E2E_PDF_SAMPLES=${E2E_SAMPLES:?} E2E_READER_SAMPLES=${E2E_SAMPLES:?}
# The test server is built by scripts/e2e-server.sh within Playwright's
# three minutes for it to answer; built here first, its build is cached
# and that one is quick even on a runner whose Go cache was cold.
go build -o /dev/null ./cmd/hearth ./cmd/hearth-jail
# Only explicit library and editor specs need the real Office engine.
# The full suite's shards stay independent of its startup and memory.
for spec in "$@"; do
  case "${spec##*/}" in
    spaces-library.spec.ts|references-office.spec.ts|back-everywhere-apps.spec.ts|office*.spec.ts|slides-office.spec.ts) ;;
    *) continue ;;
  esac
  export E2E_OFFICE_DIR="$PWD/.work/office"
  office_script="$PWD/scripts/office-engines.sh"
  trap 'bash "$office_script" down' EXIT
  office_env=$(bash "$office_script" up)
  eval "$office_env"
  break
done
cd web
# --pass-with-no-tests: a narrowed run (gh-test.sh --specs) leaves some
# projects or shards with nothing to run, which is not a failure.
npx playwright test --reporter=line,blob --pass-with-no-tests "$@"
