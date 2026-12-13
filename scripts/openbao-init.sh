#!/usr/bin/env bash
# Initialises OpenBao once: `bao operator init` inside the pod, with its JSON
# output (5 unseal key shares, threshold 3, and the initial root token)
# written straight to OPENBAO_INIT_FILE (default ~/.secrets/openbao-init.json,
# chmod 600). Nothing from that output is printed, logged or kept anywhere
# else. Refuses to run if OpenBao is already initialised or the file exists.
#
# Next: scripts/openbao-unseal.sh, then scripts/openbao-configure.sh.
# Runbook: docs/runbooks/openbao.md.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source-path=SCRIPTDIR source=lib/openbao.sh
. "${SCRIPT_DIR}/lib/openbao.sh"

[ -e "${OPENBAO_INIT_FILE}" ] && die "${OPENBAO_INIT_FILE} already exists; OpenBao was initialised before. Not overwriting it."

initialized="$(kubectl exec -n "${OPENBAO_NS}" "${OPENBAO_POD}" -c openbao -- \
  bao status -format=json 2>/dev/null | jq -r '.initialized' || true)"
case "${initialized}" in
  false) ;;
  true) die "OpenBao is already initialised; the keys are wherever the first init put them." ;;
  *) die "could not read OpenBao status from ${OPENBAO_NS}/${OPENBAO_POD}" ;;
esac

umask 077
mkdir -p "$(dirname "${OPENBAO_INIT_FILE}")"
tmp="${OPENBAO_INIT_FILE}.partial"
trap 'rm -f "${tmp}"' EXIT

kubectl exec -n "${OPENBAO_NS}" "${OPENBAO_POD}" -c openbao -- \
  bao operator init -key-shares=5 -key-threshold=3 -format=json > "${tmp}"

# Check the shape without printing anything from it.
jq -e '(.unseal_keys_b64 | length) == 5 and (.root_token | length) > 0' "${tmp}" >/dev/null \
  || die "init output was not the expected JSON; ${tmp} removed. OpenBao may now be initialised: check 'bao status' before retrying."
chmod 600 "${tmp}"
mv "${tmp}" "${OPENBAO_INIT_FILE}"
trap - EXIT

echo "OpenBao initialised. Unseal keys and root token written to ${OPENBAO_INIT_FILE} (mode 600)."
echo "Back that file up somewhere offline now: without 3 of its 5 keys the data is unrecoverable."
echo "Next: scripts/openbao-unseal.sh"
