#!/usr/bin/env bash
# Deploys the Agent Factory's Dispatcher and the live Coder (ticket 13).
#
#   scripts/factory-dispatcher-deploy.sh <dispatcher-image@sha256:...>
#
# Rerunnable: every step converges. The database password is generated once and
# kept; the role's password is re-synced from it on every run. Images must be
# digest-pinned. Prerequisites, from scripts/factory-secrets.sh: the Secrets
# factory/factory-github-app, factory/factory-s3 and kagent/factory-github-read.
# Build the Dispatcher image with scripts/build-factory-dispatcher.sh.
#
# Optional environment (or the factory env file):
#   FACTORY_REPOS           owner/name=agent,...   default rkandru/factory-sandbox=coder
#   FACTORY_HARNESS_IMAGE   the Coder harness, digest-pinned (default: ticket 06's)
#   FACTORY_S3_BUCKET       required, for the Coder's Snapshots and the Run Artifacts
#   FACTORY_S3_REGION       required, for the Dispatcher's S3 egress rule
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# shellcheck source=lib/factory-env.sh
. "${here}/scripts/lib/factory-env.sh"
load_factory_env

image="${1:-${FACTORY_DISPATCHER_IMAGE_REF:-}}"
harness="${FACTORY_HARNESS_IMAGE:-ghcr.io/rkandru/factory-harness@sha256:f5943fde258ddafbaa9b6b4d9a3c94fed615fb369af66f1380fa877b3ce41e34}"
repos="${FACTORY_REPOS:-rkandru/factory-sandbox=coder}"
: "${FACTORY_S3_BUCKET:?set in the factory env file}"
: "${FACTORY_S3_REGION:?set in the factory env file}"
[ -n "${image}" ] || { echo "usage: $0 <dispatcher-image@sha256:digest>" >&2; exit 2; }
for ref in "${image}" "${harness}"; do
  case "${ref}" in *@sha256:*) ;; *) echo "image must be digest-pinned: ${ref}" >&2; exit 2 ;; esac
done

ensure_factory_namespaces

need_secret() {
  kubectl -n "$1" get secret "$2" >/dev/null 2>&1 || {
    echo "missing Secret $1/$2: run scripts/factory-secrets.sh first" >&2; exit 1; }
}
need_secret factory factory-github-app
need_secret factory factory-s3
need_secret kagent factory-github-read

# The Dispatcher's own database and role on the shared Postgres. The password
# is hex, so it needs no quoting, and travels on stdin, not in a command line.
db=factory_dispatcher
if kubectl -n factory get secret factory-dispatcher-db >/dev/null 2>&1; then
  pw="$(kubectl -n factory get secret factory-dispatcher-db -o jsonpath='{.data.PASSWORD}' | base64 -d)"
else
  pw="$(openssl rand -hex 24)"
fi
kubectl -n agentic exec -i postgres-0 -- psql -v ON_ERROR_STOP=1 -q -U litellm -d litellm <<SQL
DO \$\$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '${db}') THEN
    CREATE ROLE ${db} LOGIN;
  END IF;
END \$\$;
ALTER ROLE ${db} PASSWORD '${pw}';
SELECT 'CREATE DATABASE ${db} OWNER ${db}'
  WHERE NOT EXISTS (SELECT 1 FROM pg_database WHERE datname = '${db}') \gexec
SQL
kubectl -n factory create secret generic factory-dispatcher-db \
  --from-literal=PASSWORD="${pw}" \
  --from-literal=DATABASE_URL="postgres://${db}:${pw}@postgres.agentic.svc.cluster.local:5432/${db}?sslmode=disable" \
  --dry-run=client -o yaml | kubectl apply -f - >/dev/null
echo "database ${db} ready"

render() {
  sed -e "s|__DISPATCHER_IMAGE__|${image}|" -e "s|__FACTORY_REPOS__|${repos}|" \
      -e "s|__HARNESS_IMAGE__|${harness}|" -e "s|__FACTORY_S3_BUCKET__|${FACTORY_S3_BUCKET}|" \
      -e "s|__S3_BUCKET_HOST__|${FACTORY_S3_BUCKET}.s3.${FACTORY_S3_REGION}.amazonaws.com|" \
      -e "s|__S3_REGION_HOST__|s3.${FACTORY_S3_REGION}.amazonaws.com|" "$1"
}
render "${here}/deploy/factory-dispatcher/dispatcher.yaml" | kubectl apply -f -
kubectl -n factory rollout status deploy/factory-dispatcher --timeout=180s

# The Coder goes in after the Dispatcher, so its tools exist when it is ready.
render "${here}/deploy/factory-dispatcher/coder.yaml" | kubectl apply -f -
kubectl -n kagent wait --for=condition=Ready agent.api.kagent.dev/coder --timeout=300s

echo "Dispatcher ${image}"
echo "Coder      ${harness}"
echo "Label a factory-sandbox Ticket ready-for-agent to start a Run."
