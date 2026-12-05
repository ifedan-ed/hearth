#!/usr/bin/env bash
# scripts/ci/chart-tools.sh [kubectl] - fetch the tools the chart's checks
# use, pinned by version and SHA-256, into .work/tools, and print their
# folder: helm, kubeconform, yq, the ServiceMonitor's CRD schema, and with
# "kubectl" kubectl too. A tool already there with the right checksum is
# kept.
#
# Used by scripts/ci/chart-check.sh (render and check, no cluster) and
# scripts/test-kubernetes.sh (install on a cluster).
set -euo pipefail
cd "$(dirname "$0")/../.."

HELM_VERSION=v4.3.2
HELM_SHA256=d1c0278d46beab79582d7e50f5b3dc206944ba8e577cde618513fd07daa53983
KUBECONFORM_VERSION=v0.8.0
KUBECONFORM_SHA256=9bc2bffbf71f261128533edaf912153948b7ff238f9a531ae6d34466ec287883
YQ_VERSION=v4.54.3
YQ_SHA256=129534601871538efe0ba4c5e62a34fb1d5f469bcb975c4fddeb467d82974973
KUBECTL_VERSION=v1.37.3
KUBECTL_SHA256=9a1b55af2795b25dd288dbef62387db9b5530087ab918d28c6ad067f2e3cb07c
# The ServiceMonitor's schema from the CRDs catalog at a fixed commit.
CRD_SCHEMA=https://raw.githubusercontent.com/datreeio/CRDs-catalog/a156431e79b70bc42c4a280a90abc1d5f1045e69/monitoring.coreos.com/servicemonitor_v1.json
CRD_SHA256=78062f4c2364bf6056a8df40cfb7039936f836014aff2078c0c598dfce69c51e

tools=$PWD/.work/tools/chart-$HELM_VERSION-$KUBECONFORM_VERSION-$YQ_VERSION-$KUBECTL_VERSION
mkdir -p "$tools/crd" "$tools/schemas"
fetch() { # url sha256 out
  [ -s "$3" ] && echo "$2  $3" | sha256sum -c --quiet - >/dev/null 2>&1 && return
  curl -fsSL --retry 3 -o "$3.part" "$1"
  echo "$2  $3.part" | sha256sum -c --quiet - >&2
  mv "$3.part" "$3"
}
fetch "https://get.helm.sh/helm-$HELM_VERSION-linux-amd64.tar.gz" "$HELM_SHA256" "$tools/helm.tgz"
fetch "https://github.com/yannh/kubeconform/releases/download/$KUBECONFORM_VERSION/kubeconform-linux-amd64.tar.gz" "$KUBECONFORM_SHA256" "$tools/kubeconform.tgz"
fetch "https://github.com/mikefarah/yq/releases/download/$YQ_VERSION/yq_linux_amd64" "$YQ_SHA256" "$tools/yq"
fetch "$CRD_SCHEMA" "$CRD_SHA256" "$tools/crd/servicemonitor_v1.json"
[ -x "$tools/helm" ] || tar -xzf "$tools/helm.tgz" -C "$tools" --strip-components=1 linux-amd64/helm
[ -x "$tools/kubeconform" ] || tar -xzf "$tools/kubeconform.tgz" -C "$tools" kubeconform
if [ "${1:-}" = kubectl ]; then
  fetch "https://dl.k8s.io/release/$KUBECTL_VERSION/bin/linux/amd64/kubectl" "$KUBECTL_SHA256" "$tools/kubectl"
fi
chmod +x "$tools"/helm "$tools"/kubeconform "$tools"/yq "$tools"/kubectl 2>/dev/null || true
echo "$tools"
