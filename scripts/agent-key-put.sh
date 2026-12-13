#!/usr/bin/env bash
# Stores your team's model API key where your Agent Spec's model.keyRef points,
# logged in as YOUR TEAM (never root):
#
#   scripts/agent-key-put.sh TEAM NAME              # prompts, input hidden
#   pbpaste | scripts/agent-key-put.sh TEAM NAME    # or any stdin
#
# writes property apiKey at agents/TEAM/NAME in OpenBao (KV v2 mount `secret`),
# as a new version. Your Agent Spec then says
#   model: {provider: anthropic, name: <model>, keyRef: agents/TEAM/NAME}
# Running it again with a new key is a rotation: no PR needed, the agent picks
# it up within the chart's refresh interval (docs/runbooks/model-keys.md).
#
# The key is never an argument, never echoed and never printed. The script
# prints the path, the new version and a short SHA-256 fingerprint of the key
# (enough to check which key a Secret holds, useless to an attacker).
#
# Homelab: logs in as userpass TEAM-dev (password from
# ~/.secrets/openbao-users.json, read without printing) through a temporary
# port-forward. Company: `vault login -method=oidc` first, then run with
# BAO_ADDR (or VAULT_ADDR) set; the script uses your token (VAULT_TOKEN, or
# export BAO_TOKEN="$(cat ~/.vault-token)") and the same paths.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source-path=SCRIPTDIR source=lib/agent-key.sh
. "${SCRIPT_DIR}/lib/agent-key.sh"

[ $# -eq 2 ] || die "usage: $0 TEAM NAME   (the key is read from a prompt or stdin, never an argument)"
TEAM="$1"
NAME="$2"
check_team_and_name "${TEAM}" "${NAME}"
KV_PATH="agents/${TEAM}/${NAME}"

if [ -t 0 ]; then
  IFS= read -r -s -p "API key for ${KV_PATH} (input hidden): " API_KEY
  echo >&2
else
  IFS= read -r API_KEY || [ -n "${API_KEY:-}" ]
fi
API_KEY="${API_KEY%$'\r'}"
[ -n "${API_KEY}" ] || die "empty key"
case "${API_KEY}" in *[[:space:]]*) die "the key contains whitespace; paste only the key" ;; esac
# Provider keys are a few hundred characters. A 60 kB test value was sent as
# a header by the egress gateway and hung the session (docs/runbooks/model-keys.md).
[ "${#API_KEY}" -le 4096 ] || die "the key is ${#API_KEY} characters; a provider key is far shorter"
LC_ALL=C
case "${API_KEY}" in *[![:print:]]*) die "the key contains non-printable characters" ;; esac
FINGERPRINT="$(printf '%s' "${API_KEY}" | shasum -a 256 | cut -c1-12)"

bao_connect
bao_login_team "${TEAM}"

VERSION="$(printf '%s' "${API_KEY}" \
  | jq -Rs --arg p "${KEY_PROPERTY}" '{data: {($p): .}}' \
  | bao_api POST "secret/data/${KV_PATH}" | jq -r '.data.version')" \
  || die "write to secret/${KV_PATH} refused (is ${TEAM} your team?)"
unset API_KEY

echo "wrote secret/${KV_PATH} property ${KEY_PROPERTY}: version ${VERSION}, sha256 ${FINGERPRINT}..."
echo "Agent Spec: model.keyRef: ${KV_PATH}"
