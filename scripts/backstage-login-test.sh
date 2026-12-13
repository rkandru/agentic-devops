#!/usr/bin/env bash
# Drives Backstage's real browser login (OIDC authorization code flow through
# Keycloak) headlessly with curl, and checks who gets in:
#   - an anonymous request to the API is refused (401)
#   - backstage-dev (in a Keycloak group, so in the catalog) signs in and can
#     read the catalog with the Backstage token it gets
#   - backstage-outsider (in Keycloak, in no group, so not in the catalog)
#     authenticates at Keycloak but Backstage refuses to sign them in
#   - a forged/garbage token is refused (401)
#
#   scripts/backstage-login-test.sh
#
# Needs the two port-forwards from docs/runbooks/backstage.md (Keycloak on
# 8081, the platform Gateway on 7007) and scripts/backstage-test-users.sh.
# Passwords are read from ~/.secrets/backstage-test-users.json and sent to
# curl on stdin; tokens stay in variables. Nothing secret is printed.
set -euo pipefail

BS="${BACKSTAGE_URL:-http://backstage.localhost:7007}"
USERS="${HOME}/.secrets/backstage-test-users.json"
WORK="$(mktemp -d)"; chmod 700 "${WORK}"; trap 'rm -rf "${WORK}"' EXIT
fail=0
pass() { echo "PASS: $*"; }
bad() { echo "FAIL: $*"; fail=1; }

# login USER -> sets LOGIN_BODY_FILE (the handler/frame response) and prints
# the final HTTP code of the Backstage callback.
login() {
  local user="$1" jar="${WORK}/$1.jar" page="${WORK}/$1.page" pw action
  rm -f "${jar}"
  # 1. Backstage start -> 302 to Keycloak (sets the nonce cookie).
  local kc_url
  kc_url="$(curl -s -o /dev/null -c "${jar}" -b "${jar}" -w '%{redirect_url}' \
    "${BS}/api/auth/oidc/start?scope=openid%20profile%20email&env=production")"
  # 2. Keycloak login page.
  curl -s -c "${jar}" -b "${jar}" -o "${page}" "${kc_url}"
  action="$(grep -o 'action="[^"]*"' "${page}" | head -1 | sed 's/^action="//;s/"$//;s/&amp;/\&/g')"
  pw="$(jq -r --arg u "${user}" '.[$u]' "${USERS}")"
  # 3. Submit credentials -> 302 back to Backstage's handler with ?code.
  local cb
  cb="$(printf 'data-urlencode = "password=%s"\n' "${pw}" | curl -s -o /dev/null -c "${jar}" -b "${jar}" \
    -K - --data-urlencode "username=${user}" -d credentialId= -w '%{redirect_url}' "${action}")"
  unset pw
  # 4. Backstage handler exchanges the code and signs the user in (or not).
  LOGIN_BODY_FILE="${WORK}/${user}.frame"
  curl -s -c "${jar}" -b "${jar}" -o "${LOGIN_BODY_FILE}" -w '%{http_code}' "${cb}"
}
# Backstage identity token from the handler page (never printed).
token_from_frame() {
  grep -o '"token":"[^"]*"' "$1" | head -1 | sed 's/"token":"//;s/"$//' || true
}

echo "--- anonymous"
code="$(curl -s -o "${WORK}/anon" -w '%{http_code}' "${BS}/api/catalog/entities")"
[ "${code}" = 401 ] && pass "anonymous GET /api/catalog/entities -> 401 $(jq -c .error.message "${WORK}/anon")" || bad "anonymous -> ${code}"
code="$(curl -s -o /dev/null -w '%{http_code}' -H 'Authorization: Bearer not-a-token' "${BS}/api/catalog/entities")"
[ "${code}" = 401 ] && pass "garbage bearer token -> 401" || bad "garbage token -> ${code}"
code="$(curl -s -o /dev/null -w '%{http_code}' "${BS}/api/auth/guest/refresh?env=production")"
[ "${code}" = 404 ] && pass "guest provider absent: /api/auth/guest/refresh -> 404" || bad "guest provider -> ${code}"

echo "--- backstage-dev (Keycloak user in team-demo)"
code="$(login backstage-dev)"
TOKEN="$(token_from_frame "${LOGIN_BODY_FILE}")"
if [ -n "${TOKEN}" ]; then
  ent="$(jq -r '.backstageIdentity.identity.userEntityRef // empty' <(grep -o '{"type":"authorization_response".*}' "${LOGIN_BODY_FILE}" | head -1 | sed 's/\\"/"/g') 2>/dev/null || true)"
  pass "signed in (callback HTTP ${code})${ent:+ as ${ent}}"
  code="$(printf 'header = "Authorization: Bearer %s"\n' "${TOKEN}" | curl -s -K - -o "${WORK}/ents" -w '%{http_code}' \
    "${BS}/api/catalog/entities/by-query?limit=50&fields=kind,metadata.name")"
  [ "${code}" = 200 ] && pass "GET /api/catalog/entities/by-query with the token -> 200: $(jq -c '[.items[] | .kind + ":" + .metadata.name]' "${WORK}/ents")" || bad "catalog with token -> ${code}"
  code="$(printf 'header = "Authorization: Bearer %s"\n' "${TOKEN}" | curl -s -K - -o "${WORK}/loc" -w '%{http_code}' \
    -H 'Content-Type: application/json' -d '{"type":"url","target":"https://github.com/backstage/backstage/blob/master/catalog-info.yaml"}' "${BS}/api/catalog/locations")"
  [ "${code}" = 403 ] && pass "non-admin registering a location -> 403 (permission policy)" || bad "register location -> ${code}"
  code="$(printf 'header = "Authorization: Bearer %s"\n' "${TOKEN}" | curl -s -K - -o /dev/null -w '%{http_code}' -X POST "${BS}/api/argocd/sync")"
  [ "${code}" = 405 ] && pass "POST /api/argocd/sync -> 405 (Argo CD backend is GET-only)" || bad "argocd POST -> ${code}"
else
  bad "backstage-dev was not signed in (callback HTTP ${code}): $(grep -o 'Failed[^"<]*\|error[^"<]*' "${LOGIN_BODY_FILE}" | head -1)"
fi
unset TOKEN

echo "--- backstage-outsider (Keycloak user in no group: not in the catalog)"
code="$(login backstage-outsider)"
TOKEN="$(token_from_frame "${LOGIN_BODY_FILE}")"
if [ -z "${TOKEN}" ]; then
  msg="$(grep -o '"message":"[^"]*"' "${LOGIN_BODY_FILE}" | head -1 | sed 's/\\\\/\\/g')"
  pass "refused (callback HTTP ${code}): ${msg}"
else
  bad "backstage-outsider got a Backstage token"
fi
unset TOKEN

[ "${fail}" = 0 ] && echo "ALL PASSED" || { echo "SOME CHECKS FAILED"; exit 1; }
