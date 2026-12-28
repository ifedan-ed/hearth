#!/usr/bin/env bash
# Whole Hearths with names, certificates, databases and keys of their own,
# behind Caddy, that share, chat, go away, come back from a backup and are
# upgraded (scripts/fedbed; docs/talk-servers.md).
#
#   scripts/test-federation.sh              three servers of this tree
#   scripts/test-federation.sh --old DIR    this tree's with two of an
#       earlier one, whose source tree is DIR (inside the worktree, outside
#       .work, for a test machine's run); one is upgraded in the middle
#
# On a test machine: `the test runner go-test WORKTREE --federation [--old DIR]`.
# It works in a new folder of TMPDIR, which a test machine's runner empties
# after the job; nothing here removes it.
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
cd "$(dirname "$0")/.."
export GOTOOLCHAIN=auto CGO_ENABLED=0
old=
[ "${1:-}" = --old ] && old=${2:?--old needs a folder}

work=$(mktemp -d "${TMPDIR:?a folder on disk}/fedbed.XXXXXX")
mkdir -p "$work/bin" "$work/bed"
# This tree's Hearth is built with a time.Now that can be set wrong for one
# server (FEDBED_CLOCK, seconds): containers share their machine's clock.
now=$(go env GOROOT)/src/time/time.go
sed -e 's/^\tsec, nsec, mono := runtimeNow()$/&\n\tsec += wrongBy/' -e '0,/^import (/s//import (\n\t"syscall"/' "$now" >"$work/time.go"
cat >>"$work/time.go" <<'GO'

var wrongBy = func() (n int64) {
	s, _ := syscall.Getenv("FEDBED_CLOCK")
	back := len(s) > 0 && s[0] == '-'
	if back {
		s = s[1:]
	}
	for _, c := range []byte(s) {
		n = n*10 + int64(c-'0')
	}
	if back {
		n = -n
	}
	return n
}()
GO
grep -q '^	sec += wrongBy$' "$work/time.go"
printf '{"Replace":{"%s":"%s"}}' "$now" "$work/time.go" >"$work/overlay.json"
go build -overlay "$work/overlay.json" -o "$work/bin/" ./cmd/hearth ./cmd/hearth-jail
go build -o "$work/fedbed" ./scripts/fedbed
args=(-dir "$work/bed" -bin "$work/bin")
if [ -n "$old" ]; then
  mkdir -p "$work/old"
  (cd "$old" && go build -o "$work/old/" ./cmd/hearth ./cmd/hearth-jail)
  args+=(-old "$work/old")
fi
docker pull -q caddy:2-alpine >/dev/null
rc=0
"$work/fedbed" "${args[@]}" || rc=$?
# What the servers warned of, for a look at a failure.
if [ "$rc" != 0 ]; then
  for f in "$work"/bed/*.log; do
    echo "== $(basename "$f")"
    grep -E '"level":"(WARN|ERROR)"|level=(WARN|ERROR)' "$f" | tail -40 | cut -c1-400 || true
  done
fi
exit "$rc"
