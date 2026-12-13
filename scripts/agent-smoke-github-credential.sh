#!/usr/bin/env bash
# Stores the GitHub credential the agents' smoke check comments with in
# OpenBao, without printing it:
#
#   scripts/agent-smoke-github-credential.sh app   <app-id> <private-key.pem>
#   scripts/agent-smoke-github-credential.sh token                      # prompts, input hidden
#
# Writes secret/platform/agent-smoke/github. ExternalSecret
# kagent/agent-smoke-github (charts/agent-catalog/templates/agent-smoke.yaml)
# turns every property into a file the smoke Jobs mount:
#
#   app:   appId, privateKey   A GitHub App installed on rkandru/agentic-devops
#                              with Pull requests: Read and write. Ideally the
#                              agent PR writer App ticket 05 needs; the Job mints
#                              installation tokens limited to pull_requests:write
#                              on this one repository, whatever else the App holds.
#   token: token               A fine-grained personal access token, resource
#                              owner rkandru, only repository agentic-devops,
#                              permission Pull requests: Read and write (Metadata:
#                              read is implied), with an expiry you will track.
#                              Comments then appear under your own name.
#
# Uses the OpenBao root token from ~/.secrets/openbao-init.json through
# scripts/lib/openbao.sh (a 15-minute child token, revoked on exit).
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source-path=SCRIPTDIR source=lib/openbao.sh
. "${SCRIPT_DIR}/lib/openbao.sh"

REPO="${AGENT_SMOKE_REPO:-rkandru/agentic-devops}"
kind="${1:-}"

case "${kind}" in
  app)
    APP_ID="${2:?usage: $0 app <app-id> <private-key.pem>}"
    KEY_FILE="${3:?usage: $0 app <app-id> <private-key.pem>}"
    [[ "${APP_ID}" =~ ^[0-9]+$ ]] || die "app id must be a number: ${APP_ID}"
    require_private_file "${KEY_FILE}"
    grep -q 'PRIVATE KEY-----' "${KEY_FILE}" || die "${KEY_FILE} is not a PEM private key"
    PAYLOAD="$(jq -cRs --arg id "${APP_ID}" '{appId: $id, privateKey: .}' < "${KEY_FILE}" | base64 | tr -d '\n')"
    ;;
  token)
    read -r -s -p "Fine-grained PAT (Pull requests: write on ${REPO}; input hidden): " GH_TOKEN
    echo
    [ -n "${GH_TOKEN}" ] || die "empty token"
    # Check it before storing. The token goes to curl as a config file on
    # stdin, never as an argument.
    code="$(printf 'header = "Authorization: Bearer %s"\n' "${GH_TOKEN}" \
      | curl -s -o /dev/null -w '%{http_code}' -K - "https://api.github.com/repos/${REPO}/pulls?per_page=1")"
    [ "${code}" = 200 ] || die "GitHub answered ${code} listing ${REPO} pull requests with this token"
    echo "token can read ${REPO} pull requests"
    PAYLOAD="$(printf '%s' "${GH_TOKEN}" | jq -cRs '{token: .}' | base64 | tr -d '\n')"
    unset GH_TOKEN
    ;;
  *)
    die "usage: $0 app <app-id> <private-key.pem> | $0 token"
    ;;
esac

read_root_token ROOT_TOKEN
{
  admin_prelude
  cat <<'SCRIPT'
printf '%s' "$PAYLOAD" | base64 -d | bao kv put -mount=secret platform/agent-smoke/github - >/dev/null
unset PAYLOAD
echo "wrote secret/platform/agent-smoke/github"
SCRIPT
} | bao_in_pod ROOT_TOKEN PAYLOAD
unset ROOT_TOKEN PAYLOAD

if kubectl -n kagent get externalsecret agent-smoke-github >/dev/null 2>&1; then
  kubectl -n kagent annotate externalsecret agent-smoke-github force-sync="$(date +%s)" --overwrite >/dev/null
  echo "asked ESO to refresh kagent/agent-smoke-github; check: kubectl -n kagent get externalsecret agent-smoke-github"
fi
