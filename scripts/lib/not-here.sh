# scripts/lib/not-here.sh - sourced first by every script that builds or
# tests (scripts/test*.sh, scripts/build-*.sh): none runs on the live
# server (2026-12-05: all build and test work on the rented test
# machines; AGENTS.md, "Running tests on the test machines"). The live
# server is the one that holds the test runners' settings; on a test
# machine, in a job's container or on a CI runner the file is absent and
# the script runs.
if [ -e "/usr/local/lib/the test runner/settings.x86" ]; then
  echo "$(basename "$0"): not on the live server; run it on a test machine (x86run go-test / playwright / web-check / engines <worktree>; AGENTS.md)" >&2
  exit 3
fi
