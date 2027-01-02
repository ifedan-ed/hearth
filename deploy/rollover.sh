#!/usr/bin/env bash
# deploy/rollover.sh - replace Hearth's web container with no request
# refused: a second web container (the bridge) answers while the first
# is replaced.
#
# Why: one web container replaced in place is away for as long as the old
# one takes to stop and the new one to start (about a minute on
# 2026-12-08), and for that minute the proxy answers 503: an app's update
# check failed, and a page asking for a part of a screen was left broken.
#
# The steps, each waited for:
#
#   1. the bridge starts on the new release and is ready (/readyz). It
#      applies the release's migrations, which only add (the repository's
#      expand-and-contract check), so the old release goes on working;
#   2. the proxy sends new requests to the bridge (a reload: requests in
#      flight finish where they are);
#   3. the first container is replaced. The old one, on SIGTERM, ends its
#      event streams (their browsers reconnect, to the bridge), finishes
#      the requests in flight for up to SHUTDOWN_SECONDS, and stops; the
#      new one starts and is ready;
#   4. the proxy sends new requests to the first container again;
#   5. the bridge stops the same way and is removed.
#
# The same steps with the previous release are the rollback.
#
# Everything about the deployment is given in the environment, so the
# steps are the same on a server (Docker Compose's commands
# and Nginx's reload) and in the test that proves them
# (cmd/hearth TestRolloverRefusesNoRequest: real Hearth processes behind a
# real Nginx):
#
#   ROLLOVER_BRIDGE_UP      command: start the bridge on the new release
#   ROLLOVER_BRIDGE_DOWN    command: stop (SIGTERM, waited for) and remove it
#   ROLLOVER_PRIMARY_UP     command: replace the first container (stop the
#                           old one, waited for, start the new one)
#   ROLLOVER_RELOAD         command: make the proxy read the switch file
#   ROLLOVER_SWITCH_FILE    the file the proxy's upstream includes; this
#                           script writes one `server` line into it
#   ROLLOVER_PRIMARY        the first container's address (host:port)
#   ROLLOVER_BRIDGE         the bridge's
#   ROLLOVER_HOST           the Host header /readyz is asked with (optional)
#   ROLLOVER_READY_SECONDS  how long each may take to be ready (default 300)
#   ROLLOVER_BRIDGE_SERVES  1 after a rollover that ended with exit 2: its
#                           bridge still takes the requests (optional)
#
# Exit 0: the first container runs the new release and takes the requests.
# Exit 1: the bridge never became ready, or the proxy could not be told of
# it; nothing changed for anyone (the old release still answers) and the
# bridge is removed.
# Exit 2: the first container did not become ready, or the proxy could not
# be told of it; the bridge, on the new release, still takes the requests,
# and is left running.
#
# Going back after an exit 2 (ROLLOVER_BRIDGE_SERVES=1, the commands now
# those of the previous release): the bridge that takes the requests is
# left as it is, since replacing it would refuse them while the first
# container is not there to take them. Steps 1 and 2 are passed over, the
# first container comes back on the previous release, takes the requests,
# and the bridge stops. Only when that bridge no longer answers are all
# five steps run.
set -euo pipefail

for v in ROLLOVER_BRIDGE_UP ROLLOVER_BRIDGE_DOWN ROLLOVER_PRIMARY_UP ROLLOVER_RELOAD ROLLOVER_SWITCH_FILE ROLLOVER_PRIMARY ROLLOVER_BRIDGE; do
  [ -n "${!v:-}" ] || { echo "rollover: $v is not set" >&2; exit 64; }
done
ready_seconds=${ROLLOVER_READY_SECONDS:-300}

say() { echo "rollover: $*" >&2; }

# answers ADDR: ADDR's /readyz answers 200 now.
answers() {
  curl -fsS -o /dev/null --max-time 5 ${ROLLOVER_HOST:+-H "Host: $ROLLOVER_HOST"} "http://$1/readyz" 2>/dev/null
}

# ready ADDR: wait until ADDR's /readyz answers 200.
ready() {
  local addr=$1 until=$((SECONDS + ready_seconds))
  while [ "$SECONDS" -lt "$until" ]; do
    if answers "$addr"; then
      return 0
    fi
    sleep 0.5
  done
  return 1
}

# send ADDR: the proxy's new requests go to ADDR. The file is replaced in
# one step (a reload never reads half of it); max_fails=0 as the proxy's
# other upstreams have it (a single address is never marked down). Fails
# when the file or the reload does.
send() {
  local tmp
  tmp=$(mktemp "$ROLLOVER_SWITCH_FILE.XXXXXX") &&
    printf 'server %s max_fails=0;\n' "$1" > "$tmp" &&
    chmod 0644 "$tmp" &&
    mv -f "$tmp" "$ROLLOVER_SWITCH_FILE" &&
    bash -c "$ROLLOVER_RELOAD" || return 1
  # A reload is asked for, not waited for: the proxy's new workers take
  # over within a moment, and nothing is stopped before they have.
  sleep 1
}

if [ "${ROLLOVER_BRIDGE_SERVES:-}" = 1 ] && answers "$ROLLOVER_BRIDGE"; then
  say "1/5 2/5 the bridge of the rollover before ($ROLLOVER_BRIDGE) takes the requests and is left as it is"
else
  say "1/5 the bridge starts on the new release"
  if ! bash -c "$ROLLOVER_BRIDGE_UP" || ! ready "$ROLLOVER_BRIDGE"; then
    say "the bridge at $ROLLOVER_BRIDGE did not start or was not ready in ${ready_seconds}s; it is removed and nothing else was changed"
    bash -c "$ROLLOVER_BRIDGE_DOWN" || true
    exit 1
  fi

  say "2/5 new requests go to the bridge ($ROLLOVER_BRIDGE)"
  if ! send "$ROLLOVER_BRIDGE"; then
    say "the proxy could not be told of the bridge; the switch file names $ROLLOVER_PRIMARY again and the bridge is removed"
    send "$ROLLOVER_PRIMARY" || true
    bash -c "$ROLLOVER_BRIDGE_DOWN" || true
    exit 1
  fi
fi

say "3/5 the first container is replaced"
if ! bash -c "$ROLLOVER_PRIMARY_UP" || ! ready "$ROLLOVER_PRIMARY"; then
  say "the first container at $ROLLOVER_PRIMARY is not ready; the bridge keeps taking the requests and is left running"
  exit 2
fi

say "4/5 new requests go to the first container ($ROLLOVER_PRIMARY)"
if ! send "$ROLLOVER_PRIMARY"; then
  say "the proxy could not be told of the first container; the bridge keeps taking the requests and is left running"
  send "$ROLLOVER_BRIDGE" || true
  exit 2
fi

say "5/5 the bridge stops"
bash -c "$ROLLOVER_BRIDGE_DOWN"
say "done"
