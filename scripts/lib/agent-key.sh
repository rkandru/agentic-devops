# shellcheck shell=bash
# Shared by scripts/agent-key-*.sh: a team member talking to OpenBao (Vault at
# the company) over its HTTP API with the TEAM's identity, never root and
# never `kubectl exec`. Source it; it defines variables and functions only.
# Runbook: docs/runbooks/model-keys.md.
#
# SECRET HANDLING:
#   - The team password goes from ~/.secrets/openbao-users.json straight into
#     curl's request body through jq (`--data @-`); it is never a shell
#     variable, an argument or output.
#   - The OpenBao token is a shell variable only. curl gets it as a header
#     from a process substitution (`-H @<(...)`, printf is a builtin), so it
#     never appears in `ps`. It is revoked on exit.
#   - The key itself is read by the calling script and handed to jq on stdin.
#   - Nothing here runs with `set -x`.

OPENBAO_NS="${OPENBAO_NS:-openbao}"
OPENBAO_USERS_FILE="${OPENBAO_USERS_FILE:-${HOME}/.secrets/openbao-users.json}"
KEY_PROPERTY=apiKey   # what charts/kagent-agent reads (contracts.md)

die() {
  echo "ERROR: $*" >&2
  exit 1
}

# check_team_and_name TEAM NAME — the same rules `agentspec validate` applies
# to keyRef: agents/<team>/<name>, no empty, "." or ".." segments.
check_team_and_name() {
  local team="$1" name="$2" seg
  [[ "${team}" =~ ^[a-z0-9][a-z0-9-]*$ ]] || die "team must be lowercase letters, digits and -"
  [[ "${name}" =~ ^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*$ ]] || die "name must be like anthropic or models/anthropic"
  local IFS=/
  for seg in ${name}; do
    case "${seg}" in .|..) die "name may not contain . or .. segments" ;; esac
  done
}

# _bao_cleanup — revoke the token and stop the port-forward (EXIT trap).
_bao_cleanup() {
  if [ -n "${BAO_TOKEN_:-}" ] && [ "${BAO_TOKEN_OWNED:-false}" = true ]; then
    bao_api POST auth/token/revoke-self </dev/null >/dev/null 2>&1 \
      && echo "team token revoked" >&2
  fi
  unset BAO_TOKEN_
  if [ -n "${PF_PID:-}" ]; then
    kill "${PF_PID}" 2>/dev/null
    wait "${PF_PID}" 2>/dev/null
  fi
  [ -n "${CA_TMP:-}" ] && rm -f "${CA_TMP}"
  return 0
}

# bao_connect — set BAO_URL and CA_FILE.
#   BAO_ADDR set (company Vault, or your own port-forward): use it, with
#     BAO_CACERT / VAULT_CACERT if set.
#   Otherwise (homelab): port-forward svc/openbao to a free local port and use
#     the private CA from ConfigMap external-secrets/openbao-ca (public data).
bao_connect() {
  trap _bao_cleanup EXIT
  CA_FILE="${BAO_CACERT:-${VAULT_CACERT:-}}"
  if [ -n "${BAO_ADDR:-${VAULT_ADDR:-}}" ]; then
    BAO_URL="${BAO_ADDR:-${VAULT_ADDR}}"
    return 0
  fi
  if [ -z "${CA_FILE}" ]; then
    CA_TMP="$(mktemp)"
    kubectl -n external-secrets get configmap openbao-ca -o jsonpath='{.data.ca\.crt}' >"${CA_TMP}" \
      || die "cannot read ConfigMap external-secrets/openbao-ca (set BAO_ADDR and BAO_CACERT instead)"
    CA_FILE="${CA_TMP}"
  fi
  local port
  port="$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])')"
  kubectl -n "${OPENBAO_NS}" port-forward svc/openbao "${port}:8200" >/dev/null 2>&1 &
  PF_PID=$!
  BAO_URL="https://127.0.0.1:${port}"
  local i
  for i in $(seq 1 50); do
    curl -s -o /dev/null --cacert "${CA_FILE}" "${BAO_URL}/v1/sys/health" && return 0
    kill -0 "${PF_PID}" 2>/dev/null || die "kubectl port-forward to ${OPENBAO_NS}/openbao failed"
    sleep 0.2
  done
  die "OpenBao did not answer on ${BAO_URL}"
}

# bao_api METHOD PATH < BODY — one HTTP API call; prints the response body.
# Exits non-zero with the API's error list on an HTTP error.
bao_api() {
  local method="$1" path="$2" out code
  local -a ca=()
  [ -n "${CA_FILE:-}" ] && ca=(--cacert "${CA_FILE}")
  out="$(curl -sS "${ca[@]}" -X "${method}" -w '\n%{http_code}' \
    -H @<(printf 'X-Vault-Token: %s\nContent-Type: application/json\n' "${BAO_TOKEN_:-}") \
    --data-binary @- "${BAO_URL}/v1/${path}")" || return 1
  code="${out##*$'\n'}"
  out="${out%$'\n'*}"
  if [ "${code}" -ge 400 ]; then
    echo "HTTP ${code} on ${method} /v1/${path}: $(printf '%s' "${out}" | jq -c '.errors? // .' 2>/dev/null)" >&2
    return 1
  fi
  printf '%s' "${out}"
}

# bao_login_team TEAM — set BAO_TOKEN_ to a token for team TEAM.
#   BAO_TOKEN / VAULT_TOKEN already set (e.g. after `vault login -method=oidc`
#     at the company): use it as is, and don't revoke it.
#   Otherwise (homelab): log in as userpass TEAM-dev with the password from
#     OPENBAO_USERS_FILE; the token is revoked on exit.
bao_login_team() {
  local team="$1" user="$1-dev"
  if [ -n "${BAO_TOKEN:-${VAULT_TOKEN:-}}" ]; then
    BAO_TOKEN_="${BAO_TOKEN:-${VAULT_TOKEN}}"
    BAO_TOKEN_OWNED=false
    echo "using the token in BAO_TOKEN/VAULT_TOKEN" >&2
    return 0
  fi
  [ -f "${OPENBAO_USERS_FILE}" ] || die "${OPENBAO_USERS_FILE} not found (or set BAO_TOKEN after logging in yourself)"
  local mode
  mode="$(stat -f '%Lp' "${OPENBAO_USERS_FILE}" 2>/dev/null || stat -c '%a' "${OPENBAO_USERS_FILE}")"
  case "${mode}" in 600|400) ;; *) die "${OPENBAO_USERS_FILE} has mode ${mode}; run: chmod 600 ${OPENBAO_USERS_FILE}" ;; esac
  jq -e --arg u "${user}" 'has($u)' "${OPENBAO_USERS_FILE}" >/dev/null || die "no ${user} in ${OPENBAO_USERS_FILE}"
  BAO_TOKEN_="$(jq --arg u "${user}" '{password: .[$u]}' "${OPENBAO_USERS_FILE}" \
    | bao_api POST "auth/userpass/login/${user}" | jq -er '.auth.client_token')" \
    || die "login as ${user} failed"
  BAO_TOKEN_OWNED=true
  echo "logged in as ${user} (policy team-${team})" >&2
}
