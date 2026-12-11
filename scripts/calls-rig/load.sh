#!/bin/bash
# scripts/calls-rig/load.sh MODE - synthetic meetings against a LiveKit of
# the deploy's version and settings, on a test machine alone (never the
# live server): how much a meeting costs, and where the settings stop it.
# docs/decisions.md, "Talk's calls: what is still weak" (2026-12-10), has
# the figures of the first run.
#
# The machine: Linux with Docker, as root, 16 cores or more (the load
# comes from the same machine). LiveKit's command line tool must be
# beside this script as ./lk (github.com/livekit/livekit-cli, a release's
# lk_<version>_linux_amd64.tar.gz) or named in LK_CLI. LiveKit runs on the
# host's network on Hearth's ports (7895, 7896, UDP 50700-50800 or 7882).
#
#   main     meetings of 10, 25 and 50 with the live settings
#   mux      50 with one UDP port instead of the range (LKMEM=4g for more
#            than the live container's 1 GB)
#   ports    microphones only, 60 and 120 people: how many the UDP range
#            lets in, against one UDP port
#   sockets  the UDP sockets one connection opens on a host with many
#            interfaces, with the live address filter and with the node's
#            address alone allowed
#   full     every UDP port taken, then two browsers join (cut.sh's page):
#            LiveKit's log says how they connected
#
# A meeting of N here is N senders (a camera in three layers and a
# microphone each) and N viewers who take up to 9 (3x3) or 25 (5x5)
# pictures and every sound: 2N connections. Each run writes out/<name>.lk.txt
# (the tool's own summary: bitrate and lost packets per viewer) and
# out/<name>.samples (every second: LiveKit's CPU in hundredths of a core,
# the machine's idle CPU, LiveKit's memory, its UDP sockets, the bytes
# through the loopback, which carries everything here).
#
# RIG_EXCLUDES: the address ranges LiveKit leaves out of its candidates,
# space-separated, as the live settings have them (deploy/livekit/
# livekit.yaml, rtc.ips.excludes); copy them from there for a run like
# the live server's. Unset: none left out. The file carries no addresses
# of its own.
set -u
RIG_EXCLUDES=${RIG_EXCLUDES:-}
here=$(cd "$(dirname "$0")" && pwd); cd "$here"
LK=$(sed -n 's/^FROM //p' ../../deploy/livekit/Dockerfile)
CLI=${LK_CLI:-$here/lk}
[ -x "$CLI" ] || { echo "load.sh: no LiveKit command line tool at $CLI" >&2; exit 2; }
# A fresh key pair secret for each run: the rig's LiveKit lives only as long.
SECRET=$(head -c 24 /dev/urandom | od -An -tx1 | tr -d " \n")
IP=$(ip -o -4 addr show scope global | awk '{print $4}' | cut -d/ -f1 | head -1)
out=out; mkdir -p $out

# yaml writes LiveKit's settings: deploy/livekit/livekit.yaml's rtc and
# room parts (no TURN: no certificate here; no webhook). $1: live (a UDP
# port per connection, 50700-50800) or mux (one UDP port); $2: only (the
# node's address alone allowed) or nothing.
yaml() {
  cat <<Y
port: 7895
bind_addresses:
  - 127.0.0.1
rtc:
  tcp_port: 7896
$( [ "$1" = live ] && printf '  port_range_start: 50700\n  port_range_end: 50800\n' || printf '  udp_port: 7882\n' )
  use_external_ip: false
  node_ip: $IP
  enable_loopback_candidate: false
  ips:
$( [ "${2:-}" = only ] && printf '    includes:\n      - %s/32\n' "$IP" )
$( [ -n "$RIG_EXCLUDES" ] && printf '    excludes:\n' && printf '      - %s\n' $RIG_EXCLUDES )
  congestion_control:
    enabled: true
    allow_pause: true
room:
  empty_timeout: 30
  departure_timeout: 20
logging:
  level: info
Y
}

# server starts LiveKit with those settings and the live container's
# memory limit (LKMEM for another).
server() {
  docker rm -f lk >/dev/null 2>&1; yaml "$@" > lk.yaml
  docker run -d --name lk --network host --memory "${LKMEM:-1g}" -e LIVEKIT_KEYS="load: $SECRET" -v "$PWD/lk.yaml:/etc/livekit.yaml:ro" "$LK" --config /etc/livekit.yaml >/dev/null
  sleep 4
}

# sample writes LiveKit's cost every second until it is stopped.
sample() {
  local pid tck prev now rss socks lo idle pidle
  pid=$(docker inspect -f '{{.State.Pid}}' lk); tck=$(getconf CLK_TCK)
  prev=$(awk '{print $14+$15}' /proc/"$pid"/stat); pidle=$(awk '/^cpu /{print $5+$6}' /proc/stat)
  while sleep 1; do
    now=$(awk '{print $14+$15}' /proc/"$pid"/stat 2>/dev/null) || break
    idle=$(awk '/^cpu /{print $5+$6}' /proc/stat)
    rss=$(awk '/VmRSS/{print $2}' /proc/"$pid"/status)
    socks=$(ss -Hlunp 2>/dev/null | grep -c livekit-server)
    lo=$(cat /sys/class/net/lo/statistics/rx_bytes)
    echo "$(date +%s) cpu=$(( (now-prev)*100/tck )) idle=$(( (idle-pidle)*100/tck )) rss_kb=$rss udp_socks=$socks lo_rx=$lo"
    prev=$now; pidle=$idle
  done > "$1"
}

# lk runs the load tester in a room for a while. $1: the run's name; the
# rest: its options.
lk() {
  local tag=$1; shift
  LIVEKIT_LEGACY_AUTH=1 timeout 180 "$CLI" perf load-test --legacy-auth --url ws://127.0.0.1:7895 --api-key load --api-secret $SECRET --room "load-$tag" "$@" > "$out/$tag.lk.txt" 2>&1
  echo "lk exit $?" >> "$out/$tag.lk.txt"
}

# meeting: N senders and N viewers for 70 s, sampled; then the room's
# 20 s of emptying.
meeting() {
  local n=$1 layout=$2 tag=$3
  echo "== $tag: $n senders and $n viewers, layout $layout ($(date +%T))"
  sample "$out/$tag.samples" & local sp=$!
  lk "$tag" --video-publishers "$n" --audio-publishers "$n" --subscribers "$n" --layout "$layout" --num-per-second 5 --duration 70s
  kill $sp 2>/dev/null
  docker inspect lk --format 'killed for memory: {{.State.OOMKilled}}' >> "$out/$tag.lk.txt"
  sleep 28
}

# voices: N speakers and N listeners, microphones only, for 40 s.
voices() {
  local n=$1 tag=$2
  echo "== $tag: $n speakers and $n listeners ($(date +%T))"
  sample "$out/$tag.samples" & local sp=$!
  lk "$tag" --audio-publishers "$n" --subscribers "$n" --num-per-second 10 --duration 40s
  kill $sp 2>/dev/null
  echo "could not connect: $(grep -c 'could not connect' "$out/$tag.lk.txt")"
  sleep 26
}

# ranged counts LiveKit's UDP sockets in the range, by address.
ranged() {
  ss -Hlunp | grep livekit-server | awk '{print $4}' | awk -F: '$NF>=50700 && $NF<=50800' | sed 's/:[0-9]*$//; s/%.*//; s/\[fe80::[0-9a-f:]*/[link-local-v6/' | sort | uniq -c
}

case "${1:-}" in
main)
  server live
  meeting 10 3x3 m10; meeting 25 5x5 m25; meeting 50 5x5 m50 ;;
mux)
  server mux
  meeting 50 5x5 x50 ;;
ports)
  server live; voices 60 a60-live; voices 120 a120-live
  server mux; voices 120 a120-mux ;;
sockets)
  # Eight container networks with a container on each: sixteen more
  # interfaces with a link-local address.
  for i in 1 2 3 4 5 6 7 8; do docker network create ifnet$i >/dev/null; docker run -d --name ifc$i --network ifnet$i --entrypoint sleep "$LK" 600 >/dev/null; done
  sleep 3
  echo "link-local addresses on this machine: $(ip -o -6 addr show scope link | wc -l)"
  for filter in "" only; do
    server live $filter
    lk "sockets-${filter:-filter}" --audio-publishers 10 --subscribers 10 --num-per-second 10 --duration 22s &
    sleep 16
    echo "-- 20 participants, ${filter:-the live filter}: UDP sockets in the range by address"; ranged
    wait
  done
  docker rm -f ifc1 ifc2 ifc3 ifc4 ifc5 ifc6 ifc7 ifc8 >/dev/null 2>&1; for i in 1 2 3 4 5 6 7 8; do docker network rm ifnet$i >/dev/null; done ;;
full)
  server live
  lk full --audio-publishers 26 --subscribers 26 --num-per-second 10 --duration 75s &
  sleep 20
  echo "UDP sockets taken in the range: $(ranged | awk '{s+=$1} END{print s+0}')"
  for n in y z; do
    docker run -d --name full-$n --network host --cpus 2 --memory 2g --shm-size 1g -e RIG_SECRET=$SECRET -e RIG_KEY=load -e RIG_PORT=808$([ $n = y ] && echo 1 || echo 2) \
      -e PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1 -v "$here:/rig:ro" --entrypoint bash "${RIG_BROWSERS:-mcr.microsoft.com/playwright:v1.65.1-noble}" \
      -c "mkdir -p /w && cd /w && cp /rig/client.mjs . && npm i --silent --no-audit --no-fund playwright@1.65.1 >/dev/null 2>&1; exec node client.mjs $n ws://127.0.0.1:7895" >/dev/null
  done
  sleep 40
  for n in y z; do echo "== browser $n"; docker logs full-$n 2>&1 | grep '"ev"' | cut -c1-200 | head -8; done
  echo "how LiveKit says the browsers connected:"; docker logs lk 2>&1 | grep '"participant": "[yz]"' | grep -o '"connectionType": "[a-z]*"' | sort | uniq -c
  wait
  docker rm -f full-y full-z >/dev/null 2>&1 ;;
*)
  sed -n '2,/^set -u/p' "$0" | sed '$d; s/^# \{0,1\}//' >&2; exit 2 ;;
esac
docker rm -f lk >/dev/null 2>&1
echo "== done ($(date +%T))"
