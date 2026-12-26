#!/usr/bin/env bash
# A whole-server restore with the built image and its own commands, as an
# admin would do it after losing the server: stack one (Postgres, Valkey,
# Hearth) gets accounts and files through the API, Passwords' folder a
# database, and is backed up (`hearth backup run`) to a folder; stack two,
# empty, gets the master key back (`hearth backup restore-key` with the age
# identity) and the run (`hearth backup restore-server`), then serves.
# Compared: every file in the store by SHA-256, every table's row count,
# and every file read back through the restored server's API. Also times
# the backup (BKR_BIG_MB sets the largest file, 20 MB by default) and samples the first stack's CPU and request times while it
# runs (the load numbers in docs/performance.md).
#
#   scripts/test-backup-restore.sh IMAGE      (hearth:<tag> built from this checkout)
#
# Everything is in throwaway containers with unique names on a network of
# their own, and in .work/bkr.<pid> on disk, removed on exit.
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
cd "$(dirname "$0")/.."
image=${1:?usage: scripts/test-backup-restore.sh IMAGE}
id=$$
work=$PWD/.work/bkr.$id
net=hearth-bkr-$id
names=(hearth-bkr-pg1-$id hearth-bkr-kv1-$id hearth-bkr-app1-$id hearth-bkr-pg2-$id hearth-bkr-kv2-$id hearth-bkr-app2-$id)
cleanup() {
  docker rm -f "${names[@]}" >/dev/null 2>&1 || true
  docker network rm "$net" >/dev/null 2>&1 || true
  # Files written by the containers (uid 65532 and root) go through one.
  docker run --rm -v "$work:/w" alpine:3.22 rm -rf /w/data1 /w/data2 /w/targets /w/vw1 /w/vw2 /w/work1 /w/work2 >/dev/null 2>&1 || true
  rm -rf "$work"
}
trap cleanup EXIT
mkdir -p "$work"/{data1,data2,targets,vw1,vw2,work1,work2}
pass=$(head -c 18 /dev/urandom | base64 | tr -d '/+=')
admin_pw="admin-$pass"
docker network create "$net" >/dev/null

# Passwords' folder: a database file and an attachment.
printf 'SQLite format 3\000' > "$work/vw1/db.sqlite3"
head -c 8192 /dev/urandom >> "$work/vw1/db.sqlite3"
mkdir -p "$work/vw1/attachments/x" && head -c 3000 /dev/urandom > "$work/vw1/attachments/x/a"
head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n' > "$work/master1.key"
age-keygen -o "$work/age-identity.txt" 2>/dev/null
recipient=$(age-keygen -y "$work/age-identity.txt")
chmod -R a+rwX "$work"

stack() { # n: Postgres and Valkey for stack n
  docker run -d --name "hearth-bkr-pg$1-$id" --network "$net" -e POSTGRES_USER=hearth -e POSTGRES_DB=hearth -e POSTGRES_PASSWORD="$pass" \
    --tmpfs /var/lib/postgresql postgres:18.6-alpine >/dev/null
  docker run -d --name "hearth-bkr-kv$1-$id" --network "$net" valkey/valkey:9.1.2-alpine >/dev/null
  python3 -I scripts/lib/test-ready.py "hearth-bkr-pg$1-$id" docker exec "hearth-bkr-pg$1-$id" pg_isready -h 127.0.0.1 -U hearth -d hearth
  python3 -I scripts/lib/test-ready.py "hearth-bkr-kv$1-$id" docker exec "hearth-bkr-kv$1-$id" sh -c 'test "$(valkey-cli ping)" = PONG'
}
envs() { # n: the settings of stack n's Hearth
  echo -e "DATABASE_URL=postgres://hearth:$pass@hearth-bkr-pg$1-$id:5432/hearth?sslmode=disable\nVALKEY_URL=redis://hearth-bkr-kv$1-$id:6379/0"
  echo -e "PUBLIC_URL=http://localhost:8080\nLISTEN=:8080\nMASTER_KEY_FILE=/keys/master.key\nSTORAGE=local\nSTORAGE_DIR=/data/files"
  echo -e "BACKUP_RESTIC=/usr/local/bin/restic\nBACKUP_WORK_DIR=/work\nBACKUP_LOCAL_ROOTS=/targets\nBACKUP_VAULTWARDEN_DIR=/vw"
  echo -e "SIGNIN_FAILURES_PER_IP=10000\nLOG_LEVEL=warn"
}
envs 1 > "$work/env1"; envs 2 > "$work/env2"
stack 1
cp "$work/master1.key" "$work/keys1.key"
docker run -d --name "${names[2]}" --network "$net" --user 0:0 --env-file "$work/env1" -p 127.0.0.1::8080 \
  -v "$work/data1:/data" -v "$work/master1.key:/keys/master.key:ro" -v "$work/targets:/targets" -v "$work/vw1:/vw:ro" \
  -v "$work/work1:/work" "$image" serve >/dev/null
port1=$(docker port "${names[2]}" 8080/tcp | head -1 | sed 's/.*://')
python3 -I scripts/lib/test-ready.py "${names[2]}" curl -fsS --max-time 4 "http://127.0.0.1:$port1/readyz"
printf '%s\n' "$admin_pw" | docker exec -i "${names[2]}" /hearth user create --username admin --admin >/dev/null
printf '%s\n' "$admin_pw" | docker exec -i "${names[2]}" /hearth user create --username anna >/dev/null

# Files through the API: a tree with sizes from empty to 20 MB, and a
# version (written twice).
python3 - "$port1" "$admin_pw" "$recipient" <<'EOF'
import json, os, sys, urllib.request, http.cookiejar
port, pw, recipient = sys.argv[1], sys.argv[2], sys.argv[3]
base = f"http://127.0.0.1:{port}/api/v1"
def session(user):
    jar = http.cookiejar.CookieJar()
    op = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(jar))
    req = urllib.request.Request(base + "/auth/signin", data=json.dumps({"login": user, "password": pw}).encode(),
                                 headers={"Content-Type": "application/json", "Origin": f"http://localhost:8080"})
    csrf = json.load(op.open(req))["csrf"]
    def call(method, path, body=None, raw=None):
        data = raw if raw is not None else (json.dumps(body).encode() if body is not None else None)
        r = urllib.request.Request(base + path, data=data, method=method,
            headers={"Content-Type": "application/octet-stream" if raw is not None else "application/json", "X-CSRF-Token": csrf, "Origin": "http://localhost:8080"})
        return op.open(r).read()
    return call
for user in ("admin", "anna"):
    call = session(user)
    for d in ("/Docs", "/Docs/deep", "/Photos"):
        call("POST", "/files/folder", {"path": d})
    sizes = [0, 1, 4096, 65537, 1 << 20, int(os.environ.get("BKR_BIG_MB", "20")) << 20]
    for i, n in enumerate(sizes):
        call("PUT", f"/files/content?path=/Docs/f{i}.bin", raw=os.urandom(n))
    for i in range(40):
        call("PUT", f"/files/content?path=/Docs/deep/n{i}.txt", raw=f"note {i} of {user}".encode())
    call("PUT", "/files/content?path=/Photos/v.txt", raw=b"version one")
    call("PUT", "/files/content?path=/Photos/v.txt", raw=b"version two")
admin = session("admin")
admin("POST", "/admin/backups/places", {"name": "Folder", "kind": "local", "params": {"path": "/targets/hearth"}})
st = json.loads(admin("GET", "/admin/backups"))
st["settings"]["keyRecipient"] = recipient
admin("PUT", "/admin/backups/settings", st["settings"])
EOF

# The backup, with the server's load sampled meanwhile: CPU of the
# container every second, and a request every 200 ms timed.
sample() {
  while :; do
    docker stats --no-stream --format '{{.CPUPerc}}' "${names[2]}" >> "$work/cpu" 2>/dev/null
    for _ in 1 2 3 4 5; do
      curl -s -o /dev/null -w '%{time_total}\n' "http://127.0.0.1:$port1/readyz" >> "$work/req"
      sleep 0.2
    done
  done
}
# The same requests for 10 s before the backup: the baseline.
for _ in $(seq 1 50); do curl -s -o /dev/null -w '%{time_total}\n' "http://127.0.0.1:$port1/readyz" >> "$work/base"; sleep 0.2; done
sample & sampler=$!
start=$(date +%s.%N)
docker exec "${names[2]}" /hearth backup run > "$work/run.json"
end=$(date +%s.%N)
kill "$sampler" 2>/dev/null; wait "$sampler" 2>/dev/null || true
docker exec "${names[2]}" /hearth backup kit > "$work/kit.json"
python3 - "$work" "$start" "$end" <<'EOF'
import json, sys, statistics
w, start, end = sys.argv[1], float(sys.argv[2]), float(sys.argv[3])
run = json.load(open(f"{w}/run.json"))
cpu = [float(l.strip().rstrip('%')) for l in open(f"{w}/cpu") if l.strip().rstrip('%')]
req = sorted(float(l) * 1000 for l in open(f"{w}/req") if l.strip())
p95 = req[int(len(req) * .95) - 1] if req else 0
print(f"backup: {end-start:.1f} s, parts: " + ", ".join(f"{p['name']} {p['bytes']/1e6:.1f} MB" for p in run["places"][0]["parts"]))
base = sorted(float(l) * 1000 for l in open(f"{w}/base") if l.strip())
print(f"before it: /readyz p50 {statistics.median(base):.1f} ms p95 {base[int(len(base) * .95) - 1]:.1f} ms")
print(f"load during it: CPU mean {statistics.mean(cpu):.0f} % max {max(cpu):.0f} % (of one core); /readyz p50 {statistics.median(req):.1f} ms p95 {p95:.1f} ms over {len(req)} requests")
EOF

# The new server: the key back from its copy, then the whole run.
stack 2
docker run --rm --network "$net" --user 0:0 -v "$work:/in" -v "$work/targets:/targets" -v "$work/work2:/work" "$image" \
  backup restore-key --kit /in/kit.json --identity /in/age-identity.txt --out /in/master2.key --restic /usr/local/bin/restic --work-dir /work
cmp -s <(tr -d '\n' < "$work/master1.key") <(tr -d '\n' < "$work/master2.key") || { echo "FAIL: the restored master key differs"; exit 1; }
docker run --rm --network "$net" --user 0:0 --env-file "$work/env2" -v "$work:/in" -v "$work/data2:/data" -v "$work/master2.key:/keys/master.key:ro" \
  -v "$work/targets:/targets" -v "$work/work2:/work" -v "$work/vw2:/vw" "$image" \
  backup restore-server --kit /in/kit.json --vaultwarden-dir /vw > "$work/restore.json"
docker run -d --name "${names[5]}" --network "$net" --user 0:0 --env-file "$work/env2" -p 127.0.0.1::8080 \
  -v "$work/data2:/data" -v "$work/master2.key:/keys/master.key:ro" -v "$work/work2:/work" "$image" serve >/dev/null
port2=$(docker port "${names[5]}" 8080/tcp | head -1 | sed 's/.*://')
python3 -I scripts/lib/test-ready.py "${names[5]}" curl -fsS --max-time 4 "http://127.0.0.1:$port2/readyz"

# Compare: the stores' files, the tables' rows, every file through the API.
sums() { docker run --rm -v "$1:/d:ro" alpine:3.22 sh -c 'cd /d && find . -type f ! -path "./previews/*" ! -path "./uploads/*" ! -path "./sync/*" ! -path "./.hearth-tmp-staging/*" -exec sha256sum {} + | sort -k2'; }
sums "$work/data1/files" > "$work/sums1"; sums "$work/data2/files" > "$work/sums2"
diff "$work/sums1" "$work/sums2" > /dev/null || { echo "FAIL: the stores differ"; diff "$work/sums1" "$work/sums2" | head; exit 1; }
echo "files: $(wc -l < "$work/sums1") in the store, every one the same"
sums "$work/vw1" > "$work/vws1"; sums "$work/vw2" > "$work/vws2"
diff "$work/vws1" "$work/vws2" > /dev/null || { echo "FAIL: Vaultwarden's folder differs"; exit 1; }
counts() {
  docker exec "$1" psql -U hearth -d hearth -Atc "SELECT string_agg(t, E'\n' ORDER BY t) FROM (SELECT format('%s %s', c.relname, (xpath('/row/c/text()', query_to_xml(format('SELECT count(*) AS c FROM %I', c.relname), false, true, '')))[1]::text) AS t FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE c.relkind = 'r' AND n.nspname = 'public' AND c.relname NOT IN ('goose_db_version', 'jobs', 'backup_runs', 'stats_instances', 'stats_routes', 'stats_errors', 'job_lane_rates')) s"
}
counts "${names[0]}" > "$work/rows1"; counts "${names[3]}" > "$work/rows2"
diff "$work/rows1" "$work/rows2" || { echo "FAIL: row counts differ (left: the source)"; exit 1; }
echo "tables: $(wc -l < "$work/rows1") with the same row counts"
python3 - "$port1" "$port2" "$admin_pw" <<'EOF'
import hashlib, json, sys, urllib.request, http.cookiejar
p1, p2, pw = sys.argv[1], sys.argv[2], sys.argv[3]
def session(port, user):
    jar = http.cookiejar.CookieJar()
    op = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(jar))
    base = f"http://127.0.0.1:{port}/api/v1"
    op.open(urllib.request.Request(base + "/auth/signin", data=json.dumps({"login": user, "password": pw}).encode(),
        headers={"Content-Type": "application/json", "Origin": "http://localhost:8080"}))
    return lambda path: op.open(base + path).read()
n = 0
for user in ("admin", "anna"):
    a, b = session(p1, user), session(p2, user)
    def walk(d):
        global n
        for it in json.loads(a("/files/list?path=" + urllib.parse.quote(d)))["children"]:
            p = (d.rstrip("/") + "/" + it["name"])
            if it["isDir"]:
                walk(p); continue
            q = "/files/content?path=" + urllib.parse.quote(p)
            if hashlib.sha256(a(q)).digest() != hashlib.sha256(b(q)).digest():
                print("FAIL: differs through the API:", user, p); sys.exit(1)
            n += 1
    walk("/")
print(f"api: {n} files read back from the restored server, every one the same")
EOF
echo "PASS: whole-server restore"
