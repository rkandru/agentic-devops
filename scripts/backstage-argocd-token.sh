#!/usr/bin/env bash
# Mints an API token for the read-only Argo CD account `backstage` and stores
# it straight into OpenBao secret/platform/backstage/argocd (property
# `token`), then restarts Backstage so its Argo CD plugin uses it. Nothing
# secret is printed.
#
#   scripts/backstage-argocd-token.sh
#
# Run AFTER talos-homelab's argocd/values.yaml has `accounts.backstage:
# apiKey` and the `role:backstage-readonly` RBAC (talos-homelab PR "Read-only
# Argo CD account for Backstage"), and Argo CD has synced it.
#
# Logs in to the Argo CD API as admin (password from Secret
# argocd/argocd-initial-admin-secret, held in a variable only) through a
# temporary port-forward, mints a token for `backstage` with a 90-day expiry,
# and checks the token is read-only before storing it: it must list the
# agents project's Applications, and get 403 on an Application outside
# `agents` and on a sync. Rotate by re-running (old tokens stay valid until
# they expire; revoke them in Argo CD: Settings > Accounts > backstage).
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source-path=SCRIPTDIR source=lib/openbao.sh
. "${SCRIPT_DIR}/lib/openbao.sh"

PORT="${ARGOCD_LOCAL_PORT:-18443}"
EXPIRES="${ARGOCD_TOKEN_EXPIRES:-90d}"
API="https://127.0.0.1:${PORT}/api/v1"

kubectl -n argocd get cm argocd-cm -o json | jq -e '.data["accounts.backstage"] == "apiKey"' >/dev/null \
  || die "argocd-cm has no accounts.backstage: merge the talos-homelab Argo CD account PR first"

kubectl -n argocd port-forward svc/argocd-server "${PORT}:443" >/dev/null 2>&1 &
PF=$!
trap 'kill "${PF}" 2>/dev/null || true' EXIT
for _ in $(seq 1 20); do curl -sk -o /dev/null "https://127.0.0.1:${PORT}/healthz" && break; sleep 0.5; done

# argo_api TOKEN METHOD PATH [JSON] -> HTTP status; body in BODY_FILE.
BODY_FILE="$(mktemp)"; chmod 600 "${BODY_FILE}"; trap 'kill "${PF}" 2>/dev/null || true; rm -f "${BODY_FILE}"' EXIT
argo_api() {
  local tok="$1" method="$2" path="$3" data="${4:-}"
  { if [ -n "${tok}" ]; then printf 'header = "Authorization: Bearer %s"\n' "${tok}"; fi
    if [ -n "${data}" ]; then printf 'data = "%s"\n' "$(printf '%s' "${data}" | sed 's/"/\\"/g')"; fi
    printf 'header = "Content-Type: application/json"\n'
  } | curl -sk -o "${BODY_FILE}" -w '%{http_code}' -X "${method}" -K - "${API}${path}"
}

ADMIN_PW="$(kubectl -n argocd get secret argocd-initial-admin-secret -o jsonpath='{.data.password}' | base64 -d)"
code="$(argo_api "" POST /session "$(jq -cn --arg p "${ADMIN_PW}" '{username:"admin",password:$p}')")"
unset ADMIN_PW
[ "${code}" = 200 ] || die "admin login failed (HTTP ${code})"
SESSION="$(jq -r .token "${BODY_FILE}")"

code="$(argo_api "${SESSION}" POST "/account/backstage/token" "{\"name\":\"backstage\",\"expiresIn\":$(( ${EXPIRES%d} * 86400 ))}")"
unset SESSION
[ "${code}" = 200 ] || die "minting the token failed (HTTP ${code}): $(jq -r '.message // empty' "${BODY_FILE}")"
TOKEN="$(jq -r .token "${BODY_FILE}")"
: > "${BODY_FILE}"

# Prove it is read-only before storing it.
code="$(argo_api "${TOKEN}" GET "/applications?projects=agents")"
[ "${code}" = 200 ] || die "token cannot list agents Applications (HTTP ${code})"
echo "PASS: list Applications in project agents -> 200 ($(jq '.items | length' "${BODY_FILE}") Applications)"
code="$(argo_api "${TOKEN}" GET "/applications/root")"
case "${code}" in 403|404) echo "PASS: get Application root (project default) -> ${code}" ;; *) die "token can read root (HTTP ${code})" ;; esac
first="$(argo_api "${TOKEN}" GET "/applications?projects=agents" >/dev/null; jq -r '.items[0].metadata.name // empty' "${BODY_FILE}")"
if [ -n "${first}" ]; then
  code="$(argo_api "${TOKEN}" POST "/applications/${first}/sync" '{}')"
  case "${code}" in 403) echo "PASS: sync ${first} -> 403" ;; *) die "token can sync ${first} (HTTP ${code})" ;; esac
fi

PAYLOAD="$(printf '%s' "${TOKEN}" | jq -cRs '{token: .}' | base64 | tr -d '\n')"
unset TOKEN
read_root_token ROOT_TOKEN
{
  admin_prelude
  cat <<'SCRIPT'
printf '%s' "$PAYLOAD" | base64 -d | bao kv put -mount=secret platform/backstage/argocd - >/dev/null
unset PAYLOAD
echo "wrote secret/platform/backstage/argocd (properties: token)"
SCRIPT
} | bao_in_pod ROOT_TOKEN PAYLOAD
unset ROOT_TOKEN PAYLOAD

if kubectl -n backstage get externalsecret backstage-argocd >/dev/null 2>&1; then
  kubectl -n backstage annotate externalsecret backstage-argocd force-sync="$(date +%s)" --overwrite >/dev/null
  for _ in $(seq 1 30); do kubectl -n backstage get secret backstage-argocd >/dev/null 2>&1 && break; sleep 2; done
  kubectl -n backstage rollout restart deployment/backstage >/dev/null
  echo "Backstage restarted; the Argo CD tab now has data."
fi
