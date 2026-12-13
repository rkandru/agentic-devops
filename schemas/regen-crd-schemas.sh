#!/usr/bin/env bash
# Regenerates the kubeconform schemas for what charts/kagent-agent renders:
#   schemas/kagent/            from the live cluster's api.kagent.dev CRDs (the pinned kagent)
#   schemas/external-secrets/  from the pinned External Secrets Operator release
#   schemas/kubernetes/        core kinds the chart renders (ConfigMap, the smoke-check Job), for the cluster's minor version
# Run from anywhere with kubectl pointed at the homelab; commit the result.
set -euo pipefail
cd "$(dirname "$0")/.."

ESO_VERSION="${ESO_VERSION:-v2.15.0}"
K8S_VERSION="${K8S_VERSION:-v1.36.0}"
convert() { (cd src/agentspec && go run ./cmd/crd2schema "$@"); }

kagent_crds=$(kubectl get crd -o name | grep '\.api\.kagent\.dev$')
echo "kagent $(kubectl -n kagent get deploy kagent-controller -o jsonpath='{.spec.template.spec.containers[0].image}' 2>/dev/null || echo '?')"
rm -f schemas/kagent/*.json
# shellcheck disable=SC2086
kubectl get -o json $kagent_crds | convert -out ../../schemas/kagent -group api.kagent.dev

rm -f schemas/external-secrets/*.json
curl -fsSL "https://raw.githubusercontent.com/external-secrets/external-secrets/${ESO_VERSION}/deploy/crds/bundle.yaml" |
  convert -out ../../schemas/external-secrets -group external-secrets.io -kinds ExternalSecret,ClusterSecretStore,SecretStore
echo "external-secrets ${ESO_VERSION}"

mkdir -p schemas/kubernetes
for kind in configmap-v1 job-batch-v1; do
  curl -fsSL -o "schemas/kubernetes/${kind}.json" \
    "https://raw.githubusercontent.com/yannh/kubernetes-json-schema/master/${K8S_VERSION}-standalone-strict/${kind}.json"
done
echo "kubernetes ${K8S_VERSION}"
ls schemas/kagent schemas/external-secrets schemas/kubernetes
