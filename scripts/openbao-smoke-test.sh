#!/usr/bin/env bash
# End-to-end check of OpenBao + External Secrets, with DUMMY values only
# (never put a real key through this). Checks, in order:
#   1. the demo team (userpass demo-dev) can write and read agents/demo/*
#   2. the demo team is refused (403) on agents/platform/* and platform/*
#   3. the ESO identity (Kubernetes auth, role external-secrets) can read
#      platform/* and agents/demo/*, and is refused (403) on any write
#   4. ExternalSecrets in kagent materialise Secrets from platform/ and from
#      agents/demo/ through ClusterSecretStore platform-secrets
#   5. a rotated value reaches the Secret (refreshInterval 10s)
# Then removes the test ExternalSecrets, their Secrets and the dummy KV
# entries (pass --keep to leave them). Exits non-zero on the first failure.
#
# Needs: scripts/openbao-configure.sh already run; ~/.secrets/openbao-init.json
# and ~/.secrets/openbao-users.json. Runbook: docs/runbooks/openbao.md.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source-path=SCRIPTDIR source=lib/openbao.sh
. "${SCRIPT_DIR}/lib/openbao.sh"

KEEP=false
[ "${1:-}" = "--keep" ] && KEEP=true
NS=kagent
STAMP="$(date -u +%H%M%S)"

pass() { echo "PASS: $*"; }

require_private_file "${OPENBAO_USERS_FILE}"
DEMO_PW="$(jq -er '."demo-dev"' "${OPENBAO_USERS_FILE}")"
read_root_token ROOT_TOKEN

# --- 0. DevOps (short-lived admin token) writes a dummy platform secret ------
{
  admin_prelude
  cat <<'SCRIPT'
bao kv put -mount=secret platform/smoke-test value=hello-platform >/dev/null
echo "PASS: admin wrote platform/smoke-test (dummy)"
SCRIPT
} | bao_in_pod ROOT_TOKEN
unset ROOT_TOKEN

# --- 1 + 2. The demo team ---------------------------------------------------
bao_in_pod DEMO_PW <<'SCRIPT'
set -eu
BAO_TOKEN="$(printf '%s' "$DEMO_PW" | bao write -field=token auth/userpass/login/demo-dev password=-)"
unset DEMO_PW
export BAO_TOKEN
trap 'bao token revoke -self >/dev/null 2>&1 || true' EXIT

bao kv put -mount=secret agents/demo/smoke-test value=hello >/dev/null
[ "$(bao kv get -mount=secret -field=value agents/demo/smoke-test)" = hello ]
echo "PASS: demo-dev wrote and read agents/demo/smoke-test"

expect_denied() {  # expect_denied DESCRIPTION CMD...
  d="$1"; shift
  if out="$("$@" 2>&1)"; then echo "FAIL: $d was allowed" >&2; exit 1; fi
  echo "$out" | grep -q 'Code: 403' || { echo "FAIL: $d: $out" >&2; exit 1; }
  echo "PASS: $d -> $(echo "$out" | grep -o 'Code: 403.*' | head -1) $(echo "$out" | grep -o 'permission denied' | head -1)"
}
expect_denied "demo-dev read agents/platform/smoke-test"  bao kv get -mount=secret agents/platform/smoke-test
expect_denied "demo-dev write agents/platform/smoke-test" bao kv put -mount=secret agents/platform/smoke-test value=x
expect_denied "demo-dev read platform/smoke-test"         bao kv get -mount=secret platform/smoke-test
SCRIPT
unset DEMO_PW

# --- 3. The ESO identity ----------------------------------------------------
# A 10-minute token for ESO's own ServiceAccount, audience openbao: the same
# credential ESO presents. Passed on stdin, never printed.
ESO_JWT="$(kubectl create token external-secrets -n external-secrets --audience openbao --duration 10m)"
bao_in_pod ESO_JWT <<'SCRIPT'
set -eu
BAO_TOKEN="$(printf '%s' "$ESO_JWT" | bao write -field=token auth/kubernetes/login role=external-secrets jwt=-)"
unset ESO_JWT
export BAO_TOKEN
trap 'bao token revoke -self >/dev/null 2>&1 || true' EXIT

[ "$(bao kv get -mount=secret -field=value platform/smoke-test)" = hello-platform ]
[ "$(bao kv get -mount=secret -field=value agents/demo/smoke-test)" = hello ]
echo "PASS: ESO identity read platform/smoke-test and agents/demo/smoke-test"

expect_denied() {
  d="$1"; shift
  if out="$("$@" 2>&1)"; then echo "FAIL: $d was allowed" >&2; exit 1; fi
  echo "$out" | grep -q 'Code: 403' || { echo "FAIL: $d: $out" >&2; exit 1; }
  echo "PASS: $d -> $(echo "$out" | grep -o 'Code: 403.*' | head -1) $(echo "$out" | grep -o 'permission denied' | head -1)"
}
expect_denied "ESO write platform/smoke-test"       bao kv put -mount=secret platform/smoke-test value=x
expect_denied "ESO write agents/demo/smoke-test"    bao kv put -mount=secret agents/demo/smoke-test value=x
expect_denied "ESO delete platform/smoke-test"      bao kv delete -mount=secret platform/smoke-test
SCRIPT
unset ESO_JWT

# --- 4. ExternalSecrets in kagent -------------------------------------------
cleanup() {
  if [ "${KEEP}" = false ]; then
    kubectl -n "${NS}" delete externalsecret smoke-test-platform smoke-test-demo --ignore-not-found >/dev/null
    kubectl -n "${NS}" delete secret smoke-test-platform smoke-test-demo --ignore-not-found >/dev/null
  fi
}
trap cleanup EXIT

for es in platform:platform/smoke-test demo:agents/demo/smoke-test; do
  name="smoke-test-${es%%:*}"
  key="${es#*:}"
  kubectl apply -f - >/dev/null <<EOF
apiVersion: external-secrets.io/v1
kind: ExternalSecret
metadata:
  name: ${name}
  namespace: ${NS}
  labels: {app.kubernetes.io/part-of: openbao-smoke-test}
spec:
  refreshInterval: 10s
  secretStoreRef: {kind: ClusterSecretStore, name: platform-secrets}
  target: {name: ${name}, creationPolicy: Owner}
  data:
    - secretKey: value
      remoteRef: {key: ${key}, property: value}
EOF
done
kubectl -n "${NS}" wait externalsecret smoke-test-platform smoke-test-demo \
  --for=condition=Ready --timeout=90s >/dev/null

secret_value() {
  kubectl -n "${NS}" get secret "$1" -o jsonpath='{.data.value}' | base64 -d
}
[ "$(secret_value smoke-test-platform)" = hello-platform ] || die "smoke-test-platform has the wrong value"
pass "ExternalSecret materialised Secret ${NS}/smoke-test-platform from platform/smoke-test (value=hello-platform)"
[ "$(secret_value smoke-test-demo)" = hello ] || die "smoke-test-demo has the wrong value"
pass "ExternalSecret materialised Secret ${NS}/smoke-test-demo from agents/demo/smoke-test (value=hello)"

# --- 5. Rotation --------------------------------------------------------------
NEW="hello-rotated-${STAMP}"
DEMO_PW="$(jq -er '."demo-dev"' "${OPENBAO_USERS_FILE}")"
bao_in_pod DEMO_PW NEW <<'SCRIPT'
set -eu
BAO_TOKEN="$(printf '%s' "$DEMO_PW" | bao write -field=token auth/userpass/login/demo-dev password=-)"
unset DEMO_PW
export BAO_TOKEN
bao kv put -mount=secret agents/demo/smoke-test value="$NEW" >/dev/null
bao token revoke -self >/dev/null
echo "demo-dev rotated agents/demo/smoke-test to $NEW"
SCRIPT
unset DEMO_PW
start="$(date +%s)"
until [ "$(secret_value smoke-test-demo)" = "${NEW}" ]; do
  [ $(( $(date +%s) - start )) -lt 60 ] || die "rotation did not reach the Secret within 60s"
  sleep 2
done
pass "rotation reached Secret ${NS}/smoke-test-demo in $(( $(date +%s) - start ))s (value=${NEW})"

# --- Cleanup of the dummy KV entries -------------------------------------------
if [ "${KEEP}" = false ]; then
  read_root_token ROOT_TOKEN
  {
    admin_prelude
    cat <<'SCRIPT'
bao kv metadata delete -mount=secret platform/smoke-test >/dev/null
bao kv metadata delete -mount=secret agents/demo/smoke-test >/dev/null
echo "removed the dummy KV entries"
SCRIPT
  } | bao_in_pod ROOT_TOKEN
  unset ROOT_TOKEN
fi
echo "ALL PASSED"
