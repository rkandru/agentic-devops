#!/usr/bin/env bash
# Proves what Backstage's GitHub App can and cannot do, by trying:
#   can:    list its installation's repositories (expect only agentic-devops),
#           read a file from agentic-devops, list workflows (actions)
#   cannot: create a branch ref, write a file, open a pull request,
#           read a repository it is not installed on
#
#   scripts/backstage-github-app-wizard.sh calls it right after creating the App.
#   Later:  scripts/backstage-github-app-test.sh          # reads the credentials from
#                                                          # Secret backstage/backstage-github-app
#           printf '%s\n' "$PEM" | scripts/backstage-github-app-test.sh APP_ID
#
# The private key and tokens stay in shell variables and reach curl as a
# config file on stdin; nothing secret is printed. Exit 1 if any check fails.
set -euo pipefail

OWNER="${GITHUB_OWNER:-rkandru}"
REPO="${GITHUB_REPO:-agentic-devops}"
OTHER_REPO="${GITHUB_OTHER_REPO:-talos-homelab}"
API=https://api.github.com

if [ -n "${1:-}" ]; then
  APP_ID="$1"
  PEM="$(cat)"
else
  SECRET="$(kubectl -n backstage get secret backstage-github-app -o json)"
  APP_ID="$(printf '%s' "${SECRET}" | jq -r '.data.GITHUB_APP_ID | @base64d')"
  PEM="$(printf '%s' "${SECRET}" | jq -r '.data.GITHUB_APP_PRIVATE_KEY | @base64d')"
  unset SECRET
fi

b64url() { openssl base64 -A | tr '+/' '-_' | tr -d '='; }
now="$(date +%s)"
header="$(printf '{"alg":"RS256","typ":"JWT"}' | b64url)"
payload="$(printf '{"iat":%d,"exp":%d,"iss":"%s"}' $((now - 60)) $((now + 540)) "${APP_ID}" | b64url)"
sig="$(printf '%s.%s' "${header}" "${payload}" | openssl dgst -sha256 -sign <(printf '%s\n' "${PEM}") -binary | b64url)"
JWT="${header}.${payload}.${sig}"
unset PEM

# gh_api TOKEN METHOD PATH [JSON]  -> prints "<http status>" and leaves the body in $BODY_FILE
BODY_FILE="$(mktemp)"; chmod 600 "${BODY_FILE}"; trap 'rm -f "${BODY_FILE}"' EXIT
gh_api() {
  local tok="$1" method="$2" path="$3" data="${4:-}"
  { printf 'header = "Authorization: Bearer %s"\n' "${tok}"
    printf 'header = "Accept: application/vnd.github+json"\n'
    if [ -n "${data}" ]; then printf 'data = "%s"\n' "$(printf '%s' "${data}" | sed 's/"/\\"/g')"; fi
  } | curl -s -o "${BODY_FILE}" -w '%{http_code}' -X "${method}" -K - "${API}${path}"
}
fail=0
check() {  # check DESCRIPTION EXPECTED_REGEX ACTUAL
  if [[ "$3" =~ ^($2)$ ]]; then echo "PASS: $1 -> HTTP $3"; else echo "FAIL: $1 -> HTTP $3 (expected $2): $(jq -r '.message // empty' "${BODY_FILE}" 2>/dev/null)"; fail=1; fi
}

code="$(gh_api "${JWT}" GET "/repos/${OWNER}/${REPO}/installation")"
check "App is installed on ${OWNER}/${REPO}" 200 "${code}"
INSTALLATION_ID="$(jq -r .id "${BODY_FILE}")"
echo "      permissions: $(jq -c .permissions "${BODY_FILE}"), repository_selection: $(jq -r .repository_selection "${BODY_FILE}")"
code="$(gh_api "${JWT}" POST "/app/installations/${INSTALLATION_ID}/access_tokens")"
check "mint an installation token" 201 "${code}"
TOKEN="$(jq -r .token "${BODY_FILE}")"
unset JWT
: > "${BODY_FILE}"

code="$(gh_api "${TOKEN}" GET "/installation/repositories")"
check "list installation repositories" 200 "${code}"
repos="$(jq -r '[.repositories[].full_name] | join(",")' "${BODY_FILE}")"
if [ "${repos}" = "${OWNER}/${REPO}" ]; then echo "PASS: installed on ${repos} only"; else echo "FAIL: installed on ${repos}"; fail=1; fi

code="$(gh_api "${TOKEN}" GET "/repos/${OWNER}/${REPO}/contents/README.md")"
check "read a file (contents: read)" 200 "${code}"
code="$(gh_api "${TOKEN}" GET "/repos/${OWNER}/${REPO}/actions/workflows")"
check "list workflows (actions)" 200 "${code}"
sha="$(gh_api "${TOKEN}" GET "/repos/${OWNER}/${REPO}/git/ref/heads/main" >/dev/null; jq -r '.object.sha // empty' "${BODY_FILE}")"

code="$(gh_api "${TOKEN}" POST "/repos/${OWNER}/${REPO}/git/refs" "{\"ref\":\"refs/heads/backstage-app-push-test\",\"sha\":\"${sha:-0000000000000000000000000000000000000000}\"}")"
check "cannot create a branch (push)" '403|404|422' "${code}"
code="$(gh_api "${TOKEN}" PUT "/repos/${OWNER}/${REPO}/contents/backstage-app-push-test.txt" '{"message":"must be refused","content":"dGVzdA=="}')"
check "cannot write a file" '403|404' "${code}"
code="$(gh_api "${TOKEN}" POST "/repos/${OWNER}/${REPO}/pulls" '{"title":"must be refused","head":"main","base":"main"}')"
check "cannot open a pull request" '403|404' "${code}"
code="$(gh_api "${TOKEN}" GET "/repos/${OWNER}/${OTHER_REPO}")"
check "cannot see ${OWNER}/${OTHER_REPO}" '403|404' "${code}"

# Revoke the test token.
gh_api "${TOKEN}" DELETE /installation/token >/dev/null || true
unset TOKEN
[ "${fail}" = 0 ] && echo "ALL PASSED" || { echo "SOME CHECKS FAILED"; exit 1; }
