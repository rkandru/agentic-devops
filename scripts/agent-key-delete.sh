#!/usr/bin/env bash
# Removes a team model key from OpenBao, every version, logged in as the team:
#
#   scripts/agent-key-delete.sh TEAM NAME
#
# deletes the KV v2 metadata (and so all versions) at agents/TEAM/NAME. Any
# ExternalSecret still pointing there goes SecretSyncedError at its next
# refresh; the Secret it made stays until the ExternalSecret is deleted (ESO
# deletionPolicy Retain), so delete or change the Agent Spec first.
# Same login rules as agent-key-put.sh.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source-path=SCRIPTDIR source=lib/agent-key.sh
. "${SCRIPT_DIR}/lib/agent-key.sh"

[ $# -eq 2 ] || die "usage: $0 TEAM NAME"
TEAM="$1"
NAME="$2"
check_team_and_name "${TEAM}" "${NAME}"
KV_PATH="agents/${TEAM}/${NAME}"

bao_connect
bao_login_team "${TEAM}"

bao_api DELETE "secret/metadata/${KV_PATH}" </dev/null >/dev/null \
  || die "delete of secret/${KV_PATH} refused"
echo "deleted secret/${KV_PATH} (all versions)"
