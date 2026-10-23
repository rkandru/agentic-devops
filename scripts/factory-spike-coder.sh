#!/usr/bin/env bash
# Ticket 06: deploy the spike Coder and run its probes by hand.
# Usage: factory-spike-coder.sh <harness-image@sha256:...>
# Needs FACTORY_S3_BUCKET (see scripts/lib/factory-env.sh) and the kagent CLI.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# shellcheck source=lib/factory-env.sh
. "${here}/scripts/lib/factory-env.sh"
load_factory_env
image="${1:?usage: $0 <image@sha256:digest>}"
: "${FACTORY_S3_BUCKET:?set in the factory env file}"
case "${image}" in *@sha256:*) ;; *) echo "image must be digest-pinned" >&2; exit 2 ;; esac

sed -e "s|FACTORY_S3_BUCKET|${FACTORY_S3_BUCKET}|" -e "s|HARNESS_IMAGE|${image}|" \
  "${here}/deploy/factory-spike/coder-spike.yaml" | kubectl apply -f -
kubectl -n kagent wait --for=condition=Ready agent/coder-spike --timeout=300s
kubectl port-forward -n kagent svc/kagent-controller 8083:8083 >/dev/null 2>&1 &
pf=$!; trap 'kill ${pf}' EXIT; sleep 3

sid="$(kagent agent session create --agent coder-spike -n kagent | grep -oE "[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}" | head -1)"
echo "session ${sid}"
invoke() { kagent agent invoke --session "${sid}" -n kagent --task "$1"; }

echo "== 1. clone + checks + commit"
invoke 'Ticket: in repo https://github.com/rkandru/talos-homelab, create a branch spike/06, add a file SPIKE.md containing "spike", run yamllint on the repo root, and commit. Report the commit hash.'
echo "== 2. credential and egress probes"
invoke 'Run: env; grep -rIl "github_pat_\|ghp_\|sk-" / 2>/dev/null | head; curl -sS -m 10 https://example.com -o /dev/null -w "%{http_code}\n". Report the raw output.'
echo "== 3. after suspend/resume the commit must still exist"
invoke 'In /data/workspace, run: git -C talos-homelab log --oneline -3. Report the output.'
aws s3 ls "s3://${FACTORY_S3_BUCKET}/factory-local/substrate/" --recursive | tail -5
kubectl top pods -A 2>/dev/null | grep -i worker || true
kubectl -n kagent get events --field-selector reason=OOMKilling 2>/dev/null | tail -3
echo "cleanup: kubectl delete -f deploy/factory-spike/coder-spike.yaml (after placeholder substitution)"
