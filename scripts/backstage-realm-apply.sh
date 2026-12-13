#!/usr/bin/env bash
# Applies deploy/keycloak/realm-platform.yaml from THIS checkout to the running
# Keycloak once, with the same keycloak-config-cli image, settings and
# Secrets as the keycloak-config Application's Sync-hook Job
# (deploy/keycloak/config-cli-job.yaml).
#
#   scripts/backstage-realm-apply.sh
#
# Why it exists: the keycloak-config Application syncs from talos-homelab
# main, so a realm change on a branch (here: the `backstage` client, its
# service account and the devops/team-* groups) does not reach Keycloak until
# that branch is merged. The realm file stays the source of truth; this only
# runs it early. Once the branch is merged, the Application's own hook applies
# the identical file and this script is no longer needed.
#
# Caveat: keycloak-config-cli remembers what it created (remote state). If the
# keycloak-config Application syncs from main BEFORE the branch is merged, its
# realm file lacks the backstage client and groups and config-cli deletes
# them: Backstage login then fails until this script is run again.
#
# The Job carries label app=keycloak-realm-config so the existing Cilium
# policies (keycloak namespace) let it reach Keycloak and nothing else. The
# admin password and client secrets stay in their Secrets; this script never
# reads them.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
NS=keycloak
NAME=backstage-realm-apply
REALM="${ROOT}/deploy/keycloak/realm-platform.yaml"

kubectl -n "${NS}" get secret keycloak-realm-secrets -o json \
  | jq -e '.data.BACKSTAGE_CLIENT_SECRET' >/dev/null \
  || { echo "keycloak-realm-secrets has no BACKSTAGE_CLIENT_SECRET: run scripts/backstage-secrets.sh first" >&2; exit 1; }

# Image and env copied from the Application's Job so both apply identically.
IMAGE="$(sed -n 's/^ *image: *\(adorsys\/keycloak-config-cli:[^ ]*\).*/\1/p' "${ROOT}/deploy/keycloak/config-cli-job.yaml")"
[ -n "${IMAGE}" ] || { echo "no config-cli image in config-cli-job.yaml" >&2; exit 1; }

cleanup() {
  kubectl -n "${NS}" delete job "${NAME}" --ignore-not-found --wait=false >/dev/null
  kubectl -n "${NS}" delete configmap "${NAME}" --ignore-not-found >/dev/null
}
trap cleanup EXIT
cleanup
kubectl -n "${NS}" create configmap "${NAME}" --from-file=realm-platform.yaml="${REALM}" >/dev/null

kubectl apply -f - >/dev/null <<EOF
apiVersion: batch/v1
kind: Job
metadata:
  name: ${NAME}
  namespace: ${NS}
spec:
  backoffLimit: 2
  activeDeadlineSeconds: 300
  template:
    metadata:
      labels:
        app: keycloak-realm-config
    spec:
      restartPolicy: Never
      automountServiceAccountToken: false
      securityContext:
        runAsNonRoot: true
        runAsUser: 1000
        seccompProfile: {type: RuntimeDefault}
      containers:
        - name: config-cli
          image: ${IMAGE}
          securityContext:
            allowPrivilegeEscalation: false
            capabilities: {drop: [ALL]}
          env:
            - {name: KEYCLOAK_URL, value: "http://keycloak-keycloakx-http.keycloak.svc.cluster.local/"}
            - name: KEYCLOAK_USER
              valueFrom: {secretKeyRef: {name: keycloak-admin, key: username}}
            - name: KEYCLOAK_PASSWORD
              valueFrom: {secretKeyRef: {name: keycloak-admin, key: password}}
            - {name: KEYCLOAK_SSLVERIFY, value: "false"}
            - {name: KEYCLOAK_AVAILABILITYCHECK_ENABLED, value: "true"}
            - {name: KEYCLOAK_AVAILABILITYCHECK_TIMEOUT, value: "120s"}
            - {name: IMPORT_FILES_LOCATIONS, value: /config/realm-platform.yaml}
            - {name: IMPORT_VARSUBSTITUTION_ENABLED, value: "true"}
            - {name: IMPORT_MANAGED_GROUP, value: "full"}
          envFrom:
            - secretRef: {name: keycloak-realm-secrets}
          volumeMounts:
            - {name: realm, mountPath: /config}
          resources:
            requests: {cpu: 50m, memory: 256Mi}
            limits: {memory: 512Mi}
      volumes:
        - name: realm
          configMap: {name: ${NAME}}
EOF

if kubectl -n "${NS}" wait --for=condition=complete "job/${NAME}" --timeout=300s >/dev/null 2>&1; then
  kubectl -n "${NS}" logs "job/${NAME}" --tail=200 | grep -E 'keycloak-config-cli ran in|ERROR' | tail -5
  echo "realm applied from ${REALM#"${ROOT}"/}"
else
  kubectl -n "${NS}" logs "job/${NAME}" --tail=200 | grep -E 'ERROR|Exception' | tail -10 >&2
  echo "realm apply FAILED" >&2
  exit 1
fi
