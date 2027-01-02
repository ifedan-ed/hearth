#!/usr/bin/env bash
# run.sh TAG [NEXT]: Hearth on an empty machine, by the manual's own commands
# (block.py takes them from docs/manual/admin), used in a browser after each
# part (check.mjs). PARTS says what comes after the quick start: recording,
# restore, mail, extras, proxies or source; with NEXT, the update to that
# image and the way back. A part that fails does not stop the others, and the
# end lists them. .github/workflows/full-install.yml runs them all: do it
# before every release.
#
# What a machine without a public address cannot do as written: the
# certificates come from Caddy's own authority, and the names from
# /etc/hosts.
set -uo pipefail
TAG=$1 NEXT=${2:-}
here=$(cd "$(dirname "$0")" && pwd); repo=$(cd "$here/../../.." && pwd)
man=$repo/docs/manual/admin; out=$repo/.work/out; mkdir -p "$out"
IP=$(ip -4 route get 1.1.1.1 | grep -oP 'src \K\S+')
names="hearth.example.org office.example.org calls.example.org mail.example.org autoconfig.example.org autodiscover.example.org mta-sts.example.org ua-auto-config.example.org vault.example.org"
edit() { python3 "$here/edit.py" "$@"; }
block() { python3 "$here/block.py" "$man/$1" "$2" "${3:-0}"; }
declare -a results
part() { # part NAME FUNCTION
  echo "::group::$1"; local t=$SECONDS
  # Not inside the if: there bash forgets -e.
  (set -eo pipefail; "$2"); local rc=$?
  if [ $rc = 0 ]; then results+=("ok    $1 ($((SECONDS - t)) s)"); else
    results+=("FAIL  $1 ($((SECONDS - t)) s)"); echo "::error::$1"
    (cd /srv/hearth 2>/dev/null && docker compose ps -a && docker compose logs --no-color --tail 60) || true
    state
  fi
  echo "::endgroup::"; echo "${results[-1]}"
}
does() { # does FILE HEADING [N]: show a block and run it
  local b; b=$(block "$@"); echo "--- $1, $2 [${3:-0}]"; echo "$b"
  limited "$b"
}
# limited COMMANDS: run them, and after ${LIMIT:-900} s say what hangs and stop
# them (timeout(1) may not: under sudo they are root's).
limited() {
  local p i rc=0
  setsid bash -eo pipefail -c "$1" & p=$!
  for ((i = 0; i < ${LIMIT:-900}; i++)); do [ -d /proc/$p ] || break; sleep 1; done
  if [ -d /proc/$p ]; then
    { echo "HANG: still running after ${LIMIT:-900} s"; state; } >&2
    sudo pkill -KILL -s $p; wait $p || true; return 124
  fi
  wait $p || rc=$?; return $rc
}
state() {
  ps axo pid,ppid,etimes,stat,wchan:30,args | grep -i '[c]addy\|[s]ystemctl\|[s]udo' || true
  systemctl --no-pager list-jobs || true
  systemctl show caddy -p ActiveState,SubState,Job,StatusText,ControlPID,MainPID || true
  sudo -n journalctl --no-pager -u caddy -n 40 | cut -c1-300 || true
}
ready() { curl -fsS --retry 60 --retry-connrefused --retry-delay 2 http://127.0.0.1:8080/readyz; echo; }
check() { (cd "$here" && BASE=https://hearth.example.org OUT=$out TAG=$TAG node check.mjs "$@"); }
set_env() { sed -i "s|^$1=.*|$1=$2|" .env; grep -q "^$1=." .env; }

folder() { does quick-start.md "Preparing the folder"; }
files() {
  cd /srv/hearth
  # A release's files come from its tag; an unpublished one's from here.
  b=$(block quick-start.md "Writing the compose file")
  b=$(sed "s/^release=.*/release=$TAG/" <<<"$b")
  [[ $TAG == v* ]] || b=$(sed "s|^  base=.*|  base=file://$repo/deploy|" <<<"$b")
  echo "$b"; bash -eo pipefail -c "$b"
  set_env POSTGRES_PASSWORD "$(openssl rand -hex 24)"; set_env VALKEY_PASSWORD "$(openssl rand -hex 32)"; set_env HEARTH_TAG "$TAG"
  ls -la . postgres secrets
}
start() { cd /srv/hearth; does quick-start.md "Starting Hearth"; }
admin() {
  cd /srv/hearth; (umask 077; openssl rand -base64 24 | tr -d '\n' | tee "$here/pw" > admin-password.txt)
  does quick-start.md "Making the first administrator"
  [ ! -e admin-password.txt ]
  for u in ana ben; do docker compose exec -T hearth /hearth user create --username $u --email $u@example.org < "$here/pw"; done
}
https() {
  echo "$IP $names" | sudo tee -a /etc/hosts
  sudo apt-get install -y -q caddy >/dev/null; caddy version
  { block install.md "Configuring Caddy" | sed '0,/^{/s//{\n\tlocal_certs/'; block office.md "Configuring the proxy for the engine"; block calls.md "Configuring the proxy"; } | sudo tee /etc/caddy/Caddyfile
  does install.md "Configuring Caddy" 2; echo "caddy is loaded"
  for i in $(seq 30); do sudo test -s /var/lib/caddy/.local/share/caddy/pki/authorities/local/root.crt && break; sleep 1; done
  sudo cp /var/lib/caddy/.local/share/caddy/pki/authorities/local/root.crt /usr/local/share/ca-certificates/test-caddy.crt
  sudo update-ca-certificates
  curl -fsS --retry 10 --retry-all-errors -o /dev/null -w 'https %{http_code} HTTP/%{http_version}\n' https://hearth.example.org/
  curl -sS -o /dev/null -w 'http %{http_code} to %{redirect_url}\n' http://hearth.example.org/
}
plain() { check plain; }
# Only for this machine: the invented names inside the containers, and Caddy's own authority.
names_inside() {
  cat > docker-compose.override.yml <<Y
services:
  hearth:
    extra_hosts: [$(for n in $names; do printf '"%s:%s",' "$n" "$IP"; done | sed 's/,$//')]
    volumes: ["/etc/ssl/certs/ca-certificates.crt:/etc/ssl/certs/ca-certificates.crt:ro"]
Y
}
office() {
  cd /srv/hearth; names_inside
  does office.md "Installing the engine container"
  set_env OFFICE_JWT_SECRET "$(openssl rand -hex 32)"; set_env COMPOSE_PROFILES office
  sed -i 's|^  # \(OFFICE_SHARED_DIR:\)|  \1|; s|^      # \(- ./data/office:/data/office\)|      \1|' docker-compose.yml
  does office.md "Connecting Hearth to the engine" 0
  for i in $(seq 60); do docker compose exec -T hearth /hearth office show | tee "$out/office-show.txt" | grep -q '^status Connected' && break; sleep 3; done
  does office.md "Connecting Hearth to the engine" 1
  curl -fsS https://office.example.org/healthcheck; echo
}
office_use() { check office; }
calls() {
  cd /srv/hearth
  set_env CALLS_LIVEKIT_SECRET "$(openssl rand -hex 32)"; set_env CALLS_REDIS_PASSWORD "$(openssl rand -hex 24)"; set_env COMPOSE_PROFILES office,calls
  sed -i "s/203\.0\.113\.10/$IP/g" livekit.yaml docker-compose.yml
  python3 - "$man/calls.md" <<'P'
import re, sys
codecs = re.search(r"^  enabled_codecs:\n(?:    - .*\n)+", open(sys.argv[1]).read(), re.M).group(0)
s = open("livekit.yaml").read(); a = "  departure_timeout: 20\n"; assert s.count(a) == 1
open("livekit.yaml", "w").write(s.replace(a, a + codecs))
P
  sed -i 's/^  # \(TALK\|TALK_SEALED_COPY_DEFAULT\|CALLS_LIVEKIT_URL\|CALLS_LIVEKIT_API_URL\|CALLS_LIVEKIT_KEY\):/  \1:/' docker-compose.yml
  docker compose config --quiet; docker compose up -d --wait; ready
  curl -fsS https://calls.example.org/; echo
}
calls_use() { check call; }
recorder() {
  cd /srv/hearth; does calls.md "Recording calls" 0
  sed -i 's|^  # \(CALLS_RECORDINGS_DIR:\)|  \1|; s|^      # \(- ./data/recordings:/data/recordings\)|      \1|' docker-compose.yml
  # The recorder's browser: Caddy's own authority is not in its image.
  cat >> docker-compose.override.yml <<'Y'
  hearth-recorder:
    environment:
      EGRESS_CONFIG_BODY: |
        api_key: hearth-calls
        api_secret: ${CALLS_LIVEKIT_SECRET}
        ws_url: ws://127.0.0.1:7895
        insecure: true
        chrome_flags:
          ignore-certificate-errors: true
        redis:
          address: 127.0.0.1:7899
          password: ${CALLS_REDIS_PASSWORD}
        cpu_cost:
          room_composite_cpu_cost: 2
Y
  set_env COMPOSE_PROFILES office,calls,recorder; docker compose up -d --wait; ready
}
recorder_use() { check record; }
dialin() {
  cd /srv/hearth; set_env COMPOSE_PROFILES office,calls,recorder,dialin
  [[ $TAG == v* ]] || (cd "$repo" && docker build -q -f deploy/dialin/Dockerfile -t hearth-dialin:local .)
  docker compose up -d --wait; sleep 10; docker compose ps -a
  docker compose logs --no-color --tail 15 hearth-sip hearth-dialin
  [ "$(docker inspect -f '{{.State.Running}} {{.RestartCount}}' hearth-hearth-sip-1 hearth-hearth-dialin-1 | sort -u)" = "true 0" ]
}
two_cores() { # the smallest server the manual names has two
  cd /srv/hearth
  docker compose config --format json | python3 -c '
import json, sys
bad = [(n, s["cpus"]) for n, s in json.load(sys.stdin)["services"].items() if float(s.get("cpus") or 0) > 2 and n != "hearth-recorder"]
print("asks for more than two cores:", bad)
sys.exit(bool(bad))'
}
backup() {
  cd /srv/hearth; sudo apt-get install -y -q age >/dev/null
  (cd "$here" && rm -f age-identity.txt && age-keygen -o age-identity.txt)
  mkdir -p data/backups; sudo chown 65532:65532 data/backups
  sed -i 's|^  BACKUP_WORK_DIR: .*|&\n  BACKUP_LOCAL_ROOTS: /data/backups|; s|^      - ./data/files:/data/files$|&\n      - ./data/backups:/data/backups|' docker-compose.yml
  docker compose up -d --wait; ready
  AGE=$(grep -o 'age1.*' "$here/age-identity.txt") check backup
  does quick-start.md "Setting up backups"
  for i in $(seq 100); do docker compose exec -T hearth /hearth backup status > "$out/backup-status.txt"; grep -qi running "$out/backup-status.txt" || break; sleep 3; done
  cat "$out/backup-status.txt"
  docker compose exec -T hearth /hearth backup kit > "$here/hearth-restore-kit.json"; python3 -m json.tool "$here/hearth-restore-kit.json" >/dev/null
  # The folder without the data and the key (backups.md, What to keep for a restore).
  sudo tar -C /srv/hearth -cz --exclude=./data --exclude=./secrets/master.key . | age -r "$(grep -o 'age1.*' "$here/age-identity.txt")" > "$here/hearth-settings.tar.gz.age"
}
restore() {
  cd /srv/hearth; sudo sha256sum secrets/master.key | cut -d' ' -f1 > "$here/key.sum"
  docker compose down; docker volume ls -q | grep '^hearth_' | xargs -r docker volume rm >/dev/null
  cd /; sudo mv /srv/hearth /srv/old
  sudo mkdir /srv/hearth && cd /srv/hearth
  age -d -i "$here/age-identity.txt" "$here/hearth-settings.tar.gz.age" | sudo tar -xz -C /srv/hearth
  does backups.md "Restoring a whole server" 1
  sudo mkdir -p data/office/themes data/office/fonts; sudo chown -R 65532:65532 data/office
  sudo install -d -o 65532 -g 0 -m 2770 data/recordings
  sudo cp -a /srv/old/data/backups data/backups
  sudo mkdir restore; sudo cp "$here/hearth-restore-kit.json" restore/kit.json; sudo cp "$here/age-identity.txt" restore/
  does backups.md "Restoring a whole server" 2
  b=$(block backups.md "Restoring a whole server" 3 | sed 's|-v "$PWD/restore:/restore"|& -v "$PWD/data/backups:/data/backups"|'); echo "$b"; bash -eo pipefail -c "$b"
  [ "$(sudo sha256sum secrets/master.key | cut -d' ' -f1)" = "$(cat "$here/key.sum")" ]
  does backups.md "Restoring a whole server" 4
  docker compose up -d --wait; ready
  sudo rm -r restore
}
after() { check after; }
update() {
  cd /srv/hearth; sed -i "s/^HEARTH_TAG=.*/HEARTH_TAG=$NEXT/" .env
  # The image is here already: it is not published.
  b=$(block quick-start.md "Upgrading" | grep -v 'pull hearth'); echo "$b"; bash -eo pipefail -c "$b"
  docker compose exec -T hearth /hearth version 2>/dev/null || true
  docker compose logs hearth --no-color --since 5m | { grep -i -E 'migrat|error|warn' || echo 'no warnings or errors'; } | tail -40
}
old_assistant() { # v1.1.1's office.md had people add this; upgrades.md has them take it out
  cd /srv/hearth; curl -fsSL "https://raw.githubusercontent.com/ifedan-ed/hearth/$TAG/docs/manual/admin/office.md" > old-office.md
  grep -q aiSettings old-office.md || { echo "nothing of it in $TAG"; return; }
  echo "OFFICE_ENGINE_KEY=$(openssl rand -hex 32)" >> .env
  python3 "$here/block.py" old-office.md "Enabling the editor's assistant" 0 | edit env
  python3 - "$(python3 "$here/block.py" old-office.md "Enabling the editor's assistant" 1)" <<'P'
import sys, textwrap
s = open("docker-compose.yml").read(); a = "      JWT_SECRET: ${OFFICE_JWT_SECRET}\n"; assert s.count(a) == 1
open("docker-compose.yml", "w").write(s.replace(a, a + textwrap.indent(textwrap.dedent(sys.argv[1]).strip("\n"), "      ") + "\n"))
P
  docker compose up -d --wait; ready; docker compose exec -T hearth-office printenv NODE_CONFIG | head -c 60; echo
}
new_services() { # quick-start.md: the new Office and call servers; upgrades.md: aiSettings out
  cd /srv/hearth
  b=$(block quick-start.md "Upgrading" 1 | sed "s/^old=.*/old=$TAG new=$NEXT/")
  [[ $NEXT == v* ]] || b=$(sed "s|https://raw[^ ]*/\$new/|file://$repo/|" <<<"$b")
  echo "$b"; bash -o pipefail -c "$b" | tee changes.diff || true
  python3 - <<'P'
import re
s = open("docker-compose.yml").read(); n = 0
for hunk in re.split(r"^[0-9,]+[acd][0-9,]+$", open("changes.diff").read(), flags=re.M):
    old, new = (re.findall(r"^%s\s+image: (\S+)$" % c, hunk, re.M) for c in "<>")
    if len(old) == len(new) == 1: assert s.count(old[0]) == 1; s = s.replace(old[0], new[0]); n += 1; print(old[0], "->", new[0])
assert n, "no image changed"
s = re.sub(r'^      NODE_CONFIG: >-\n(?:        .*\n)+', "", s, flags=re.M)
s = re.sub(r"^  OFFICE_ENGINE_KEY: .*\n", "", s, flags=re.M); assert "aiSettings" not in s
open("docker-compose.yml", "w").write(s)
P
  sed -i '/^OFFICE_ENGINE_KEY=/d' .env
  docker compose up -d --wait; ready; docker compose ps --format 'table {{.Service}}\t{{.Image}}\t{{.Status}}'
  docker compose exec -T hearth-office env > office.env; ! grep -q aiSettings office.env || { echo "aiSettings is still there"; return 1; }
  for i in $(seq 60); do docker compose exec -T hearth /hearth office show | tee "$out/office-show.txt" | grep -q '^status Connected' && break; sleep 3; done
  grep '^status Connected' "$out/office-show.txt"
}
reopen() { check reopen; }
back() { # Going back to the previous version, on the database as it is
  cd /srv/hearth; sed -i "s/^HEARTH_TAG=.*/HEARTH_TAG=$TAG/" .env; docker compose up -d --wait hearth; ready
}
back_dump() { # upgrades.md, with the dump the update made: the newer version's tables are gone
  cd /srv/hearth; docker compose stop hearth
  local dump b; dump=$(ls -t hearth-*.dump | head -1)
  b=$(block upgrades.md "Going back to the previous version" 0 | sed "s/hearth-<date>.dump/$dump/"); echo "$b"; limited "$b"
  docker compose up -d --wait hearth; ready
  does upgrades.md "Going back to the previous version" 1
  does upgrades.md "Going back to the previous version" 2
  local due="SELECT count(*) FROM jobs WHERE kind = 'files.scan' AND (state = 'running' OR state = 'pending' AND run_at <= now())"
  for _ in $(seq 60); do [ "$(docker compose exec -T hearth-postgres psql -U hearth -d hearth -Atc "$due")" = 0 ] && break; sleep 2; done
  cp "$here/minutes-first" "$here/minutes" # the later documents came after the dump
}
mail() {
  cd /srv/hearth
  does mail-server.md "Making the private channel" 0
  block mail-server.md "Making the private channel" 1 | edit env
  echo '- ./secrets/mail-service-key:/run/hearth/mail-service-key:ro' | edit volumes
  python3 - <<'P'
s = open("docker-compose.yml").read(); a = "    ports:\n      - 127.0.0.1:8080:8080\n"; assert a in s
s = s.replace(a, "    networks:\n      default: {}\n      mail-channel:\n        ipv4_address: 172.31.187.2\n" + a, 1)
open("docker-compose.yml", "w").write(s)
P
  block mail-server.md "Making the private channel" 3 | sed 's/^/  /' >> docker-compose.yml
  docker compose config --quiet; does mail-server.md "Making the private channel" 4
  rm -rf "$here/hm"; git clone -q --depth 1 https://github.com/ifedan-ed/hearth-mail.git "$here/hm"
  sudo mkdir /srv/hearth-mail && sudo chown "$(id -u):$(id -g)" /srv/hearth-mail
  cp -r "$here/hm/deploy/compose/." /srv/hearth-mail; cd /srv/hearth-mail; cp .env.example .env
  if [ -n "${MAIL_RUN:-}" ]; then # the program a run of its release workflow built
    mkdir "$here/hm/dist"; gh run download "$MAIL_RUN" -R ifedan-ed/hearth-mail -n hearth-mail-binary -D "$here/hm/dist"
    chmod 755 "$here/hm/dist/hearth-mail"
    docker build -q -t hearth-mail:candidate -f "$here/hm/ci/image.Dockerfile" "$here/hm/dist"
    set_env HEARTH_MAIL_IMAGE hearth-mail:candidate
  fi
  grep ^HEARTH_MAIL_IMAGE .env
  mkdir -p secrets etc data; chmod 700 secrets
  head -c 24 /dev/urandom | base64 | tr -d '/+=\n' > secrets/pg-password
  sudo cp /srv/hearth/secrets/mail-service-key secrets/hearth-key
  sudo chown -R 2000:2000 etc data secrets/hearth-key; sudo chmod 700 etc
  docker compose up -d --wait; docker compose logs server | tail -30 > "$here/mail.log"
  PASSWORD=$(grep -i password "$here/mail.log" | grep -oP "(?i)password\W+(is\W+)?['\"\`]?\K[A-Za-z0-9]{8,}" | tail -1)
  [ -n "$PASSWORD" ] || { sed 's/[A-Za-z0-9]\{12,\}/***/g' "$here/mail.log"; false; }
  { printf 'HOST=mail.example.org\nDOMAIN=example.org\n'; sed -n '/^       jq -n --arg host/,/echo "set up"/p' "$here/hm/deploy/compose/README.md"; } > "$here/setup.sh"
  PASSWORD=$PASSWORD bash -eo pipefail "$here/setup.sh"
  python3 - "$here/hm/deploy/compose/README.md" <<'P' | sudo tee -a /etc/caddy/Caddyfile
import re, sys, textwrap
s = open(sys.argv[1]).read()
print(textwrap.dedent(re.search(r"^       http://mail\.example\.org.*?(?=^5\. )", s, re.M | re.S).group(0)))
P
  caddy validate --config /etc/caddy/Caddyfile && sudo systemctl reload caddy
  sed -n '/^       docker compose restart server/,/^   Within a minute/p' "$here/hm/deploy/compose/README.md" | grep -v '^   Within' > "$here/step5.sh"
  bash -eo pipefail "$here/step5.sh"
  cd /srv/hearth; does mail-server.md "Joining the two" 0
  block mail-server.md "Joining the two" 1 | edit env
  block mail-server.md "Joining the two" 2 | edit volumes
  docker compose up -d --wait; ready
}
mail_use() { check mail; }

# --- the optional services
jobs_apart() {
  cd /srv/hearth
  python3 - <<'P'
s = open("docker-compose.yml").read()
def one(a, b):
    global s
    assert s.count(a) >= 1, a; s = s.replace(a, b, 1)
one("    environment: *env\n    volumes:\n", "    environment:\n      <<: *env\n      HEARTH_ROLE: web\n      SCRATCH_DIR: /data/scratch/web\n    volumes: &volumes\n")
open("docker-compose.yml", "w").write(s)
P
  block install.md "Running background work apart" 1 | edit service
  docker compose config --quiet; docker compose up -d --wait; ready; docker compose ps
}
clamav() {
  cd /srv/hearth
  block virus-scan.md "Installing the ClamAV container" | edit service
  block virus-scan.md "Connecting Hearth to ClamAV" | edit env
  docker compose up -d --wait; ready; check clamav
}
languagetool() {
  cd /srv/hearth
  block office.md "Enabling spelling and grammar" 0 | edit service
  block office.md "Enabling spelling and grammar" 1 | edit env
  python3 - <<'P'
s = open("docker-compose.yml").read(); a = "    ports:\n      - 127.0.0.1:8080:8080\n"
assert a in s; s = s.replace(a, "    networks: [default, proofing]\n" + a, 1)
a = "      HEARTH_ROLE: jobs\n      SCRATCH_DIR: /data/scratch/jobs\n    volumes: *volumes\n"
if a in s: s = s.replace(a, a + "    networks: [default, proofing]\n", 1)
open("docker-compose.yml", "w").write(s)
P
  docker compose config --quiet; docker compose up -d --wait; ready; check languagetool
}
qdrant() {
  cd /srv/hearth
  does search.md "Enabling search by meaning" 0
  block search.md "Enabling search by meaning" 1 | edit service
  block search.md "Enabling search by meaning" 2 | edit env
  block search.md "Enabling search by meaning" 3 | edit volumes
  docker compose up -d --wait; ready; sleep 5
  docker compose exec -T hearth-qdrant bash -c 'exec 3<>/dev/tcp/127.0.0.1/6333; printf "GET /collections HTTP/1.1\r\nHost: q\r\napi-key: $(cat /run/secrets/qdrant-key)\r\nConnection: close\r\n\r\n" >&3; cat <&3' | tee /dev/stderr | grep -q '"status":"ok"'
  does search.md "Managing the index from the command line" 0
}
vault() {
  cd /srv/hearth
  b=$(block passwords.md "Installing the Vaultwarden container" 0)
  # An unpublished version's files come from here.
  if [[ $TAG == v* ]]; then b=$(sed "s/^release=.*/release=$TAG/" <<<"$b"); else b="cp -r $repo/deploy/vaultwarden vaultwarden"; fi
  echo "$b"; bash -eo pipefail -c "$b"; ls vaultwarden
  block passwords.md "Installing the Vaultwarden container" 1 | edit service
  does passwords.md "Creating the admin token" 0 | sed 's/^[0-9a-f]\{64\}$/(the token)/'
  docker compose build hearth-vaultwarden
  sudo cat secrets/vaultwarden-admin-token | python3 -c '
import os, pty, re, sys, time
token = sys.stdin.readline().strip().encode() + b"\n"; out = b""; sent = 0
pid, fd = pty.fork()
if pid == 0: os.execvp("docker", "docker run --rm -it hearth-vaultwarden:local /vaultwarden hash".split())
while True:
    try: d = os.read(fd, 4096)
    except OSError: break
    if not d: break
    out += d
    if out.count(b"assword") > sent and sent < 2 and out.rstrip().endswith(b":"): sent += 1; time.sleep(.3); os.write(fd, token)
os.waitpid(pid, 0)
got = re.search(rb"\$argon2id\$[^\x27\s]+", out)
sys.exit("no hash printed") if not got else print(got.group(0).decode())' > secrets/vaultwarden-admin-token-hash
  block passwords.md "Connecting Hearth to Vaultwarden" 0 | edit env
  block passwords.md "Connecting Hearth to Vaultwarden" 1 | edit volumes
  does passwords.md "Connecting Hearth to Vaultwarden" 2; ready
  block passwords.md "Configuring the proxy" | sudo tee -a /etc/caddy/Caddyfile >/dev/null
  does install.md "Configuring Caddy" 2; sleep 3
  curl -fsS https://vault.example.org/alive; echo
  [ "$(curl -sS -o /dev/null -w '%{http_code}' https://vault.example.org/admin)" = 404 ]
  check vault
}
signer() {
  # The image of an unpublished version is built from here.
  b=$(block apps.md "Running the signer" 0 | sed "s|<tag>|$TAG|"); [[ $TAG == v* ]] || b=${b/https:*hearth.git#$TAG/"$repo"}
  echo "$b"; bash -eo pipefail -c "$b"
  does apps.md "Running the signer" 1; cd /srv/hearth
  local c=/var/lib/caddy/.local/share/caddy/certificates
  sudo sh -c "cat \$(find $c -name hearth.example.org.crt) > signer-cert/fullchain.pem; cat \$(find $c -name hearth.example.org.key) > signer-cert/privkey.pem; chown -R 65533:65533 signer-cert"
  block apps.md "Running the signer" 2 | edit service
  block apps.md "Running the signer" 4 | edit volumes
  block apps.md "Running the signer" 5 | edit env
  python3 - "$(block apps.md "Running the signer" 3)" <<'P'
import re, sys, textwrap
s = open("docker-compose.yml").read()
assert "    networks: [default, proofing]\n" in s
s = s.replace("    networks: [default, proofing]\n", "    networks: [default, proofing, signing]\n", 1)
s = s.replace("\nvolumes:\n  office-engine-db:\n", "\nvolumes:\n  signer-state:\n  office-engine-db:\n", 1)
s = s.replace("\nnetworks:\n  default:\n", "\nnetworks:\n" + textwrap.indent(sys.argv[1].rstrip(), "  ") + "\n  default:\n", 1)
open("docker-compose.yml", "w").write(s)
P
  docker compose config --quiet; docker compose up -d --wait; ready; check signer
}
new_key() { # encryption.md, moving to a new master key
  cd /srv/hearth; local h="Changing the master key"
  does encryption.md "$h" 0; does encryption.md "$h" 1
  docker compose stop $(docker compose config --services | grep -x hearth-jobs || true)
  does encryption.md "$h" 2; does encryption.md "$h" 3; ready
}
commands() { # what the manual has an administrator type now and then
  cd /srv/hearth; local c out
  for c in "sync status" "sync intents" "digest show" "index show" "copilot show" "office show" "new-account-folders show" "backup status" "audit verify"; do
    echo "== hearth $c"; out=$(docker compose exec -T hearth /hearth $c 2>&1); head -c 400 <<<"$out"; echo
  done
  does audit.md "Exporting the log"; ls -l audit-q1.jsonl
  does audit.md "Verifying the log" 0
  does troubleshooting.md "Everyone has the same address in the audit log" 0 | tee /dev/stderr | grep -q 172.31.184.1
}
nginx() {
  sudo systemctl stop caddy; sudo apt-get install -y -q nginx >/dev/null; /usr/sbin/nginx -v
  local d=/etc/letsencrypt/live/hearth.example.org c=/var/lib/caddy/.local/share/caddy/certificates; sudo mkdir -p $d
  sudo sh -c "cat \$(find $c -name hearth.example.org.crt) > $d/fullchain.pem; cat \$(find $c -name hearth.example.org.key) > $d/privkey.pem"
  sudo rm -f /etc/nginx/sites-enabled/default
  block install.md "Configuring nginx" | sudo tee /etc/nginx/conf.d/hearth.conf >/dev/null
  sudo /usr/sbin/nginx -t; sudo systemctl restart nginx; check proxy
  curl -sS -o /dev/null -w 'http %{http_code} to %{redirect_url}\n' http://hearth.example.org/
  sudo systemctl stop nginx
}
traefik() {
  cd /srv/hearth; cp docker-compose.yml before-traefik.yml
  block install.md "Configuring Traefik" 0 > labels.txt
  python3 - <<'P'
s = open("docker-compose.yml").read(); a = "    ports:\n      - 127.0.0.1:8080:8080\n"; assert a in s
s = s.replace(a, open("labels.txt").read().replace("\n", "\n    ").join(["    ", ""]).rstrip(" ") + a, 1)
open("docker-compose.yml", "w").write(s)
P
  { block install.md "Configuring Traefik" 1; printf 'providers:\n  docker:\n    exposedByDefault: false\ncertificatesResolvers:\n  letsencrypt:\n    acme:\n      caServer: https://127.0.0.1:1/none\n      storage: /tmp/acme.json\n      tlsChallenge: {}\n'; } > traefik.yml
  docker compose config --quiet; docker compose up -d --wait hearth
  docker run -d --name traefik --network hearth_default -p 443:443 -v /var/run/docker.sock:/var/run/docker.sock:ro -v "$PWD/traefik.yml:/etc/traefik/traefik.yml:ro" traefik:v3 >/dev/null
  sleep 8; check proxy; docker rm -f traefik >/dev/null; mv before-traefik.yml docker-compose.yml
}
source_install() { # install.md from its first command, with the image the build job made by it
  mkdir -p /tmp/src && sudo mkdir -p /srv/hearth && sudo chown "$(id -u):$(id -g)" /srv/hearth; cd /srv/hearth
  docker tag "ghcr.io/ifedan-ed/hearth:$TAG" hearth:local
  b=$(block install.md "Preparing the folder" 1); bash -eo pipefail -c "${b//\/path\/to\/hearth/$repo}"
  does install.md "Preparing the folder" 2; does install.md "Preparing the folder" 3
  block install.md "Writing the compose file" 0 > docker-compose.yml; does install.md "Writing the compose file" 1
  does install.md "Starting Hearth" 0; does install.md "Starting Hearth" 1
  (umask 077; openssl rand -base64 24 | tr -d '\n' | tee "$here/pw" > admin-password.txt); does install.md "Starting Hearth" 2
  docker compose exec -T hearth /hearth user create --username ana --email ana@example.org < "$here/pw"
}

# Some of GitHub's machines come with a program of their own on port 443, and
# Caddy cannot start there: say so at once. Run the job again.
busy=$(sudo ss -Hltnp 'sport = :80 or sport = :443')
[ -z "$busy" ] || { echo "$busy"; echo "::error::Not an empty machine: port 80 or 443 is taken. Run this job again."; exit 1; }
nproc; free -g | head -2; df -h / | tail -1; docker version -f '{{.Server.Version}}'; docker compose version
if [ "${PARTS:-}" = source ]; then
  part "Installed from source, by install.md" source_install
else
  part "The folder" folder
  part "The files and .env" files
  part "The start" start
  part "The first administrator" admin
fi
part "Caddy and https" https
part "Used: sign-in, files, a chat" plain
case ${PARTS:-} in proxies | source) ;; *)
  part "Office, installed" office
  part "Office, used" office_use
  part "Calls, installed" calls
  part "Calls, used" calls_use ;;
esac
if [ -n "$NEXT" ]; then
  part "The editor's assistant as $TAG had it" old_assistant
  part "The update to $NEXT" update
  part "After the update: everything is there" after
  part "Office after the update, the old engine" office_use
  part "Calls after the update" calls_use
  part "The new Office and call servers" new_services
  part "The first document in the new Office" reopen
  part "A new document in the new Office" office_use
  part "Calls with the new server" calls_use
  part "Back to $TAG, Hearth alone" back
  part "After going back" after
  part "The first document after going back" reopen
  part "Calls after going back" calls_use
  part "Back to $TAG with the dump" back_dump
  part "After going back with the dump" after
  part "The update to $NEXT again" update
  part "After the second update" after
else
  case ${PARTS:-all} in all | recording)
    part "Recording, installed" recorder
    part "Recording, used" recorder_use
    part "Phone dial-in, started" dialin
    part "On two cores" two_cores ;;
  esac
  case ${PARTS:-all} in all | restore)
    part "Backup" backup
    part "A restore onto empty folders" restore
    part "After the restore: everything is there" after ;;
  esac
  case ${PARTS:-all} in all | mail)
    part "Hearth Mail, installed" mail
    part "Hearth Mail, used" mail_use ;;
  esac
  case ${PARTS:-} in extras)
    part "Background work apart" jobs_apart
    part "The virus scan" clamav
    part "Spelling and grammar" languagetool
    part "Search by meaning's store" qdrant
    part "Passwords" vault
    part "The profile signer" signer
    part "The commands of the manual" commands
    part "A new master key" new_key
    part "After the new key: everything is there" after ;;
  proxies)
    part "Behind nginx" nginx
    part "Behind Traefik" traefik ;;
  esac
fi
(cd /srv/hearth && docker compose logs --no-color hearth 2>/dev/null | grep -E '"level":"(ERROR|WARN)"|level=(ERROR|WARN)' | tail -60) > "$out/hearth-warnings.txt" || true
echo "::group::Warnings and errors in Hearth's log"; cat "$out/hearth-warnings.txt"; echo "::endgroup::"
printf '%s\n' "${results[@]}" | tee "$out/results.txt"
! grep -q ^FAIL "$out/results.txt"
