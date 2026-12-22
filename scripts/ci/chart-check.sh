#!/usr/bin/env bash
# scripts/ci/chart-check.sh [CHART] - render the Helm chart and check it
# against Kubernetes' schemas and against the server it deploys.
#
# Why: the chart (deploy/kubernetes/hearth) is not run by any test, so it
# drifted twelve days behind the server once (one Deployment where the
# server had become web and jobs, two secret files of fourteen, no
# Qdrant). This keeps it honest on every run, without a cluster:
#
#   1. helm lint, with the default values and with examples/full.yaml;
#   2. helm template of both, through kubeconform (strict, Kubernetes'
#      schemas at a fixed commit and the ServiceMonitor's CRD schema);
#   3. scripts/ci/chart-check.py on the full render: both roles, the HPA on
#      web only, a PodDisruptionBudget per role, every *_FILE setting of
#      internal/config mounted, every setting the chart passes one
#      internal/config reads, the probes, the grace period against
#      internal/stopping/budget.json's waits, the writable folders mounted;
#   4. values the chart must refuse are refused.
#
# The tools are pinned by version and SHA-256 (scripts/ci/chart-tools.sh).
# Runs in .github/workflows/tests.yml (job "chart") and on any test
# machine with bash, curl and python3; never on the live server
# (scripts/lib/not-here.sh).
set -euo pipefail
. "$(dirname "$0")/../lib/not-here.sh"
cd "$(dirname "$0")/../.."
chart=${1:-deploy/kubernetes/hearth}

# The Kubernetes release the schemas are checked against (the k3s the
# chart was last installed on, README.md "Tested"), and Kubernetes'
# schemas at a fixed commit.
KUBE_VERSION=1.37.3
SCHEMAS=https://raw.githubusercontent.com/yannh/kubernetes-json-schema/e62c03bd5a52fd34ff6ac28d083e2a300e0ae7c1

tools=$(scripts/ci/chart-tools.sh)
work=$PWD/.work/chart-check
mkdir -p "$work"
helm() { "$tools/helm" "$@"; }

# The default values need only the one required value.
defaults=(--set syncLineage.claimName=hearth-lineage)
full=(-f "$chart/examples/full.yaml")

echo "== helm lint"
helm lint --strict "$chart" "${defaults[@]}"
helm lint --strict "$chart" "${full[@]}"

# The renders checked: the defaults; every companion; every companion
# with a SHUTDOWN_SECONDS of each role's own (the grace must follow the
# value the process runs with); and the chart making its own Secret (the
# migration Job then reads a hook copy).
renders=(default full full-roles create)
helm template hearth "$chart" "${defaults[@]}" > "$work/default.yaml"
helm template hearth "$chart" "${full[@]}" > "$work/full.yaml"
helm template hearth "$chart" "${full[@]}" --set web.config.SHUTDOWN_SECONDS=300 \
  --set jobs.config.SHUTDOWN_SECONDS=120 > "$work/full-roles.yaml"
helm template hearth "$chart" "${defaults[@]}" --set secrets.create=true \
  --set-string secrets.values.DATABASE_URL=postgres://x,secrets.values.VALKEY_URL=redis://x > "$work/create.yaml"

# Each client stands alone. No credential value is part of these renders.
for client in GOOGLE ZOOM MICROSOFT WEBEX; do
  lower=${client,,}
  renders+=("meeting-$lower")
  helm template hearth "$chart" "${defaults[@]}" \
    --set-string publicURL=https://hearth.example.org:8443 --set-string ingress.tlsSecret=hearth-tls \
    --set-string "config.CONFERENCE_${client}_CLIENT_ID=example-client" \
    --set-string "secrets.files.CONFERENCE_${client}_CLIENT_SECRET_FILE.key=conference-$lower-client-secret" \
    --set-string "secrets.files.CONFERENCE_${client}_CLIENT_SECRET_FILE.secret=hearth-meetings" \
    --set-string 'ingress.annotations.nginx\.ingress\.kubernetes\.io/whitelist-source-range=192.0.2.0/24' \
    > "$work/meeting-$lower.yaml"
done
renders+=(bigbluebutton full-external)
helm template hearth "$chart" "${defaults[@]}" --set config.BIGBLUEBUTTON_URL=https://class.example.org \
  --set secrets.files.BIGBLUEBUTTON_SECRET_FILE.key=bigbluebutton-secret \
  --set secrets.files.BIGBLUEBUTTON_SECRET_FILE.secret=hearth-bigbluebutton > "$work/bigbluebutton.yaml"
helm template hearth "$chart" "${full[@]}" --set ingress.enabled=false > "$work/full-external.yaml"

echo "== kubeconform (Kubernetes $KUBE_VERSION, strict)"
for f in "${renders[@]}"; do
  "$tools/kubeconform" -strict -summary -cache "$tools/schemas" -kubernetes-version "$KUBE_VERSION" \
    -schema-location "$SCHEMAS/{{.NormalizedKubernetesVersion}}-standalone{{.StrictSuffix}}/{{.ResourceKind}}{{.KindSuffix}}.json" \
    -schema-location "$tools/crd/{{.ResourceKind}}_{{.ResourceAPIVersion}}.json" \
    "$work/$f.yaml"
done

echo "== the chart against the server"
args=()
for f in "${renders[@]}"; do
  "$tools/yq" ea -o=json '[.]' "$work/$f.yaml" > "$work/$f.json"
  args+=(--render "$f=$work/$f.json")
done
"$tools/yq" -o=json '.' "$chart/values.yaml" > "$work/values.json"
python3 -I scripts/ci/chart-check.py --config internal/config --budget internal/stopping/budget.json \
  --reporter internal/observe/reporter.go \
  --values "$work/values.json" "${args[@]}"

echo "== values the chart refuses"
refuse() { # what, then helm's --set arguments
  local what=$1; shift
  if helm template hearth "$chart" "${defaults[@]}" "$@" >/dev/null 2>"$work/refused.err"; then
    echo "FAIL  not refused: $what"; exit 1
  fi
  echo "ok    refused: $what: $(sed -n 's/^Error: .*): //p' "$work/refused.err" | head -1)"
}
refuse "a *_FILE setting in config" --set config.LITELLM_KEY_FILE=/x
refuse "a setting the chart owns in config" --set config.HEARTH_ROLE=all
refuse "a setting the chart owns in web.config" --set web.config.MIGRATE_ON_START=true
refuse "two secret files on one key" --set secrets.files.LITELLM_KEY_FILE.key=master.key
refuse "a secret file without its key" --set secrets.files.QDRANT_API_KEY_FILE.secret=other
refuse "a meeting client without its file" --set config.CONFERENCE_ZOOM_CLIENT_ID=example-client
refuse "a meeting file without its client" --set secrets.files.CONFERENCE_GOOGLE_CLIENT_SECRET_FILE.key=google
refuse "an inline OAuth client secret" --set config.CONFERENCE_MICROSOFT_CLIENT_SECRET=forbidden
refuse "a client on only one role" --set web.config.CONFERENCE_ZOOM_CLIENT_ID=example-client
refuse "a client file on only one role" --set config.CONFERENCE_GOOGLE_CLIENT_ID=example-client \
  --set secrets.files.CONFERENCE_GOOGLE_CLIENT_SECRET_FILE.key=google \
  --set 'secrets.files.CONFERENCE_GOOGLE_CLIENT_SECRET_FILE.roles={web}'
refuse "an HTTP callback" --set publicURL=http://hearth.example.org --set config.CONFERENCE_ZOOM_CLIENT_ID=example-client \
  --set secrets.files.CONFERENCE_ZOOM_CLIENT_SECRET_FILE.key=zoom
refuse "BigBlueButton without a file" --set config.BIGBLUEBUTTON_URL=https://class.example.org
refuse "a BigBlueButton CA alone" --set secrets.files.BIGBLUEBUTTON_CA_FILE.key=ca.pem
refuse "a BigBlueButton secret in the environment" --set secrets.env.BIGBLUEBUTTON_SECRET.key=forbidden
refuse "no lineage claim" --set syncLineage.claimName=
refuse "the mail channel without its key" --set mailChannel.enabled=true --set 'mailChannel.from[0].podSelector.matchLabels.app=mail'
refuse "the mail channel's key without the channel" --set secrets.files.MAIL_SERVICE_KEY_FILE.key=k --set 'secrets.files.MAIL_SERVICE_KEY_FILE.roles={web}'
refuse "the mail channel's key on jobs" --set mailChannel.enabled=true --set 'mailChannel.from[0].podSelector.matchLabels.app=mail' --set secrets.files.MAIL_SERVICE_KEY_FILE.key=k
refuse "the mail channel open to everyone" --set mailChannel.enabled=true --set secrets.files.MAIL_SERVICE_KEY_FILE.key=k --set 'secrets.files.MAIL_SERVICE_KEY_FILE.roles={web}'
echo "chart check passed"
