#!/usr/bin/env bash
# Unseals every OpenBao server pod with 3 of the 5 key shares in
# OPENBAO_INIT_FILE. Needed after every OpenBao pod restart: the pod
# rescheduling, a node reboot, a cluster restart. Idempotent: an unsealed pod
# is left alone. The keys travel on `kubectl exec` stdin, never as arguments,
# and are never printed.
#
# Runbook: docs/runbooks/openbao.md ("Unseal after a restart").
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source-path=SCRIPTDIR source=lib/openbao.sh
. "${SCRIPT_DIR}/lib/openbao.sh"

require_private_file "${OPENBAO_INIT_FILE}"
K1="$(jq -er '.unseal_keys_b64[0]' "${OPENBAO_INIT_FILE}")"
K2="$(jq -er '.unseal_keys_b64[1]' "${OPENBAO_INIT_FILE}")"
K3="$(jq -er '.unseal_keys_b64[2]' "${OPENBAO_INIT_FILE}")"

pods="$(kubectl get pods -n "${OPENBAO_NS}" -l app.kubernetes.io/name=openbao,component=server \
  -o jsonpath='{.items[*].metadata.name}')"
[ -n "${pods}" ] && [ "${pods}" != " " ] || die "no OpenBao server pods in ${OPENBAO_NS}"

for pod in ${pods}; do
  kubectl wait -n "${OPENBAO_NS}" --for=jsonpath='{.status.phase}'=Running "pod/${pod}" --timeout=180s >/dev/null
  OPENBAO_POD="${pod}" bao_in_pod K1 K2 K3 <<'SCRIPT'
set -eu
sealed() { bao status -format=json 2>/dev/null | grep -q '"sealed": true'; }
if ! sealed; then echo "$HOSTNAME: already unsealed"; exit 0; fi
for k in "$K1" "$K2" "$K3"; do
  sealed || break
  printf '%s' "$k" | bao write -format=json sys/unseal key=- >/dev/null
done
unset K1 K2 K3 k
if sealed; then echo "$HOSTNAME: STILL SEALED" >&2; exit 1; fi
echo "$HOSTNAME: unsealed"
SCRIPT
done
unset K1 K2 K3
