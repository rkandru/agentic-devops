#!/usr/bin/env bash
# Raft snapshots of OpenBao, to a local file (until an S3 bucket exists for the
# chart's snapshot agent; see deploy/openbao/values.yaml `snapshotAgent`).
#
#   scripts/openbao-snapshot.sh save [FILE]
#       default FILE: ~/.secrets/openbao-snapshots/openbao-<UTC time>.snap (0600)
#   scripts/openbao-snapshot.sh restore FILE
#       replaces ALL OpenBao data with the snapshot. The snapshot is encrypted
#       with the barrier key of the cluster it came from, so afterwards unseal
#       with THAT cluster's keys (same cluster: nothing changes).
#
# A snapshot holds every secret, encrypted; it is useless without 3 of the 5
# unseal keys, so keep it apart from ~/.secrets/openbao-init.json in any
# offline backup. Uses a 15-minute child of the root token, revoked on exit.
# Runbook: docs/runbooks/openbao.md ("Snapshot and restore").
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source-path=SCRIPTDIR source=lib/openbao.sh
. "${SCRIPT_DIR}/lib/openbao.sh"

cmd="${1:-}"
STAGE=/tmp/openbao.snap   # the pod's /tmp emptyDir

case "${cmd}" in
  save)
    umask 077
    out="${2:-${HOME}/.secrets/openbao-snapshots/openbao-$(date -u +%Y%m%dT%H%M%SZ).snap}"
    mkdir -p "$(dirname "${out}")"
    read_root_token ROOT_TOKEN
    {
      admin_prelude
      cat <<SCRIPT
bao operator raft snapshot save ${STAGE} >&2
SCRIPT
    } | bao_in_pod ROOT_TOKEN >&2
    unset ROOT_TOKEN
    kubectl exec -n "${OPENBAO_NS}" "${OPENBAO_POD}" -c openbao -- cat "${STAGE}" > "${out}"
    kubectl exec -n "${OPENBAO_NS}" "${OPENBAO_POD}" -c openbao -- rm -f "${STAGE}"
    [ -s "${out}" ] || die "snapshot ${out} is empty"
    echo "saved ${out} ($(wc -c < "${out}" | tr -d ' ') bytes)"
    ;;
  restore)
    in="${2:-}"
    [ -s "${in}" ] || die "usage: $0 restore FILE"
    kubectl exec -i -n "${OPENBAO_NS}" "${OPENBAO_POD}" -c openbao -- sh -c "cat > ${STAGE}" < "${in}"
    read_root_token ROOT_TOKEN
    {
      admin_prelude
      # The restore replaces the token store too, so the short-lived token
      # may no longer exist afterwards; don't fail on its revocation.
      cat <<SCRIPT
trap 'rm -f ${STAGE}' EXIT
bao operator raft snapshot restore -force ${STAGE}
echo "restored from snapshot"
SCRIPT
    } | bao_in_pod ROOT_TOKEN
    unset ROOT_TOKEN
    echo "If OpenBao is now sealed, run scripts/openbao-unseal.sh (with the keys of the snapshot's cluster)."
    ;;
  *)
    die "usage: $0 save [FILE] | restore FILE"
    ;;
esac
