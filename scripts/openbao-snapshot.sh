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
CA_CERT="${OPENBAO_CA_DIR:-${HOME}/.secrets/openbao-ca}/ca.crt"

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
    # Not `bao operator raft snapshot restore`: in OpenBao 2.7.3 the CLI sends
    # a truncated body ("failed to close snapshot decompressor: unexpected
    # EOF") even though the file is intact. The HTTP API takes the same file
    # fine, so this posts it with curl through a port-forward. The token goes
    # in a 0600 header file, never on a command line.
    in="${2:-}"
    [ -s "${in}" ] || die "usage: $0 restore FILE"
    umask 077
    tmp="$(mktemp -d)"
    pf_pid=""
    trap 'rm -rf "${tmp}"; [ -n "${pf_pid}" ] && kill "${pf_pid}" 2>/dev/null || true' EXIT
    port="${OPENBAO_LOCAL_PORT:-18200}"
    kubectl -n "${OPENBAO_NS}" port-forward "pod/${OPENBAO_POD}" "${port}:8200" >/dev/null 2>&1 &
    pf_pid=$!
    read_root_token ROOT_TOKEN
    # A 10-minute child of the root token. The restore replaces the token
    # store with the snapshot's, so this token stops existing on its own.
    token="$(bao_in_pod ROOT_TOKEN <<'SCRIPT'
set -eu
export BAO_TOKEN="$ROOT_TOKEN"
unset ROOT_TOKEN
bao token create -policy=root -ttl=10m -explicit-max-ttl=10m -display-name=snapshot-restore -field=token
SCRIPT
)"
    unset ROOT_TOKEN
    printf 'X-Vault-Token: %s\n' "${token}" > "${tmp}/headers"
    unset token
    for _ in 1 2 3 4 5 6 7 8 9 10; do
      curl -s -o /dev/null --cacert "${CA_CERT}" "https://127.0.0.1:${port}/v1/sys/health?sealedcode=200" && break
      sleep 1
    done
    code="$(curl -sS --cacert "${CA_CERT}" -H @"${tmp}/headers" -X POST \
      --data-binary @"${in}" -o "${tmp}/out" -w '%{http_code}' \
      "https://127.0.0.1:${port}/v1/sys/storage/raft/snapshot-force")"
    [ "${code}" = 204 ] || die "restore failed: HTTP ${code} $(head -c 500 "${tmp}/out")"
    echo "restored from ${in}"
    echo "If OpenBao is now sealed, run scripts/openbao-unseal.sh (with the keys of the snapshot's cluster)."
    ;;
  *)
    die "usage: $0 save [FILE] | restore FILE"
    ;;
esac
