#!/usr/bin/env bash
# Configures OpenBao for Agent Onboarding. Idempotent: re-run it after
# registering a team in catalog/teams.yaml or editing a policy.
#
#   - KV v2 secrets engine at `secret/`
#   - Kubernetes auth at `auth/kubernetes`, role `external-secrets` bound to the
#     ESO ServiceAccount (external-secrets/external-secrets, audience
#     `openbao`), policy `platform-read` (read-only)
#   - policies from deploy/openbao/policies/: platform-read, snapshot, and
#     team-<team> for each team (agents/<team>/* only)
#   - userpass at `auth/userpass`, one login `<team>-dev` per team with policy
#     team-<team>. Passwords are generated on first run into
#     OPENBAO_USERS_FILE (~/.secrets/openbao-users.json, chmod 600) and never
#     printed. Homelab stand-in for Keycloak/SSO login (see the runbook).
#
# It uses the root token from OPENBAO_INIT_FILE only to mint a 15-minute child
# token, and revokes that on exit. Teams come from catalog/teams.yaml when it
# exists, else `platform demo`.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
# shellcheck source-path=SCRIPTDIR source=lib/openbao.sh
. "${SCRIPT_DIR}/lib/openbao.sh"

POLICY_DIR="${REPO_ROOT}/deploy/openbao/policies"
TEAMS_FILE="${REPO_ROOT}/catalog/teams.yaml"

# Team names: the keys under `teams:` in catalog/teams.yaml (contracts.md
# format, one team per line). No yq dependency; names are validated below.
if [ -f "${TEAMS_FILE}" ]; then
  teams="$(awk '/^teams:/{t=1;next} t&&/^[^ #]/{t=0} t&&/^  [a-z0-9][a-z0-9-]*:/{sub(/^  /,"");sub(/:.*/,"");print}' "${TEAMS_FILE}")"
else
  teams="platform demo"
fi
for t in ${teams}; do
  [[ "${t}" =~ ^[a-z0-9][a-z0-9-]{0,30}$ ]] || die "bad team name '${t}' in ${TEAMS_FILE}"
done
[ -n "${teams}" ] || die "no teams found"
echo "teams: $(echo ${teams})"

# Team login passwords: generated once, kept in OPENBAO_USERS_FILE.
umask 077
if [ ! -f "${OPENBAO_USERS_FILE}" ]; then
  echo '{}' > "${OPENBAO_USERS_FILE}"
fi
require_private_file "${OPENBAO_USERS_FILE}"
for t in ${teams}; do
  if ! jq -e --arg u "${t}-dev" 'has($u)' "${OPENBAO_USERS_FILE}" >/dev/null; then
    pw="$(openssl rand -base64 24 | tr -d '/+=' | cut -c1-24)"
    jq --arg u "${t}-dev" --arg p "${pw}" '. + {($u): $p}' "${OPENBAO_USERS_FILE}" \
      > "${OPENBAO_USERS_FILE}.new"
    mv "${OPENBAO_USERS_FILE}.new" "${OPENBAO_USERS_FILE}"
    unset pw
    echo "generated a password for ${t}-dev in ${OPENBAO_USERS_FILE}"
  fi
done

read_root_token ROOT_TOKEN

# Build the in-pod script: the admin prelude, then the configuration, with
# policies embedded as here-documents (they are not secret). Team passwords
# are passed as variables PW_<team> through bao_in_pod's stdin channel.
pw_vars=()
for t in ${teams}; do
  v="PW_${t//-/_}"
  printf -v "${v}" '%s' "$(jq -er --arg u "${t}-dev" '.[$u]' "${OPENBAO_USERS_FILE}")"
  pw_vars+=("${v}")
done

{
  admin_prelude
  cat <<'SCRIPT'
enabled() { bao "$1" list -format=json | grep -q "\"$2/\""; }

enabled secrets secret || bao secrets enable -path=secret -version=2 kv
enabled auth kubernetes || bao auth enable kubernetes
enabled auth userpass || bao auth enable userpass

# OpenBao runs in-cluster: it reviews tokens with its own ServiceAccount
# (bound to system:auth-delegator by the chart) and the in-pod CA.
bao write auth/kubernetes/config kubernetes_host=https://kubernetes.default.svc:443 >/dev/null
echo "kv-v2 at secret/, auth methods kubernetes/ and userpass/ enabled"
SCRIPT

  for f in platform-read snapshot; do
    printf "bao policy write %s - >/dev/null <<'HCL'\n" "${f}"
    cat "${POLICY_DIR}/${f}.hcl"
    printf 'HCL\necho "policy %s written"\n' "${f}"
  done

  cat <<'SCRIPT'
bao write auth/kubernetes/role/external-secrets \
  bound_service_account_names=external-secrets \
  bound_service_account_namespaces=external-secrets \
  audience=openbao \
  token_policies=platform-read \
  token_ttl=15m token_max_ttl=1h >/dev/null
echo "kubernetes role external-secrets -> platform-read"
SCRIPT

  for t in ${teams}; do
    printf "bao policy write team-%s - >/dev/null <<'HCL'\n" "${t}"
    sed "s/TEAM/${t}/g" "${POLICY_DIR}/team.hcl.tmpl"
    printf 'HCL\necho "policy team-%s written"\n' "${t}"
    # The password goes to bao on its own stdin, never as an argument.
    printf 'printf "%%s" "$PW_%s" | bao write auth/userpass/users/%s-dev password=- token_policies=team-%s token_ttl=1h token_max_ttl=8h >/dev/null\n' \
      "${t//-/_}" "${t}" "${t}"
    printf 'echo "userpass %s-dev -> team-%s"\n' "${t}" "${t}"
  done

  cat <<'SCRIPT'
echo "audit devices:"
bao audit list -format=json | grep -o '"[a-z0-9_-]*/": {' | sed 's/: {//;s/^/  /'
SCRIPT
} | bao_in_pod ROOT_TOKEN "${pw_vars[@]}"

unset ROOT_TOKEN "${pw_vars[@]}"
echo "OpenBao configured."
