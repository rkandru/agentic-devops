#!/usr/bin/env bash
# Tests Backstage's Cilium policies from the outside in:
#   1. A debug pod WITH the Backstage pods' labels (so the same policies apply)
#      in namespace backstage: the allowed destinations answer; everything
#      else times out.
#   2. A debug pod in namespace default: cannot reach Backstage or its
#      Postgres (ingress is only from the Gateway proxy / Backstage).
# Deletes its pods afterwards. Exit 1 on any unexpected result.
#
#   scripts/backstage-netpol-test.sh
set -euo pipefail

IMG="curlimages/curl:8.11.1"
NS=backstage
fail=0

run_pod() {  # run_pod NAMESPACE NAME LABELS
  kubectl -n "$1" delete pod "$2" --ignore-not-found --wait=true >/dev/null
  kubectl -n "$1" run "$2" --image="${IMG}" --restart=Never --labels="$3" \
    --overrides='{"spec":{"automountServiceAccountToken":false,"securityContext":{"runAsNonRoot":true,"runAsUser":100,"seccompProfile":{"type":"RuntimeDefault"}},"containers":[{"name":"'"$2"'","image":"'"${IMG}"'","command":["sleep","600"],"securityContext":{"allowPrivilegeEscalation":false,"readOnlyRootFilesystem":true,"capabilities":{"drop":["ALL"]}}}]}}' >/dev/null
  kubectl -n "$1" wait --for=condition=Ready "pod/$2" --timeout=90s >/dev/null
}
# probe NS POD EXPECT DESCRIPTION URL  (EXPECT: open | blocked)
probe() {
  local ns="$1" pod="$2" expect="$3" desc="$4" url="$5" out rc
  out="$(kubectl -n "${ns}" exec "${pod}" -- curl -sk -o /dev/null -w '%{http_code}' --connect-timeout 4 --max-time 6 "${url}" 2>&1)" && rc=0 || rc=$?
  # curl exit 28 = timeout (dropped by policy); 7 = refused; 52 = empty reply
  # (a TCP connection was made, e.g. to Postgres with an HTTP request).
  local reached=no
  case "${rc}" in 0|52|56|35) reached=yes ;; esac
  if { [ "${expect}" = open ] && [ "${reached}" = yes ]; } || { [ "${expect}" = blocked ] && [ "${reached}" = no ]; }; then
    echo "PASS: ${desc}: ${expect} (curl exit ${rc}, http ${out:0:3})"
  else
    echo "FAIL: ${desc}: expected ${expect}, got curl exit ${rc} (${out:0:60})"; fail=1
  fi
}

echo "--- from a pod with Backstage's labels (namespace ${NS})"
run_pod "${NS}" netpol-probe "app.kubernetes.io/name=backstage,app.kubernetes.io/component=backend"
P=netpol-probe
probe "${NS}" $P open    "Keycloak (in-cluster)"          http://keycloak-keycloakx-http.keycloak.svc.cluster.local/realms/platform/.well-known/openid-configuration
probe "${NS}" $P open    "Backstage Postgres"             http://backstage-postgres.backstage.svc.cluster.local:5432/
probe "${NS}" $P open    "Argo CD API server"             https://argocd-server.argocd.svc.cluster.local/healthz
probe "${NS}" $P open    "api.github.com"                 https://api.github.com/zen
probe "${NS}" $P open    "github.com"                     https://github.com/
probe "${NS}" $P blocked "example.com (other FQDN)"       https://example.com/
probe "${NS}" $P blocked "raw.githubusercontent.com"      https://raw.githubusercontent.com/
probe "${NS}" $P blocked "1.1.1.1 by IP"                  https://1.1.1.1/
probe "${NS}" $P blocked "Kubernetes API server"          https://kubernetes.default.svc.cluster.local/version
probe "${NS}" $P blocked "OpenBao"                        https://openbao.openbao.svc.cluster.local:8200/v1/sys/health
probe "${NS}" $P blocked "shared Postgres (agentic)"      http://postgres.agentic.svc.cluster.local:5432/
probe "${NS}" $P blocked "kagent controller"              http://kagent-controller.kagent.svc.cluster.local:8083/health
probe "${NS}" $P blocked "Argo CD repo server"            http://argocd-repo-server.argocd.svc.cluster.local:8081/
probe "${NS}" $P blocked "Keycloak management port 9000"  http://keycloak-keycloakx-http.keycloak.svc.cluster.local:9000/
kubectl -n "${NS}" delete pod $P --wait=false >/dev/null

echo "--- from a pod in namespace default"
run_pod default netpol-probe-outside "app=netpol-probe-outside"
P=netpol-probe-outside
probe default $P blocked "Backstage Service (not via the Gateway)" http://backstage.backstage.svc.cluster.local:7007/.backstage/health/v1/readiness
probe default $P blocked "Backstage Postgres"                      http://backstage-postgres.backstage.svc.cluster.local:5432/
probe default $P open    "api.github.com (control: default has no policy)" https://api.github.com/zen
kubectl -n default delete pod $P --wait=false >/dev/null

[ "${fail}" = 0 ] && echo "ALL PASSED" || { echo "SOME CHECKS FAILED"; exit 1; }
