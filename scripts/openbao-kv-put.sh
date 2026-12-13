#!/usr/bin/env bash
# Writes secrets into OpenBao from a file you keep outside git, as DevOps:
#
#   scripts/openbao-kv-put.sh PATH FILE
#
# PATH is under the KV v2 mount `secret`: `platform/...` (DevOps-owned, e.g.
# platform/mcp/grafana-mcp, platform/backstage/oidc) or `agents/<team>/...`.
# FILE (mode 600) holds KEY=VALUE lines, one per property; blank lines and
# `#` comments are skipped, and a value runs to the end of its line. Every
# property in FILE becomes one new version at PATH (properties not in FILE are
# dropped from that version, as with `bao kv put`).
#
# Nothing is printed but the path and the property names. Values travel to the
# pod base64-encoded on `kubectl exec` stdin; the write uses a 15-minute child
# of the root token, revoked on exit. Teams writing their own keys log in as
# <team>-dev instead (docs/runbooks/openbao.md "Writing secrets").
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source-path=SCRIPTDIR source=lib/openbao.sh
. "${SCRIPT_DIR}/lib/openbao.sh"

KV_PATH="${1:-}"
FILE="${2:-}"
[ -n "${KV_PATH}" ] && [ -n "${FILE}" ] || die "usage: $0 PATH FILE"
[[ "${KV_PATH}" =~ ^(platform|agents/[a-z0-9][a-z0-9-]*)/[A-Za-z0-9._/-]+$ ]] \
  || die "PATH must be platform/<name> or agents/<team>/<name>"
require_private_file "${FILE}"

# KEY=VALUE lines -> one JSON object, built by jq from the file (values never
# pass through a command line), then base64 so it is a single line.
PAYLOAD="$(jq -Rn '
  [inputs | select(test("^\\s*(#|$)") | not)
   | capture("^(?<k>[A-Za-z_][A-Za-z0-9_.-]*)=(?<v>.*)$")
     // error("bad line (want KEY=VALUE): " + (.[0:20]))]
  | map({(.k): .v}) | add // error("no KEY=VALUE lines")' < "${FILE}" | base64 | tr -d '\n')"
KEYS="$(printf '%s' "${PAYLOAD}" | base64 -d | jq -r 'keys | join(", ")')"

read_root_token ROOT_TOKEN
{
  admin_prelude
  cat <<SCRIPT
printf '%s' "\$PAYLOAD" | base64 -d | bao kv put -mount=secret "${KV_PATH}" - >/dev/null
unset PAYLOAD
echo "wrote secret/${KV_PATH} (properties: ${KEYS})"
SCRIPT
} | bao_in_pod ROOT_TOKEN PAYLOAD
unset ROOT_TOKEN PAYLOAD
