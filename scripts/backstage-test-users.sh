#!/usr/bin/env bash
# Test users for Backstage's login checks, in Keycloak realm `platform`:
#   backstage-dev       member of team-demo -> ingested by the org provider, may sign in
#   backstage-outsider  in no group         -> not ingested, must be REFUSED
#
#   scripts/backstage-test-users.sh           # create (idempotent; keeps existing passwords)
#   scripts/backstage-test-users.sh --delete  # remove both users and the password file
#
# Passwords are generated here and written only to
# ~/.secrets/backstage-test-users.json (mode 600). These are test fixtures,
# made through the admin API on purpose: they are not platform config, so
# they are not in deploy/keycloak/realm-platform.yaml (keycloak-config-cli
# leaves users it did not create alone).
#
# Needs: kubectl -n keycloak port-forward svc/keycloak-keycloakx-http 8081:80
# The admin password is read from Secret keycloak/keycloak-admin into a
# variable and sent to curl on stdin; nothing secret is printed.
set -euo pipefail

KC="${KEYCLOAK_URL:-http://localhost:8081}"
REALM=platform
FILE="${HOME}/.secrets/backstage-test-users.json"

ADMIN_USER="$(kubectl -n keycloak get secret keycloak-admin -o jsonpath='{.data.username}' | base64 -d)"
ADMIN_PW="$(kubectl -n keycloak get secret keycloak-admin -o jsonpath='{.data.password}' | base64 -d)"
TOKEN="$(printf 'data-urlencode = "password=%s"\n' "${ADMIN_PW}" \
  | curl -sf -K - -d grant_type=password -d client_id=admin-cli --data-urlencode "username=${ADMIN_USER}" \
      "${KC}/realms/master/protocol/openid-connect/token" | jq -r .access_token)"
unset ADMIN_PW
[ -n "${TOKEN}" ] || { echo "admin login failed (is the port-forward on 8081 up?)" >&2; exit 1; }

kc() {  # kc METHOD PATH [JSON]  -> body on stdout
  { printf 'header = "Authorization: Bearer %s"\n' "${TOKEN}"
    printf 'header = "Content-Type: application/json"\n'
    if [ -n "${3:-}" ]; then printf 'data = "%s"\n' "$(printf '%s' "$3" | sed 's/"/\\"/g')"; fi
  } | curl -sf -K - -X "$1" "${KC}/admin/realms/${REALM}$2"
}
user_id() { kc GET "/users?exact=true&username=$1" | jq -r '.[0].id // empty'; }

if [ "${1:-}" = "--delete" ]; then
  for u in backstage-dev backstage-outsider; do
    id="$(user_id "$u")"; [ -n "$id" ] && kc DELETE "/users/${id}" >/dev/null && echo "deleted $u"
  done
  rm -f "${FILE}"
  exit 0
fi

umask 077
mkdir -p "$(dirname "${FILE}")"
[ -f "${FILE}" ] || echo '{}' > "${FILE}"
chmod 600 "${FILE}"

for spec in "backstage-dev:team-demo:Dana:Developer" "backstage-outsider::Oscar:Outsider"; do
  IFS=: read -r u group first last <<<"${spec}"
  pw="$(jq -r --arg u "$u" '.[$u] // empty' "${FILE}")"
  if [ -z "${pw}" ]; then
    pw="$(openssl rand -base64 24 | tr -d '\n/+=' | cut -c1-24)"
    jq --arg u "$u" --arg p "${pw}" '.[$u] = $p' "${FILE}" > "${FILE}.tmp" && mv "${FILE}.tmp" "${FILE}"
  fi
  id="$(user_id "$u")"
  if [ -z "${id}" ]; then
    kc POST /users "$(jq -cn --arg u "$u" --arg f "${first}" --arg l "${last}" \
      '{username:$u, enabled:true, email:($u+"@platform.local"), emailVerified:true, firstName:$f, lastName:$l}')" >/dev/null
    id="$(user_id "$u")"
    echo "created $u"
  else
    echo "exists  $u"
  fi
  kc PUT "/users/${id}/reset-password" "$(jq -cn --arg p "${pw}" '{type:"password", value:$p, temporary:false}')" >/dev/null
  if [ -n "${group}" ]; then
    gid="$(kc GET "/groups?search=${group}&exact=true" | jq -r --arg g "${group}" '.[] | select(.name==$g) | .id')"
    kc PUT "/users/${id}/groups/${gid}" >/dev/null
    echo "        $u in group ${group}"
  fi
done
unset pw TOKEN
echo "passwords: ${FILE} (mode 600)"
