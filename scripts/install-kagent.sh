#!/usr/bin/env bash
# Installs, or upgrades in place, kagent 1.0.0-alpha16 with Agent Substrate on
# the current kube context, from the pinned config in deploy/kagent-install/
# (ADR 0002). Rerunnable: `kagent install` is helm upgrade --install for every
# release, and the CA/JWT pools it creates are kept once they exist.
#
#   ./scripts/factory-secrets.sh    # first: the Secrets this install mounts
#   ./scripts/install-kagent.sh
#
# Why the CLI and not plain Helm or Argo CD: alpha16 is four charts plus CA and
# JWT pools that only `kagent install` knows how to generate, in order. The
# chart versions come from cli-config.yaml, not from the CLI binary, but the
# binary must still be alpha16 because the install logic lives in it.
#
# The OpenAI key comes from your environment or env file (lib/factory-env.sh).
# `kagent install` passes it to Helm as --set, so for the few seconds Helm runs
# it is visible in this machine's process table, and it ends up in the Helm
# release record. Its chart owns the kagent-openai Secret, so it cannot come
# from a pre-made one.
set -euo pipefail

KAGENT_VERSION="1.0.0-alpha16"
SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
CONFIG="${SCRIPT_DIR}/../deploy/kagent-install/cli-config.yaml"
# shellcheck source-path=SCRIPTDIR source=lib/factory-env.sh
. "${SCRIPT_DIR}/lib/factory-env.sh"

die() { echo "ERROR: $*" >&2; exit 1; }

for tool in kagent helm kubectl; do
  command -v "${tool}" >/dev/null || die "${tool} not found in PATH"
done

# Captured first: `cmd | grep -q` under pipefail can fail on SIGPIPE.
cli_version="$(kagent version 2>/dev/null || true)"
if ! grep -Eq "\"kagent_version\": *\"${KAGENT_VERSION}\"" <<<"${cli_version}"; then
  die "kagent CLI must be ${KAGENT_VERSION}. Install it with:
  curl -fsSL https://raw.githubusercontent.com/kagent-dev/kagent/v${KAGENT_VERSION}/scripts/get-kagent | bash -s -- --version v${KAGENT_VERSION}"
fi

# Substrate's pod identity needs these on Kubernetes 1.36 (talos-homelab
# talos/patches/cluster.yaml turns them on at cluster create).
cert_apis="$(kubectl api-resources --api-group=certificates.k8s.io -o name)"
grep -q '^podcertificaterequests\.' <<<"${cert_apis}" \
  || die "the cluster does not serve PodCertificateRequest. Recreate it with talos-homelab's talos/patches/cluster.yaml, which enables the feature gates."

load_factory_env
[ -n "${OPENAI_API_KEY:-}" ] || die "OPENAI_API_KEY is not set (environment or ${FACTORY_ENV_FILE:-~/.secrets/factory.env})"

for secret in ate-system/factory-s3 kagent/kagent-push-signing; do
  if ! kubectl -n "${secret%%/*}" get secret "${secret#*/}" >/dev/null 2>&1; then
    die "the install mounts ${secret}; run scripts/factory-secrets.sh first"
  fi
done

ensure_factory_namespaces

kagent --config "${CONFIG}" install --namespace kagent

kubectl -n kagent rollout status deployment/kagent-controller --timeout=300s
kubectl -n kagent get workerpools
echo "kagent ${KAGENT_VERSION} installed. Verify Snapshots: deploy/kagent-install/README.md"
