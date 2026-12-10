#!/usr/bin/env bash
# scripts/mail-golden.sh LOG - write the mails' golden files from a test
# log: every "GOLDEN <path> <base64>" line that internal/mail/mailtest
# printed for a mail whose parts differ from (or lack) their golden file
# becomes that file, relative to the checkout. For tests run on another
# machine (the test runner go-test ... | tee LOG), whose files do not come back.
# Look at `git diff` before committing what it wrote.
set -euo pipefail
cd "$(dirname "$0")/.."
log=${1:?usage: scripts/mail-golden.sh LOG}
n=0
while read -r _ path data; do
  case "$path" in *..*) echo "mail-golden: skipped $path" >&2; continue ;; internal/*/testdata/mail/*) ;; *) echo "mail-golden: skipped $path" >&2; continue ;; esac
  mkdir -p "$(dirname "$path")"
  printf '%s' "$data" | base64 -d >"$path"
  n=$((n + 1))
done < <(grep -oE 'GOLDEN [^ ]+ [A-Za-z0-9+/=]+' "$log")
echo "mail-golden: wrote $n files"
