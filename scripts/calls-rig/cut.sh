#!/bin/bash
# scripts/calls-rig/cut.sh [cuts|netchange] - what a call does when one
# side's network fails: two Chromium participants (a, b) with LiveKit's
# client and Hearth's room options (page.html) in a room of a LiveKit of
# the deploy's version; a's network is cut, made lossy or slow, or
# changed. Never the live server. docs/decisions.md, "Talk's calls: what
# is still weak" (2026-12-10), has the figures of the first run.
#
# The machine: Linux with Docker and tc's netem (modprobe sch_netem), as
# root. The pages log every 100 ms how many packets of the other's sound
# and picture have come in, and what LiveKit told them; analyse.py reads
# that against the steps' times:  python3 analyse.py out-cuts
#
#   cuts       LiveKit in a container; a's link shaped from the host with
#              netem on both ends of its veth: nothing for 3, 10, 30 and
#              70 s, 20 % and 40 % loss, 400 ms delay with 5 % loss
#   netchange  LiveKit on the host's network with one address (node_ip),
#              as live; a moves to another container network (a new
#              interface and address), then loses every network for 5 s
set -u
here=$(cd "$(dirname "$0")" && pwd); cd "$here"
mode=${1:-cuts}
IMG=${RIG_BROWSERS:-mcr.microsoft.com/playwright:v1.65.1-noble}
LK=$(sed -n 's/^FROM //p' ../../deploy/livekit/Dockerfile)
# A fresh key pair secret for each run: the rig's LiveKit lives only as long.
SECRET=$(head -c 24 /dev/urandom | od -An -tx1 | tr -d " \n")
IP=$(ip -o -4 addr show scope global | awk '{print $4}' | cut -d/ -f1 | head -1)
# LiveKit's client as the web has it, for the page.
[ -s lk.js ] || curl -fsSL "https://cdn.jsdelivr.net/npm/livekit-client@$(sed -n 's/.*"livekit-client": "\(.*\)".*/\1/p' ../../web/package.json)/dist/livekit-client.umd.js" -o lk.js || exit 1
out=$here/out-$mode; rm -rf "$out"; mkdir -p "$out"
clean() { docker rm -f rig-lk rig-a rig-b >/dev/null 2>&1; docker network rm rignet1 rignet2 >/dev/null 2>&1; }
clean
trap clean EXIT

# LiveKit's settings: the deploy's rtc and room parts, on ports of the
# rig's own (no TURN, no webhook). In a container every address of its
# own is offered; on the host's network only the machine's (node_ip).
cat > "$out/livekit.yaml" <<Y
port: 7890
bind_addresses:
  - 0.0.0.0
rtc:
  tcp_port: 7897
  port_range_start: 51000
  port_range_end: 51100
  use_external_ip: false
$( [ "$mode" = netchange ] && printf '  node_ip: %s\n' "$IP" )
  enable_loopback_candidate: false
  congestion_control:
    enabled: true
    allow_pause: true
room:
  empty_timeout: 30
  departure_timeout: 20
Y
docker network create rignet1 >/dev/null && docker network create rignet2 >/dev/null || exit 1
if [ "$mode" = netchange ]; then net="--network host"; url=ws://$IP:7890; else net="--network rignet1 --network-alias lk"; url=ws://lk:7890; fi
# shellcheck disable=SC2086
docker run -d --name rig-lk $net --cpus 2 --memory 1g -e LIVEKIT_KEYS="rig: $SECRET" -v "$out/livekit.yaml:/etc/livekit.yaml:ro" "$LK" --config /etc/livekit.yaml >/dev/null || exit 1
for n in a b; do
  docker run -d --name rig-$n --network rignet1 --cpus 2 --memory 2g --shm-size 1g -e RIG_SECRET=$SECRET -e PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1 -v "$here:/rig:ro" --entrypoint bash "$IMG" \
    -c "mkdir -p /w && cd /w && cp /rig/client.mjs . && npm i --silent --no-audit --no-fund playwright@1.65.1 >/dev/null 2>&1; exec node client.mjs $n $url" >/dev/null || exit 1
done
mark() { echo "$(date +%s%3N) $*" | tee -a "$out/marks.txt"; }

# netem on both directions of a's link: its interface, and the host's end
# of the veth.
apid() { docker inspect -f '{{.State.Pid}}' rig-a; }
aeth() { nsenter -t "$(apid)" -n ip -o -4 addr show scope global | awk '{print $2}' | head -1; }
peer() { local idx; idx=$(nsenter -t "$(apid)" -n ip -o link show "$1" | sed -n 's/^[0-9]*: [^@]*@if\([0-9]*\):.*/\1/p'); ip -o link | awk -F': ' -v i="$idx" '$1==i{sub(/@.*/,"",$2); print $2}'; }
shape() { local e p; e=$(aeth); p=$(peer "$e"); nsenter -t "$(apid)" -n tc qdisc replace dev "$e" root netem "$@" && tc qdisc replace dev "$p" root netem "$@"; }
clear_() { local e p; e=$(aeth); p=$(peer "$e"); nsenter -t "$(apid)" -n tc qdisc del dev "$e" root 2>/dev/null; tc qdisc del dev "$p" root 2>/dev/null; }
# step NAME SECONDS NETEM...: the trouble for that long, then a rest.
step() { local name=$1 secs=$2; shift 2; mark "start $name"; shape "$@"; sleep "$secs"; clear_; mark "end $name"; sleep "${REST:-45}"; }

modprobe sch_netem || { echo "cut.sh: this kernel has no netem" >&2; exit 1; }
sleep 45
mark "steady"
if [ "$mode" = netchange ]; then
  mark "start netchange"; docker network connect rignet2 rig-a; docker network disconnect rignet1 rig-a; mark "end netchange"; sleep 60
  mark "start netgap5"; docker network disconnect rignet2 rig-a; sleep 5; docker network connect rignet1 rig-a; mark "end netgap5"; sleep 60
else
  step cut3 3 loss 100%
  step cut10 10 loss 100%
  step cut30 30 loss 100%
  REST=100 step cut70 70 loss 100%
  step loss20 30 loss 20%
  step loss40 30 loss 40%
  step slow 30 delay 400ms 100ms loss 5%
fi
mark "done"
for n in a b; do docker logs rig-$n > "$out/$n.log" 2>&1; done
docker logs rig-lk > "$out/lk.log" 2>&1
