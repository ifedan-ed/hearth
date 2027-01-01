#!/usr/bin/env bash
# scripts/ci/public-history.sh - the public copy's history holds no private
# word.
#
#   DENYLIST='<extended regex>' scripts/ci/public-history.sh
#
# DENYLIST is the secret PUBLIC_DENYLIST (case-insensitive). Checked: every
# file of every commit of every branch, every file and folder path, and
# every commit's identities and message. A hit names the commit and file,
# never the text. A search that fails for any other reason than "no match"
# fails the check. It leaves its work files in a temporary folder.
#
# One exception, in files only: the apps' public names (ALLOW), as in
# scripts/export/public-allow.txt and check-artifacts.py.
set -euo pipefail
ALLOW=com.danvics.hearth
[ -n "${DENYLIST:-}" ] || { echo "the denylist is empty" >&2; exit 1; }
if [ "$(git rev-parse --is-shallow-repository)" = true ]; then
  git fetch --quiet --unshallow
fi
work="$(mktemp -d)"
hits=0
# search FILE: 0 a hit, 1 none; anything else stops the check.
search() {
  local rc=0
  grep -q -i -E -e "$DENYLIST" -- "$1" || rc=$?
  [ "$rc" -le 1 ] || { echo "::error::the search failed (grep exit $rc)"; exit 2; }
  return "$rc"
}

git log --all --format='%an %ae %cn %ce%n%B' > "$work/messages"
if search "$work/messages"; then
  echo "::error::a commit's message or identity holds a private word"; hits=1
fi
git log --all -m --format= --name-only --no-renames > "$work/paths"
if search "$work/paths"; then
  echo "::error::a file's or folder's path holds a private word"; hits=1
fi
git rev-list --all > "$work/commits"
while read -r c; do
  rc=0
  git grep -l -I -i -E -e "$DENYLIST" "$c" -- > "$work/files" || rc=$?
  [ "$rc" -le 1 ] || { echo "::error::git grep failed on $c (exit $rc)"; exit 2; }
  while read -r f; do
    git show "$f" > "$work/file"
    sed -i "s/${ALLOW//./\\.}/ /g" "$work/file"
    if search "$work/file"; then
      echo "::error::private word in $f"; hits=1
    fi
  done < "$work/files"
done < "$work/commits"
[ "$hits" = 0 ] && echo "public history: clean"
exit "$hits"
