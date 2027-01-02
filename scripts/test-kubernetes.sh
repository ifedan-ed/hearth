#!/usr/bin/env bash
# Install the Helm chart (deploy/kubernetes/hearth) on a throwaway cluster
# and prove it serves, then remove what it installed:
#
#   KUBECONFIG=<the cluster's kubeconfig> HEARTH_IMAGE=hearth:<tag> scripts/test-kubernetes.sh
#
# Any cluster: a single-node k3s, kind, a real one. HEARTH_IMAGE must be
# there already (k3s: `docker save hearth:<tag> | k3s ctr images import -`;
# kind: `kind load docker-image hearth:<tag>`): nothing is built here.
# The cluster pulls Postgres, Valkey, Silo, Qdrant and curl
# (deploy/kubernetes/test/deps.yaml), and needs a default StorageClass
# that provisions on demand: each pod's scratch volume (SCRATCH_DIR) and
# the restore guard's claim (ReadWriteOnce: a one-node cluster; on
# several nodes give LINEAGE_ACCESS=ReadWriteMany and a class that has it).
#
# With two web replicas and one jobs replica it proves: the migration Job
# ran (its Completed event and the goose rows); both roles ready, each in
# its role; /readyz through the Service; the NetworkPolicy keeps others
# out (where the CNI enforces it); a session made on one web pod works on
# the other; an upload and its download through the Service with equal
# SHA-256; requests through the Service landing on both web pods (their
# request ids found in each pod's log); a picture's thumbnail from the
# picture engine in its jail under the cluster's seccomp profile; jobs
# done by the jobs pod (its own metrics); an upload and a download in
# flight through a rolling restart of web, both whole; the event stream
# reconnecting through it; a request finishing on a pod being deleted;
# the HPA on web only; a PodDisruptionBudget refusing to evict the last
# web pod. It makes the namespaces hearth, hearth-deps and hearth-client
# and stops when one of them is already there: what the cluster had
# before is never touched. Those it made are removed at the end, passed or
# not (KEEP=1 keeps them to look at; remove them before the next run).
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
cd "$(dirname "$0")/.."

: "${KUBECONFIG:?the cluster to test on (a kubeconfig file)}"
: "${HEARTH_IMAGE:?the Hearth image, already in the cluster (repository:tag)}"
LINEAGE_ACCESS=${LINEAGE_ACCESS:-ReadWriteOnce}
export KUBECONFIG
NS=hearth
DEPS=hearth-deps
CLIENT_NS=hearth-client
CURL=curlimages/curl:8.14.1@sha256:9a1ed35addb45476afa911696297f8e115993df459278ed036182dd2cd22b67b

tools=$(scripts/ci/chart-tools.sh kubectl)
K="$tools/kubectl"
H="$tools/helm"
# Scratch on disk in the checkout, never /tmp (AGENTS.md).
mkdir -p .work/scratch
work=$(mktemp -d "$PWD/.work/scratch/kubernetes.XXXXXX")
# The namespaces this run made: the end removes these and no others.
made=()
cleanup() {
  status=$?
  if [ "$status" != 0 ] && [ ${#made[@]} -gt 0 ]; then
    # What went wrong, before the namespaces go.
    echo "---- pods, logs and events (exit $status)"
    $K get pods -A -o wide 2>/dev/null | grep -E "^($NS|$DEPS|$CLIENT_NS) " || true
    for p in $($K -n $NS get pods -o name 2>/dev/null); do
      echo "-- $p"; $K -n $NS logs "$p" --tail=30 --all-containers 2>/dev/null || true
    done
    $K -n $NS get events --sort-by=.lastTimestamp 2>/dev/null | tail -20 || true
  fi
  if [ -z "${KEEP:-}" ] && [ ${#made[@]} -gt 0 ]; then
    # Hearth's own namespace is the first one made.
    $H uninstall hearth -n $NS --wait >/dev/null 2>&1 || true
    $K delete namespace "${made[@]}" --wait=true --timeout=180s >/dev/null 2>&1 || true
  fi
  rm -rf "$work"
}
trap cleanup EXIT
pass() { echo "PASS  $(date -u +%H:%M:%S)  $*"; }
fail() { echo "FAIL  $(date -u +%H:%M:%S)  $*"; exit 1; }

$K version 2>/dev/null | sed 's/^/      /'
pass "tools: $(basename "$tools"); nodes: $($K get nodes -o jsonpath='{range .items[*]}{.metadata.name} {.status.nodeInfo.kubeletVersion} {.status.nodeInfo.containerRuntimeVersion}{"\n"}{end}' | paste -sd ';')"

# Before anything else: `create` refuses a namespace that is there, and
# the run ends with that one untouched.
for ns in $NS $DEPS $CLIENT_NS; do
  $K create namespace $ns >/dev/null || fail "namespace $ns could not be made; if this cluster already has one, the test does not run beside it"
  made+=("$ns")
done

# ---------------------------------------------------- dependencies ----
dbpass=$(head -c 18 /dev/urandom | base64 | tr -d '/+=')
qkey=$(head -c 24 /dev/urandom | base64 | tr -d '/+=')
$K -n $DEPS create secret generic deps --from-literal=password="$dbpass" --from-literal=qdrant-key="$qkey" >/dev/null
$K apply -f deploy/kubernetes/test/deps.yaml >/dev/null
$K -n $DEPS wait --for=condition=available deploy --all --timeout=300s >/dev/null
pass "Postgres, Valkey, Silo (S3, with its bucket) and Qdrant ready"

# --------------------------------------------------------- install ----
masterkey=$(head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n')
# The secrets as an operator keeps them: the chart's Secret, and a second
# one for Qdrant's key (secrets.files may name several).
$K -n $NS create secret generic hearth \
  --from-literal=DATABASE_URL="postgres://hearth:$dbpass@postgres.$DEPS.svc:5432/hearth?sslmode=disable" \
  --from-literal=VALKEY_URL="redis://valkey.$DEPS.svc:6379/0" \
  --from-literal=S3_ACCESS_KEY=hearth \
  --from-literal=s3-secret-key="$dbpass" \
  --from-literal=master.key="$masterkey" >/dev/null
$K -n $NS create secret generic hearth-qdrant --from-literal=qdrant-key="$qkey" >/dev/null
$K -n $NS apply -f - >/dev/null <<PVC
apiVersion: v1
kind: PersistentVolumeClaim
metadata: {name: hearth-lineage}
spec:
  accessModes: [$LINEAGE_ACCESS]
  resources: {requests: {storage: 1Mi}}
PVC
# The pods' addresses, whose X-Forwarded-For Hearth believes: the
# cluster's own pod ranges.
cidrs=$($K get nodes -o jsonpath='{range .items[*]}{.spec.podCIDR}{"\n"}{end}' | paste -sd, -)
[ -n "$cidrs" ] || fail "the nodes report no pod ranges (spec.podCIDR)"
# https, as Hearth requires of PUBLIC_URL; only its Origin checks use it
# here, and the requests go to the Service over plain http.
public=https://hearth.example.test
cat > "$work/values.yaml" <<VALUES
image: {repository: "${HEARTH_IMAGE%:*}", tag: "${HEARTH_IMAGE##*:}", pullPolicy: IfNotPresent}
publicURL: $public
preStopSleep: 2
ingress: {enabled: false}
syncLineage: {claimName: hearth-lineage}
config:
  S3_ENDPOINT: minio.$DEPS.svc:9000
  S3_USE_SSL: "false"
  TRUSTED_PROXIES: "$cidrs"
  QDRANT_URL: http://qdrant.$DEPS.svc:6333
secrets:
  files:
    QDRANT_API_KEY_FILE: {secret: hearth-qdrant, key: qdrant-key}
web:
  autoscaling: {enabled: true, minReplicas: 2, maxReplicas: 2}
jobs:
  replicas: 1
networkPolicy:
  ingressNamespaceLabels: {kubernetes.io/metadata.name: $CLIENT_NS}
  prometheusNamespaceLabels: {kubernetes.io/metadata.name: $CLIENT_NS}
VALUES
t0=$(date +%s)
$H install hearth deploy/kubernetes/hearth -n $NS --wait --timeout 600s -f "$work/values.yaml" >/dev/null
pass "helm install with the migration Job, $(( $(date +%s) - t0 ))s to ready"
# The Job (a hook) succeeded and was removed; its event and the schema stay.
$K -n $NS get events --field-selector involvedObject.kind=Job,involvedObject.name=hearth-migrate \
  -o jsonpath='{range .items[*]}{.reason}: {.message}{"\n"}{end}' | grep -q '^Completed' \
  || fail "no Completed event of the migration Job"
migrated=$($K -n $DEPS exec deploy/postgres -- psql -U hearth -d hearth -Atc "select count(*) from goose_db_version where is_applied")
[ "$migrated" -ge 100 ] || fail "migrations not applied ($migrated)"
pass "migration Job completed: $migrated goose rows; web runs MIGRATE_ON_START=$($K -n $NS get deploy hearth-web -o jsonpath='{.spec.template.spec.containers[0].env[?(@.name=="MIGRATE_ON_START")].value}')"

webpods() { $K -n $NS get pods -l app.kubernetes.io/component=web --field-selector=status.phase=Running -o jsonpath='{range .items[*]}{.metadata.name}{"\n"}{end}'; }
for i in $(seq 1 60); do
  ready=$($K -n $NS get deploy hearth-web -o jsonpath='{.status.readyReplicas}')
  jready=$($K -n $NS get deploy hearth-jobs -o jsonpath='{.status.readyReplicas}')
  [ "${ready:-0}" -ge 2 ] && [ "${jready:-0}" -ge 1 ] && break; sleep 2
done
[ "${ready:-0}" = 2 ] && [ "${jready:-0}" = 1 ] || fail "web ${ready:-0}/2, jobs ${jready:-0}/1 ready"
mapfile -t pods < <(webpods)
jobpod=$($K -n $NS get pods -l app.kubernetes.io/component=jobs -o jsonpath='{.items[0].metadata.name}')
for p in "${pods[@]}" "$jobpod"; do
  line=$($K -n $NS logs "$p" | grep -m1 '"hearth started"') || fail "$p: no start line"
  echo "      $p: $(echo "$line" | grep -o '"role":"[a-z]*"')"
done
pass "2 web pods (${pods[*]}) and 1 jobs pod ($jobpod) ready, each started in its role"
# Each pod has its own scratch claim, bound, made with the pod.
for role in web jobs; do
  n=$($K -n $NS get pvc -l app.kubernetes.io/component=$role -o jsonpath='{range .items[?(@.status.phase=="Bound")]}{.metadata.name}{"\n"}{end}' | grep -c . || true)
  want=$([ $role = web ] && echo 2 || echo 1)
  [ "$n" = "$want" ] || fail "$role: $n bound scratch claims, want $want"
done
pass "a bound scratch claim per pod (SCRATCH_DIR): $($K -n $NS get pvc -o jsonpath='{range .items[*]}{.metadata.name} {.spec.resources.requests.storage}; {end}')"

# ----------------------------------------------------------- client ----
# A curl pod in the namespace the NetworkPolicy lets in.
$K -n $CLIENT_NS run client --image=$CURL --restart=Never --command -- sleep 7200 >/dev/null
$K -n $CLIENT_NS wait --for=condition=ready pod/client --timeout=120s >/dev/null
C() { $K -n $CLIENT_NS exec client -- "$@"; }
# job runs a shell script as its own pod in the client namespace (a
# process left running from `kubectl exec` dies with the exec); its output
# is read with `kubectl logs`. The script starts once the pod reaches the
# Service: a NetworkPolicy controller (k3s's) admits a new pod's address
# a moment after the pod starts, and refuses it until then.
job() {
  $K -n $CLIENT_NS run "$1" --image=$CURL --restart=Never --command -- sh -c \
    "until curl -s -o /dev/null -m 2 http://hearth.$NS.svc/readyz; do sleep 0.5; done; $2" >/dev/null
  $K -n $CLIENT_NS wait --for=condition=ready "pod/$1" --timeout=60s >/dev/null 2>&1 || true
}
joblog() { $K -n $CLIENT_NS logs "$1" 2>/dev/null || true; }
svc=http://hearth.$NS.svc
# Asked until it answers: the NetworkPolicy controller admits the new
# client pod a moment after it starts (as job, above, explains).
for i in $(seq 1 60); do
  rz=$(C curl -s -m 2 -o /dev/null -w '%{http_code}' $svc/readyz || true)
  [ "$rz" = 200 ] && break; sleep 1
done
[ "$rz" = 200 ] || fail "readyz through the Service ($rz)"
pass "/readyz through the Service: 200 (asked $i times)"
# Anyone else is kept out by the NetworkPolicy (where the CNI enforces it).
$K -n $DEPS run outsider --image=$CURL --restart=Never --command -- \
  curl -s -m 5 -o /dev/null -w '%{http_code}' $svc/readyz >/dev/null 2>&1 || true
$K -n $DEPS wait --for=jsonpath='{.status.phase}'=Succeeded pod/outsider --timeout=60s >/dev/null 2>&1 || true
outsider=$($K -n $DEPS logs outsider 2>/dev/null || true)
# 000 is curl's word for no answer at all; anything else, or nothing, says
# the question was never asked.
case "$outsider" in
200) echo "NOTE  NetworkPolicy not enforced by this cluster's CNI (outsider got 200)" ;;
000) pass "NetworkPolicy: a pod outside the allowed namespace is refused" ;;
*) fail "the pod outside the allowed namespace did not ask (${outsider:-no output})" ;;
esac

# ------------------------------------------- sessions across pods ----
adminpw=$(head -c 18 /dev/urandom | base64 | tr -d '/+=')
printf '%s\n' "$adminpw" | $K -n $NS exec -i "${pods[0]}" -- /hearth user create --username admin --admin >/dev/null
ip0=$($K -n $NS get pod "${pods[0]}" -o jsonpath='{.status.podIP}')
ip1=$($K -n $NS get pod "${pods[1]}" -o jsonpath='{.status.podIP}')
C curl -s -D /tmp/h -o /tmp/b -H "Origin: $public" -H 'Content-Type: application/json' \
  -d "{\"login\":\"admin\",\"password\":\"$adminpw\"}" "http://$ip0:8080/api/v1/auth/signin" >/dev/null
# The session cookie: __Host-hearth, as PUBLIC_URL is https.
cookie=$(C cat /tmp/h | tr -d '\r' | sed -n 's/^[Ss]et-[Cc]ookie: \(__Host-hearth=[^;]*\).*/\1/p')
csrf=$(C cat /tmp/b | sed -n 's/.*"csrf":"\([^"]*\)".*/\1/p')
[ -n "$cookie" ] && [ -n "$csrf" ] || fail "sign-in on ${pods[0]}"
me=$(C curl -s -o /dev/null -w '%{http_code}' -H "Cookie: $cookie" "http://$ip1:8080/api/v1/auth/me")
[ "$me" = 200 ] || fail "session from ${pods[0]} refused on ${pods[1]} ($me)"
pass "signed in on ${pods[0]}, the session works on ${pods[1]}"

# ------------------------------------------------ upload, download ----
# An app password, as a WebDAV client has; then a file up and down
# through the Service.
secret=$(C curl -s -H "Cookie: $cookie" -H "X-CSRF-Token: $csrf" -H "Origin: $public" -H 'Content-Type: application/json' \
  -d '{"name":"k8s-test"}' "$svc/api/v1/me/app-passwords" | sed -n 's/.*"secret":"\([^"]*\)".*/\1/p')
[ -n "$secret" ] || fail "app password"
dav="$svc/remote.php/dav/files/admin"
auth="admin:$secret"
C sh -c 'head -c 67108864 /dev/urandom > /tmp/up.bin'
up=$(C sha256sum /tmp/up.bin | cut -d' ' -f1)
code=$(C curl -s -o /dev/null -w '%{http_code}' -u "$auth" -T /tmp/up.bin "$dav/up.bin")
[ "$code" = 201 ] || fail "upload through the Service ($code)"
C curl -s -f -u "$auth" -o /tmp/down.bin "$dav/up.bin"
down=$(C sha256sum /tmp/down.bin | cut -d' ' -f1)
[ "$up" = "$down" ] || fail "download differs from the upload ($up, $down)"
pass "64 MiB uploaded (201) and downloaded through the Service, SHA-256 equal (${up:0:16}...)"

# ------------------------------------- requests reach both web pods ----
# Each request's id (X-Request-Id) is in the log line of the pod that
# answered it.
C sh -c "for i in \$(seq 1 40); do curl -s -o /dev/null -D - -u '$auth' -X PROPFIND -H 'Depth: 1' '$dav/' | tr -d '\r' | sed -n 's/^[Xx]-[Rr]equest-[Ii]d: //p'; done" > "$work/rids"
[ "$(wc -l < "$work/rids")" = 40 ] || fail "request ids ($(wc -l < "$work/rids") of 40)"
for p in "${pods[@]}"; do
  n=$($K -n $NS logs "$p" | grep -o '"rid":"[a-z0-9]*"' | sed 's/"rid":"\(.*\)"/\1/' | grep -cxFf "$work/rids" || true)
  echo "      $p answered $n of 40"
  [ "$n" -ge 1 ] || fail "no request of 40 reached $p"
done
pass "requests through the Service landed on both web pods"

# ------------------------------------ the engines' jail in the cluster ----
# A picture's thumbnail: the picture engine runs in hearth-jail (Landlock,
# seccomp and limits) inside the pod's RuntimeDefault seccomp profile.
C sh -c 'printf %s iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg== | base64 -d > /tmp/dot.png'
[ "$(C curl -s -o /dev/null -w '%{http_code}' -u "$auth" -T /tmp/dot.png "$dav/dot.png")" = 201 ] || fail "picture upload"
for i in $(seq 1 30); do
  thumb=$(C curl -s -o /dev/null -w '%{http_code} %{content_type}' -u "$auth" "$svc/api/v1/files/preview?path=/dot.png&w=64&h=64")
  [ "${thumb%% *}" = 200 ] && break; sleep 2
done
[ "${thumb%% *}" = 200 ] || fail "thumbnail ($thumb)"
pass "thumbnail of a picture made by the confined engine: $thumb"

# ------------------------------------------------ the jobs pod works ----
jip=$($K -n $NS get pod "$jobpod" -o jsonpath='{.status.podIP}')
for i in $(seq 1 60); do
  done_jobs=$(C curl -s "http://$jip:9090/metrics" | grep '^hearth_jobs_total{.*result="done"' | awk '{s+=$2} END {print s+0}')
  [ "${done_jobs:-0}" -ge 1 ] && break; sleep 2
done
[ "${done_jobs:-0}" -ge 1 ] || fail "the jobs pod finished no job"
webjobs=$(C curl -s "http://$ip0:9090/metrics" | grep -c '^hearth_jobs_total' || true)
pass "the jobs pod finished $done_jobs jobs (hearth_jobs_total on its :9090; web's has $webjobs such series)"

# --------------------- an upload and a download through a restart ----
# Both through the Service, on pods replaced while they run: an old pod
# takes no new connection and finishes these within SHUTDOWN_SECONDS (30).
# The upload is a slow client's (64 MiB at 4 MB/s, about 16 s); the
# download reads as a proxy in front of Hearth would (512 MiB at 32 MB/s,
# about 16 s). A slower reader straight on a pod can lose the last
# socket buffer of a download when the pod exits (docs/todo.md,
# "Kubernetes"), which is why the download is not at 4 MB/s too.
C sh -c 'head -c 536870912 /dev/urandom > /tmp/big.bin'
big=$(C sha256sum /tmp/big.bin | cut -d' ' -f1)
[ "$(C curl -s -o /dev/null -w '%{http_code}' -u "$auth" -T /tmp/big.bin "$dav/big.bin")" = 201 ] || fail "512 MiB upload"
C rm /tmp/big.bin
job downer "echo started; curl -sS -m 120 -u '$auth' --limit-rate 32M -o /tmp/d.bin -w 'code=%{http_code}\nbytes=%{size_download} seconds=%{time_total} rid=%header{x-request-id}\n' '$dav/big.bin'; echo sha=\$(sha256sum /tmp/d.bin | cut -d' ' -f1); echo done"
job upper "head -c 67108864 /dev/urandom > /tmp/u.bin; echo sha=\$(sha256sum /tmp/u.bin | cut -d' ' -f1); echo started; curl -sS -m 120 -u '$auth' --limit-rate 4M -T /tmp/u.bin -o /dev/null -w 'code=%{http_code}\nbytes=%{size_upload} seconds=%{time_total}\n' '$dav/during.bin'; echo done"
for i in $(seq 1 60); do joblog upper | grep -q '^started' && joblog downer | grep -q '^started' && break; sleep 1; done
# The event stream, to see it reconnect through the same restart.
job streamer "while true; do curl -sN -m 600 -H 'Cookie: $cookie' $svc/api/v1/events; sleep 1; done"
hellos() { joblog streamer | grep -c '^event: hello' || true; }
sleep 3
before=$(hellos)
[ "$before" -ge 1 ] || fail "event stream did not open"
old=$($K -n $NS get pods -l app.kubernetes.io/component=web -o name)
t0=$(date +%s)
$K -n $NS rollout restart deploy/hearth-web >/dev/null
$K -n $NS rollout status deploy/hearth-web --timeout=300s >/dev/null
$K -n $NS wait --for=delete $old --timeout=180s >/dev/null
pass "rolling restart of web: $(( $(date +%s) - t0 ))s until the old pods were gone"
for i in $(seq 1 90); do
  joblog downer | grep -q '^done' && joblog upper | grep -q '^done' && break; sleep 1
done
dcode=$(joblog downer | sed -n 's/^code=//p'); dsha=$(joblog downer | sed -n 's/^sha=//p')
ucode=$(joblog upper | sed -n 's/^code=//p'); usha=$(joblog upper | sed -n 's/^sha=//p')
[ "$dcode" = 200 ] && [ "$dsha" = "$big" ] || fail "download through the restart: $(joblog downer | tr '\n' ' ')"
pass "download through the restart whole: 200, SHA-256 equal to the upload's ($(joblog downer | grep '^bytes=' | cut -d' ' -f1,2))"
[ "$ucode" = 201 ] || fail "upload through the restart: $(joblog upper | grep -v '^sha=' | tr '\n' ' ')"
C curl -s -f -u "$auth" -o /tmp/during.bin "$dav/during.bin"
[ "$(C sha256sum /tmp/during.bin | cut -d' ' -f1)" = "$usha" ] || fail "the file uploaded through the restart differs"
pass "upload through the restart whole: 201, read back with an equal SHA-256 ($(joblog upper | grep '^bytes=' | cut -d' ' -f1,2))"
sleep 4
after=$(hellos)
[ "$after" -gt "$before" ] || fail "event stream did not reconnect after the restart"
pass "event stream reconnected through the restart ($before -> $after connections)"

# ------------------------------------------ a request through a drain ----
# A ~900 kB request sent slowly (about 4 s: the API reads a body for at
# most 5 s) to one pod, which is deleted a second in, so SIGTERM comes
# while the body is still arriving: the drain lets it finish (422: the
# body was read and judged) instead of the connection being cut.
mapfile -t pods < <(webpods)
victim=${pods[0]}
vip=$($K -n $NS get pod "$victim" -o jsonpath='{.status.podIP}')
read -r -d '' SLOW <<'EOS' || true
body=$(head -c 900000 /dev/zero | tr '\0' a)
printf '{"login":"x","password":"%s"}' "$body" > /tmp/body.json
echo started
curl -s -o /dev/null -w 'code=%{http_code}\n' --limit-rate 220k -H "Origin: $PUBLIC" -H 'Content-Type: application/json' \
  --data-binary @/tmp/body.json "http://$VIP:8080/api/v1/auth/signin"
echo done
EOS
job slow "PUBLIC=$public VIP=$vip; $SLOW"
for i in $(seq 1 20); do joblog slow | grep -q '^started' && break; sleep 0.5; done
sleep 1
t0=$(date +%s)
$K -n $NS delete pod "$victim" --wait=false >/dev/null
for i in $(seq 1 40); do joblog slow | grep -q '^done' && break; sleep 1; done
code=$(joblog slow | sed -n 's/^code=//p')
[ "$code" = 422 ] || fail "request in flight was cut when its pod was deleted (got '${code}')"
pass "request in flight finished on a deleted pod (HTTP $code, $(( $(date +%s) - t0 ))s after the delete)"
$K -n $NS rollout status deploy/hearth-web --timeout=180s >/dev/null

# ------------------------------------------------------ HPA, PDB ----
hpas=$($K -n $NS get hpa -o jsonpath='{range .items[*]}{.spec.scaleTargetRef.name} {.spec.minReplicas}/{.spec.maxReplicas}{"\n"}{end}')
[ "$hpas" = "hearth-web 2/2" ] || fail "HPA: $hpas"
pass "one HPA, on web ($hpas)"
for i in $(seq 1 60); do
  ready=$($K -n $NS get deploy hearth-web -o jsonpath='{.status.readyReplicas}')
  [ "${ready:-0}" -ge 2 ] && break; sleep 2
done
mapfile -t pods < <(webpods)
evict() {
  printf '{"apiVersion":"policy/v1","kind":"Eviction","metadata":{"name":"%s","namespace":"%s"}}' "$1" "$NS" > "$work/evict.json"
  $K create --raw "/api/v1/namespaces/$NS/pods/$1/eviction" -f "$work/evict.json" >/dev/null 2>"$work/evict.err"
}
evict "${pods[0]}" || fail "first eviction refused: $(cat "$work/evict.err")"
if evict "${pods[1]}"; then fail "PDB let the last web pod be evicted"; fi
grep -qi "disruption budget" "$work/evict.err" || fail "second eviction refused for another reason: $(cat "$work/evict.err")"
pass "web PodDisruptionBudget: first eviction allowed, second refused (minAvailable 1)"
$K -n $NS get pdb -o jsonpath='{range .items[*]}{.metadata.name} disruptionsAllowed={.status.disruptionsAllowed}{"\n"}{end}' | sed 's/^/      /'

echo "all checks passed; removing the test's namespaces"
