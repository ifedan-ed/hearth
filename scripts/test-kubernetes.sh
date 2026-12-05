#!/usr/bin/env bash
# Test the Helm chart (deploy/kubernetes/hearth) on a throwaway kind
# cluster, then remove the cluster and the downloaded tools:
#
#   scripts/test-kubernetes.sh
#
# It proves, with 2 replicas: the migration Job runs before the pods; /readyz
# through the Service; a session made on one pod works on the other
# (sessions in Valkey); an event stream reconnects through a rolling
# restart; a request in flight when its pod is deleted still finishes (the
# drain); the HPA is valid; the PodDisruptionBudget refuses evicting the
# last pod. kind, kubectl and helm are pinned and checksum-checked. Heavy
# steps go through /usr/local/bin/loadwait.
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
cd "$(dirname "$0")/.."

KIND_VERSION=v0.33.0
KUBECTL_VERSION=v1.37.2
HELM_VERSION=v4.3.2
CLUSTER=hearth-test-$$
IMAGE=hearth:k8stest
NS=hearth
CLIENT_NS=hearth-client
LOADWAIT=/usr/local/bin/loadwait

# Scratch on disk in the checkout, never /tmp (kept in memory here; AGENTS.md).
mkdir -p .work/scratch
work=$(mktemp -d "$PWD/.work/scratch/kubernetes.XXXXXX")
pf_pids=()
cleanup() {
  status=$?
  if [ "$status" != 0 ] && [ -s "${KUBECONFIG:-/nonexistent}" ]; then
    # What went wrong, before the cluster goes.
    echo "---- pods, logs and events (exit $status)"
    "$work/kubectl" get pods -A -o wide 2>/dev/null | grep -v kube-system || true
    for p in $("$work/kubectl" -n hearth get pods -o name 2>/dev/null); do
      echo "-- $p"; "$work/kubectl" -n hearth logs "$p" --tail=30 --all-containers 2>/dev/null || true
    done
    "$work/kubectl" -n hearth get events --sort-by=.lastTimestamp 2>/dev/null | tail -15 || true
  fi
  for p in "${pf_pids[@]}"; do kill "$p" 2>/dev/null || true; done
  [ -x "$work/kind" ] && "$work/kind" delete cluster --name "$CLUSTER" >/dev/null 2>&1 || true
  docker rmi "$IMAGE" >/dev/null 2>&1 || true
  # kind leaves its Docker network behind; remove it when nothing else uses it.
  if [ "$(docker network inspect kind --format '{{len .Containers}}' 2>/dev/null)" = 0 ]; then
    docker network rm kind >/dev/null 2>&1 || true
  fi
  rm -rf "$work"
}
trap cleanup EXIT
pass() { echo "PASS  $*"; }
fail() { echo "FAIL  $*"; exit 1; }

# ------------------------------------------------------------ tools ----
cd "$work"
curl -fsSLo kind "https://github.com/kubernetes-sigs/kind/releases/download/$KIND_VERSION/kind-linux-amd64"
curl -fsSL "https://github.com/kubernetes-sigs/kind/releases/download/$KIND_VERSION/kind-linux-amd64.sha256sum" | awk '{print $1"  kind"}' | sha256sum -c --quiet -
curl -fsSLo kubectl "https://dl.k8s.io/release/$KUBECTL_VERSION/bin/linux/amd64/kubectl"
echo "$(curl -fsSL "https://dl.k8s.io/release/$KUBECTL_VERSION/bin/linux/amd64/kubectl.sha256")  kubectl" | sha256sum -c --quiet -
curl -fsSLo helm.tgz "https://get.helm.sh/helm-$HELM_VERSION-linux-amd64.tar.gz"
echo "$(curl -fsSL "https://get.helm.sh/helm-$HELM_VERSION-linux-amd64.tar.gz.sha256sum" | awk '{print $1}')  helm.tgz" | sha256sum -c --quiet -
tar xzf helm.tgz --strip-components=1 linux-amd64/helm && rm helm.tgz
chmod +x kind kubectl helm
cd - >/dev/null
export KUBECONFIG="$work/kubeconfig"
K="$work/kubectl"
pass "tools: kind $KIND_VERSION, kubectl $KUBECTL_VERSION, helm $HELM_VERSION (checksums verified)"

# ---------------------------------------------------- cluster, image ----
t0=$(date +%s)
$LOADWAIT "$work/kind" create cluster --name "$CLUSTER" --wait 120s >/dev/null 2>&1
pass "cluster $CLUSTER up in $(( $(date +%s) - t0 ))s"
t0=$(date +%s)
$LOADWAIT docker build -q -t "$IMAGE" . >/dev/null
"$work/kind" load docker-image --name "$CLUSTER" "$IMAGE" >/dev/null
# The other images are pulled multi-platform indexes holding one platform's
# layers, which kind's import refuses; a one-line local build makes each a
# plain single-platform image under the same name.
for img in postgres:18.6-alpine valkey/valkey:9.1.2-alpine pgsty/silo:RELEASE.2026-11-12T00-00-00Z curlimages/curl:8.14.1; do
  printf 'FROM %s\n' "$img" | docker build -q -t "hearth-k8stest/${img##*/}" - >/dev/null
  "$work/kind" load docker-image --name "$CLUSTER" "hearth-k8stest/${img##*/}" >/dev/null
  docker rmi "hearth-k8stest/${img##*/}" >/dev/null
done
pass "image built and loaded in $(( $(date +%s) - t0 ))s"

# ---------------------------------------------------- dependencies ----
dbpass=$(head -c 18 /dev/urandom | base64 | tr -d '/+=')
$K create namespace hearth-deps >/dev/null
$K -n hearth-deps create secret generic deps --from-literal=password="$dbpass" >/dev/null
$K apply -f deploy/kubernetes/test/deps.yaml >/dev/null
$K -n hearth-deps wait --for=condition=available deploy --all --timeout=180s >/dev/null
pass "Postgres, Valkey and Silo (S3, with its bucket) ready"

# --------------------------------------------------------- install ----
$K create namespace "$NS" >/dev/null
$K create namespace "$CLIENT_NS" >/dev/null
masterkey=$(head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n')
# The sync restore guard's folder (syncLineage.claimName): on kind's one
# node a ReadWriteOnce claim serves every pod; a real cluster gives a
# ReadWriteMany one.
$K -n "$NS" apply -f - >/dev/null <<'PVC'
apiVersion: v1
kind: PersistentVolumeClaim
metadata: {name: hearth-lineage}
spec:
  accessModes: [ReadWriteOnce]
  resources: {requests: {storage: 1Mi}}
PVC
public=http://localhost:18931
t0=$(date +%s)
"$work/helm" install hearth deploy/kubernetes/hearth -n "$NS" --wait --timeout 300s \
  --set image.repository=hearth,image.tag=k8stest,image.pullPolicy=Never \
  --set publicURL=$public,ingress.enabled=false,preStopSleep=1,syncLineage.claimName=hearth-lineage \
  --set config.S3_ENDPOINT=minio.hearth-deps.svc:9000,config.S3_USE_SSL=false,config.TRUSTED_PROXIES=10.244.0.0/16 \
  --set networkPolicy.ingressNamespaceLabels."kubernetes\.io/metadata\.name"=$CLIENT_NS \
  --set secrets.create=true \
  --set-string secrets.values.DATABASE_URL="postgres://hearth:$dbpass@postgres.hearth-deps.svc:5432/hearth?sslmode=disable" \
  --set-string secrets.values.VALKEY_URL=redis://valkey.hearth-deps.svc:6379/0 \
  --set-string secrets.values.S3_ACCESS_KEY=hearth \
  --set-string secrets.values.s3-secret-key="$dbpass" \
  --set-string secrets.values.master\\.key="$masterkey" >/dev/null
pass "helm install with the migration Job, $(( $(date +%s) - t0 ))s to ready"
# The Job (a hook) succeeded and was removed; the database has the schema.
migrated=$($K -n hearth-deps exec deploy/postgres -- psql -U hearth -d hearth -Atc "select count(*) from goose_db_version where is_applied")
[ "$migrated" -ge 2 ] || fail "migrations not applied ($migrated)"
pass "migrations applied by the Job ($migrated goose rows)"

# HPA keeps at least 2 replicas.
for i in $(seq 1 60); do
  ready=$($K -n "$NS" get deploy hearth -o jsonpath='{.status.readyReplicas}')
  [ "${ready:-0}" -ge 2 ] && break; sleep 2
done
[ "${ready:-0}" -ge 2 ] || fail "only ${ready:-0} replicas ready"
pass "2 replicas ready (HPA minReplicas)"
mapfile -t pods < <($K -n "$NS" get pods -l app.kubernetes.io/component=server -o jsonpath='{range .items[*]}{.metadata.name}{"\n"}{end}')

# ----------------------------------------------------------- client ----
# A curl pod in the namespace the NetworkPolicy lets in.
$K -n "$CLIENT_NS" run client --image=hearth-k8stest/curl:8.14.1 --image-pull-policy=Never --restart=Never --command -- sleep 3600 >/dev/null
$K -n "$CLIENT_NS" wait --for=condition=ready pod/client --timeout=60s >/dev/null
C() { $K -n "$CLIENT_NS" exec client -- "$@"; }
# job runs a shell script as its own pod in the client namespace (a
# process left running from `kubectl exec` dies with the exec); its output
# is read with `kubectl logs`.
job() {
  $K -n "$CLIENT_NS" run "$1" --image=hearth-k8stest/curl:8.14.1 --image-pull-policy=Never --restart=Never --command -- sh -c "$2" >/dev/null
  $K -n "$CLIENT_NS" wait --for=condition=ready "pod/$1" --timeout=60s >/dev/null 2>&1 || true
}
svc=http://hearth.$NS.svc
[ "$(C curl -s -o /dev/null -w '%{http_code}' $svc/readyz)" = 200 ] || fail "readyz through the Service"
pass "/readyz through the Service: 200"
# Anyone else is kept out by the NetworkPolicy (where the CNI enforces it).
$K -n hearth-deps run outsider --image=hearth-k8stest/curl:8.14.1 --image-pull-policy=Never --restart=Never --command -- \
  curl -s -m 5 -o /dev/null -w '%{http_code}' $svc/readyz >/dev/null 2>&1 || true
$K -n hearth-deps wait --for=jsonpath='{.status.phase}'=Succeeded pod/outsider --timeout=30s >/dev/null 2>&1 || true
outsider=$($K -n hearth-deps logs outsider 2>/dev/null || true)
if [ "$outsider" = "200" ]; then echo "NOTE  NetworkPolicy not enforced by this cluster's CNI (outsider got 200)"; else pass "NetworkPolicy: a pod outside the allowed namespace is refused (${outsider:-no answer})"; fi

# ------------------------------------------- sessions across pods ----
adminpw=$(head -c 18 /dev/urandom | base64 | tr -d '/+=')
printf '%s\n' "$adminpw" | $K -n "$NS" exec -i "${pods[0]}" -- /hearth user create --username admin --admin >/dev/null
# Sign in on pod 0, use the session on pod 1 (their own addresses, not the
# Service), both in the cluster network.
ip0=$($K -n "$NS" get pod "${pods[0]}" -o jsonpath='{.status.podIP}')
ip1=$($K -n "$NS" get pod "${pods[1]}" -o jsonpath='{.status.podIP}')
cookie=$(C curl -s -D - -o /dev/null -H "Origin: $public" -H 'Content-Type: application/json' \
  -d "{\"login\":\"admin\",\"password\":\"$adminpw\"}" "http://$ip0:8080/api/v1/auth/signin" | tr -d '\r' | sed -n 's/^[Ss]et-[Cc]ookie: \(hearth=[^;]*\).*/\1/p')
[ -n "$cookie" ] || fail "sign-in on ${pods[0]}"
me=$(C curl -s -o /dev/null -w '%{http_code}' -H "Cookie: $cookie" "http://$ip1:8080/api/v1/auth/me")
[ "$me" = 200 ] || fail "session from ${pods[0]} refused on ${pods[1]} ($me)"
pass "signed in on ${pods[0]}, session works on ${pods[1]}"

# ------------------------------- event stream through a restart ----
# A browser's EventSource reconnects by itself; this loop does the same.
job streamer "while true; do curl -sN -m 600 -H 'Cookie: $cookie' $svc/api/v1/events; sleep 1; done"
hellos() { $K -n "$CLIENT_NS" logs streamer 2>/dev/null | grep -c '^event: hello' || true; }
sleep 3
before=$(hellos)
[ "$before" -ge 1 ] || fail "event stream did not open"
old=$($K -n "$NS" get pods -l app.kubernetes.io/component=server -o name)
t0=$(date +%s)
$K -n "$NS" rollout restart deploy/hearth >/dev/null
$K -n "$NS" rollout status deploy/hearth --timeout=180s >/dev/null
# The old pods drain after their preStop sleep: wait until they are gone,
# then give the client its reconnect (EventSource retries after 3 s).
$K -n "$NS" wait --for=delete $old --timeout=120s >/dev/null
sleep 4
after=$(hellos)
[ "$after" -gt "$before" ] || fail "event stream did not reconnect after the restart"
pass "event stream reconnected through a rolling restart ($before -> $after connections, restart took $(( $(date +%s) - t0 ))s)"

# ------------------------------------------ a request through a drain ----
# A ~900 kB request sent slowly (about 4 s: the API reads a body for at
# most 5 s) to one pod, which is deleted a second in, so SIGTERM comes
# while the body is still arriving (preStopSleep is 1 s in this test): the
# drain lets it finish (422: the body was read and judged) instead of the
# connection being cut. The files upload API is not on this branch;
# uploads come in chunks, each such a request.
mapfile -t pods < <($K -n "$NS" get pods -l app.kubernetes.io/component=server -o jsonpath='{range .items[*]}{.metadata.name}{"\n"}{end}')
victim=${pods[0]}
vip=$($K -n "$NS" get pod "$victim" -o jsonpath='{.status.podIP}')
# The script runs in the pod's own shell: quoted here so nothing expands
# on this side; its two values are set in front of it.
read -r -d '' SLOW <<'EOS' || true
body=$(head -c 900000 /dev/zero | tr '\0' a)
printf '{"login":"x","password":"%s"}' "$body" > /tmp/body.json
echo started
curl -s -o /dev/null -w 'code=%{http_code}\n' --limit-rate 220k -H "Origin: $PUBLIC" -H 'Content-Type: application/json' \
  --data-binary @/tmp/body.json "http://$VIP:8080/api/v1/auth/signin"
echo done
EOS
job slow "PUBLIC=$public VIP=$vip; $SLOW"
for i in $(seq 1 20); do $K -n "$CLIENT_NS" logs slow 2>/dev/null | grep -q '^started' && break; sleep 0.5; done
sleep 1
t0=$(date +%s)
$K -n "$NS" delete pod "$victim" --wait=false >/dev/null
for i in $(seq 1 40); do $K -n "$CLIENT_NS" logs slow 2>/dev/null | grep -q '^done' && break; sleep 1; done
code=$($K -n "$CLIENT_NS" logs slow 2>/dev/null | sed -n 's/^code=//p')
[ "$code" = 422 ] || fail "request in flight was cut when its pod was deleted (got '${code}')"
pass "request in flight finished on a deleted pod (HTTP $code, $(( $(date +%s) - t0 ))s after the delete)"
$K -n "$NS" rollout status deploy/hearth --timeout=120s >/dev/null

# ------------------------------------------------------ HPA, PDB ----
$K -n "$NS" get hpa hearth -o jsonpath='{.spec.minReplicas}/{.spec.maxReplicas}' | grep -q '^2/6$' || fail "HPA"
pass "HPA present: 2 to 6 replicas on CPU (kind has no metrics server, so it does not scale here)"
for i in $(seq 1 60); do
  ready=$($K -n "$NS" get deploy hearth -o jsonpath='{.status.readyReplicas}')
  [ "${ready:-0}" -ge 2 ] && break; sleep 2
done
mapfile -t pods < <($K -n "$NS" get pods -l app.kubernetes.io/component=server --field-selector=status.phase=Running -o jsonpath='{range .items[*]}{.metadata.name}{"\n"}{end}')
evict() {
  printf '{"apiVersion":"policy/v1","kind":"Eviction","metadata":{"name":"%s","namespace":"%s"}}' "$1" "$NS" > "$work/evict.json"
  $K create --raw "/api/v1/namespaces/$NS/pods/$1/eviction" -f "$work/evict.json" >/dev/null 2>"$work/evict.err"
}
evict "${pods[0]}" || fail "first eviction refused: $(cat "$work/evict.err")"
if evict "${pods[1]}"; then fail "PDB let the last pod be evicted"; fi
grep -qi "disruption budget" "$work/evict.err" || fail "second eviction refused for another reason: $(cat "$work/evict.err")"
pass "PodDisruptionBudget: first eviction allowed, second refused (minAvailable 1)"

echo "all checks passed; removing the cluster"
