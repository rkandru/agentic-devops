#!/usr/bin/env bash
# Makes (or renews) OpenBao's TLS certificate from a private CA, because this
# cluster has no cert-manager. Run it before the first sync of the openbao
# Application, and again to renew (the server certificate lasts 365 days).
#
#   ~/.secrets/openbao-ca/ca.key, ca.crt   the CA, made once (10 years), 0600
#   Secret    openbao/openbao-tls          tls.crt, tls.key, ca.crt (mounted by the pod)
#   ConfigMap external-secrets/openbao-ca  ca.crt (trusted by the ClusterSecretStore)
#
# The two namespaces are created here (restricted Pod Security) if Argo CD
# hasn't made them yet, so the Secret exists before the pod first starts.
# After a renewal, reload the listener without a restart (which would seal):
#   kubectl -n openbao exec openbao-0 -- sh -c 'kill -HUP $(pidof bao)'
set -euo pipefail

CA_DIR="${OPENBAO_CA_DIR:-${HOME}/.secrets/openbao-ca}"
NS=openbao
ESO_NS=external-secrets
DAYS=365

umask 077
mkdir -p "${CA_DIR}"
chmod 700 "${CA_DIR}"
TMP="$(mktemp -d)"
trap 'rm -rf "${TMP}"' EXIT

if [ ! -f "${CA_DIR}/ca.key" ]; then
  openssl ecparam -name prime256v1 -genkey -noout -out "${CA_DIR}/ca.key"
  openssl req -x509 -new -key "${CA_DIR}/ca.key" -sha256 -days 3650 \
    -subj "/O=agentic-devops homelab/CN=OpenBao private CA" \
    -addext "basicConstraints=critical,CA:TRUE,pathlen:0" \
    -addext "keyUsage=critical,keyCertSign,cRLSign" \
    -out "${CA_DIR}/ca.crt"
  echo "created CA ${CA_DIR}/ca.crt"
fi

# Every name a client uses: the Service (ESO), the per-pod names (Raft peers,
# once there are 3), and loopback (the in-pod CLI and port-forward).
cat > "${TMP}/ext.cnf" <<'EOF'
basicConstraints=critical,CA:FALSE
keyUsage=critical,digitalSignature,keyEncipherment
extendedKeyUsage=serverAuth,clientAuth
subjectAltName=@sans
[sans]
DNS.1=openbao
DNS.2=openbao.openbao
DNS.3=openbao.openbao.svc
DNS.4=openbao.openbao.svc.cluster.local
DNS.5=openbao-active.openbao.svc
DNS.6=openbao-active.openbao.svc.cluster.local
DNS.7=*.openbao-internal
DNS.8=*.openbao-internal.openbao.svc
DNS.9=*.openbao-internal.openbao.svc.cluster.local
DNS.10=localhost
IP.1=127.0.0.1
IP.2=::1
EOF

openssl ecparam -name prime256v1 -genkey -noout -out "${TMP}/tls.key"
openssl req -new -key "${TMP}/tls.key" -subj "/O=agentic-devops homelab/CN=openbao.openbao.svc" \
  -out "${TMP}/tls.csr"
openssl x509 -req -in "${TMP}/tls.csr" -CA "${CA_DIR}/ca.crt" -CAkey "${CA_DIR}/ca.key" \
  -CAcreateserial -CAserial "${CA_DIR}/ca.srl" -sha256 -days "${DAYS}" \
  -extfile "${TMP}/ext.cnf" -out "${TMP}/tls.crt" 2>/dev/null
cp "${CA_DIR}/ca.crt" "${TMP}/ca.crt"

for ns in "${NS}" "${ESO_NS}"; do
  kubectl get namespace "${ns}" >/dev/null 2>&1 || kubectl create namespace "${ns}" >/dev/null
  kubectl label namespace "${ns}" --overwrite pod-security.kubernetes.io/enforce=restricted >/dev/null
done

kubectl -n "${NS}" create secret generic openbao-tls \
  --from-file=tls.crt="${TMP}/tls.crt" --from-file=tls.key="${TMP}/tls.key" \
  --from-file=ca.crt="${TMP}/ca.crt" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
kubectl -n "${ESO_NS}" create configmap openbao-ca --from-file=ca.crt="${TMP}/ca.crt" \
  --dry-run=client -o yaml | kubectl apply -f - >/dev/null

echo "applied ${NS}/openbao-tls and ${ESO_NS}/openbao-ca"
openssl x509 -in "${TMP}/tls.crt" -noout -subject -enddate
