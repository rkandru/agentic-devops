# shellcheck shell=bash
# Shared by scripts/openbao-*.sh. Source it; it defines variables and
# functions only. Runbook: docs/runbooks/openbao.md.
#
# SECRET HANDLING (the whole point of this file):
#   - The init output (unseal keys, root token) lives only in
#     OPENBAO_INIT_FILE (chmod 600). Scripts read it into shell variables with
#     jq and never print it.
#   - Secrets reach OpenBao through `kubectl exec -i` STDIN, never as command
#     arguments, so they don't appear in `ps`, in the API server's audit log
#     (which records exec arguments) or in shell history. See bao_in_pod.
#   - Nothing here runs with `set -x`.

OPENBAO_NS="${OPENBAO_NS:-openbao}"
OPENBAO_POD="${OPENBAO_POD:-openbao-0}"
OPENBAO_INIT_FILE="${OPENBAO_INIT_FILE:-${HOME}/.secrets/openbao-init.json}"
OPENBAO_USERS_FILE="${OPENBAO_USERS_FILE:-${HOME}/.secrets/openbao-users.json}"

# die MESSAGE — print to stderr and exit 1.
die() {
  echo "ERROR: $*" >&2
  exit 1
}

# require_private_file FILE — FILE exists and only its owner can read it.
require_private_file() {
  local file="$1" mode
  [ -f "${file}" ] || die "${file} not found"
  mode="$(stat -f '%Lp' "${file}" 2>/dev/null || stat -c '%a' "${file}")"
  case "${mode}" in
    600|400) ;;
    *) die "${file} has mode ${mode}; run: chmod 600 ${file}" ;;
  esac
}

# bao_in_pod [VAR...] < SCRIPT
#
# Runs the POSIX sh SCRIPT (read from this function's stdin) inside the
# OpenBao pod, with each named local shell variable exported into it. The
# variables travel on the exec's stdin as NAME=value lines ahead of the
# script, ended by a `--` line, and are read by a tiny in-pod prelude; so a
# token or key is never a process argument on either side. Values must be a
# single line. Inside SCRIPT, give a secret to a bao command on that command's
# own stdin (`printf '%s' "$K" | bao write sys/unseal key=-`), never as an
# argument; SCRIPT's own stdin is the script text.
#
# The pod has BAO_ADDR=https://127.0.0.1:8200 and BAO_CACERT set by the chart
# values, so `bao` inside SCRIPT talks TLS to the local server.
bao_in_pod() {
  local v
  for v in "$@"; do
    case "${!v-}" in
      *$'\n'*) die "bao_in_pod: ${v} contains a newline" ;;
    esac
  done
  {
    for v in "$@"; do
      printf '%s=%s\n' "${v}" "${!v-}"
    done
    printf -- '--\n'
    cat
  } | kubectl exec -i -n "${OPENBAO_NS}" "${OPENBAO_POD}" -c openbao -- /bin/sh -c \
    'while IFS= read -r l; do [ "$l" = "--" ] && break; export "$l"; done; exec /bin/sh -s'
}

# read_root_token VAR — set VAR to the root token from OPENBAO_INIT_FILE.
read_root_token() {
  require_private_file "${OPENBAO_INIT_FILE}"
  local t
  t="$(jq -er '.root_token' "${OPENBAO_INIT_FILE}")" || die "no root_token in ${OPENBAO_INIT_FILE}"
  printf -v "$1" '%s' "${t}"
}

# admin_prelude — print the in-pod sh prelude every admin script starts
# with: trade the root token (ROOT_TOKEN, passed through bao_in_pod) for a
# short-lived child token, drop the root token from the environment, and
# revoke the child on exit. Its TTL is ADMIN_TTL (default 15m).
# Use: { admin_prelude; cat <<'EOF' ... EOF; } | bao_in_pod ROOT_TOKEN
admin_prelude() {
  cat <<'PRELUDE'
set -eu
export BAO_TOKEN="$ROOT_TOKEN"
unset ROOT_TOKEN
BAO_TOKEN="$(bao token create -policy=root -ttl="${ADMIN_TTL:-15m}" \
  -explicit-max-ttl="${ADMIN_TTL:-15m}" -display-name=script-admin -field=token)"
export BAO_TOKEN
trap 'bao token revoke -self >/dev/null 2>&1 && echo "short-lived admin token revoked" >&2' EXIT
PRELUDE
}
