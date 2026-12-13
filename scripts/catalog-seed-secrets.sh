#!/usr/bin/env bash
# Put the Catalog's MCP credentials where the agent-catalog chart reads them:
# OpenBao KV v2 mount `secret`, at each catalog/mcp/<server>.yaml
# spec.credential.secretPath, property `value` = the whole header value.
# External Secrets Operator (ClusterSecretStore platform-secrets) then
# materialises Secret <server>-credential in kagent for the RemoteMCPServer.
#
#   scripts/catalog-seed-secrets.sh            copy into OpenBao (needs ticket 06)
#   scripts/catalog-seed-secrets.sh --interim  before OpenBao/ESO exist: create
#                                              Secret <server>-credential in
#                                              kagent directly, labelled interim
#
# The first form also deletes an interim Secret once OpenBao holds the value,
# so ESO creates and owns its own. Re-running either form is safe.
#
# SECRETS: values are piped from the source Secret to their destination and
# never printed, written to disk or passed as a process argument (see
# scripts/lib/openbao.sh, bao_in_pod).
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

# Where each Catalog MCP credential comes from today:
#   <server> <source namespace> <source Secret> <key> <header value prefix>
SOURCES=(
  "grafana-mcp agentic grafana-mcp-token MCP_SERVER_TOKEN Bearer"
)

mode="${1:-openbao}"
case "${mode}" in openbao|--interim) ;; *) echo "usage: $0 [--interim]" >&2; exit 2 ;; esac

secret_path() { # <server> -> spec.credential.secretPath from the Catalog
  awk '/^  credential:/{c=1;next} c&&/^    secretPath:/{print $2;exit} c&&/^  [a-z]/{exit}' \
    "${here}/catalog/mcp/$1.yaml"
}

for line in "${SOURCES[@]}"; do
  read -r server ns src key prefix <<<"${line}"
  path="$(secret_path "${server}")"
  [[ -n "${path}" ]] || { echo "catalog/mcp/${server}.yaml has no credential.secretPath" >&2; exit 1; }
  kubectl -n "${ns}" get secret "${src}" -o "jsonpath={.data.${key}}" | grep -q . \
    || { echo "${ns}/${src} has no key ${key}" >&2; exit 1; }

  if [[ "${mode}" == "--interim" ]]; then
    # Build the Secret manifest in a pipe: the value goes base64 -> base64.
    kubectl -n "${ns}" get secret "${src}" -o "jsonpath={.data.${key}}" \
      | python3 -c '
import base64, json, sys
server, prefix = sys.argv[1], sys.argv[2]
token = base64.b64decode(sys.stdin.read()).decode()
value = (prefix + " " + token) if prefix else token
print(json.dumps({"apiVersion": "v1", "kind": "Secret",
  "metadata": {"name": server + "-credential", "namespace": "kagent",
    "labels": {"platform.agentic/interim": "true", "app.kubernetes.io/part-of": "agent-catalog"}},
  "type": "Opaque", "data": {"value": base64.b64encode(value.encode()).decode()}}))
' "${server}" "${prefix}" | kubectl apply -f - >/dev/null
    echo "${server}: interim Secret kagent/${server}-credential written from ${ns}/${src}"
    continue
  fi

  # shellcheck source=/dev/null
  source "${here}/scripts/lib/openbao.sh" 2>/dev/null \
    || { echo "scripts/lib/openbao.sh missing: OpenBao (ticket 06) is not set up; use --interim" >&2; exit 1; }
  read_root_token ROOT_TOKEN
  VALUE="$(kubectl -n "${ns}" get secret "${src}" -o "jsonpath={.data.${key}}" | base64 -d)"
  [[ -n "${prefix}" ]] && VALUE="${prefix} ${VALUE}"
  SECRET_PATH="${path}"
  {
    admin_prelude
    cat <<'SCRIPT'
printf '%s' "$VALUE" | bao kv put -mount=secret "$SECRET_PATH" value=- >/dev/null
unset VALUE
echo "wrote secret/$SECRET_PATH (property value)"
SCRIPT
  } | bao_in_pod ROOT_TOKEN VALUE SECRET_PATH
  unset ROOT_TOKEN VALUE

  if kubectl -n kagent get secret "${server}-credential" -l platform.agentic/interim=true -o name 2>/dev/null | grep -q .; then
    kubectl -n kagent delete secret "${server}-credential" >/dev/null
    echo "${server}: deleted the interim Secret; ESO now creates kagent/${server}-credential"
  fi
done
