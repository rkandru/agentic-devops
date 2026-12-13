#!/usr/bin/env bash
# Stores the registry credential the cluster uses to pull Backstage's private
# image (ghcr.io/rkandru/backstage-agents) in OpenBao, without printing it:
#
#   scripts/backstage-ghcr-pull.sh
#
# Writes secret/platform/backstage/ghcr-pull with properties `username` and
# `token`. ExternalSecret backstage/ghcr-pull turns it into the
# kubernetes.io/dockerconfigjson Secret the Backstage pods name in
# imagePullSecrets (deploy/backstage/chart/templates/externalsecrets.yaml).
#
# The token: a GitHub *classic* personal access token with ONLY the
# `read:packages` scope (GHCR does not accept fine-grained tokens), from the
# account that owns the package, with an expiry you will track. Create it at
# https://github.com/settings/tokens/new?scopes=read:packages&description=homelab-ghcr-pull
# It can read every package that account can see, and nothing else; it cannot
# push. At the company: a robot/service account token for the org registry,
# or no secret at all when nodes pull through a registry mirror.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source-path=SCRIPTDIR source=lib/openbao.sh
. "${SCRIPT_DIR}/lib/openbao.sh"

read -r -p "GitHub username that owns the package [rkandru]: " GH_USER
GH_USER="${GH_USER:-rkandru}"
read -r -s -p "Classic PAT with only read:packages (input hidden): " GH_TOKEN
echo
[ -n "${GH_TOKEN}" ] || die "empty token"

# Check it before storing: can it list the package's tags? (Credentials go
# to curl as a config file on stdin, never as an argument.)
REGISTRY_TOKEN="$(printf 'user = "%s:%s"\n' "${GH_USER}" "${GH_TOKEN}" \
  | curl -sf -K - 'https://ghcr.io/token?scope=repository:rkandru/backstage-agents:pull' | jq -r '.token // empty')" || true
[ -n "${REGISTRY_TOKEN}" ] && printf 'header = "Authorization: Bearer %s"\n' "${REGISTRY_TOKEN}" \
  | curl -sf -o /dev/null -K - https://ghcr.io/v2/rkandru/backstage-agents/tags/list \
  || die "ghcr.io refused the token (wrong user, missing read:packages, or no access to rkandru/backstage-agents)"
unset REGISTRY_TOKEN
echo "token accepted by ghcr.io for rkandru/backstage-agents:pull"

PAYLOAD="$(printf '%s' "${GH_TOKEN}" | jq -cRs --arg u "${GH_USER}" '{username: $u, token: .}' | base64 | tr -d '\n')"
unset GH_TOKEN

read_root_token ROOT_TOKEN
{
  admin_prelude
  cat <<'SCRIPT'
printf '%s' "$PAYLOAD" | base64 -d | bao kv put -mount=secret platform/backstage/ghcr-pull - >/dev/null
unset PAYLOAD
echo "wrote secret/platform/backstage/ghcr-pull (properties: username, token)"
SCRIPT
} | bao_in_pod ROOT_TOKEN PAYLOAD
unset ROOT_TOKEN PAYLOAD

if kubectl -n backstage get externalsecret ghcr-pull >/dev/null 2>&1; then
  kubectl -n backstage annotate externalsecret ghcr-pull force-sync="$(date +%s)" --overwrite >/dev/null
  echo "asked ESO to refresh backstage/ghcr-pull; pods in ImagePullBackOff retry on their own"
fi
