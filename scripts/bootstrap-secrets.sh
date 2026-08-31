#!/bin/sh
# Creates the secrets the platform needs that are NOT in git. Idempotent and
# non-destructive: every secret is created only if absent, so re-running is safe
# and never rotates a credential out from under a running pod.
#
# Rotation is deliberately NOT automatic here. To rotate, delete the specific
# secret and re-run; then re-sync so postgres-bootstrap (ALTER ROLE) and
# keycloak-config-cli pick the new value up.
#
# The only credential this script cannot generate is the Anthropic API key.
# Place it at ~/.secrets/anthropic-api-key (or set ANTHROPIC_KEY_FILE). It is
# read into Kubernetes Secrets and never echoed, logged, or committed.
set -eu

ANTHROPIC_KEY_FILE="${ANTHROPIC_KEY_FILE:-$HOME/.secrets/anthropic-api-key}"

# openssl is used rather than $RANDOM: these are real credentials on a cluster
# that will hold a paid API key.
gen() { openssl rand -base64 24 | tr -d '\n/+=' | cut -c1-24; }

ensure_ns() {
  kubectl get ns "$1" >/dev/null 2>&1 || {
    kubectl create ns "$1" >/dev/null
    echo "created namespace $1"
  }
}

# has_secret NS NAME — true if it already exists
has_secret() { kubectl -n "$1" get secret "$2" >/dev/null 2>&1; }

ensure_ns agentic
ensure_ns keycloak
ensure_ns kagent

# --- 1. Per-component database passwords -----------------------------------
# Consumed by postgres-bootstrap (to CREATE/ALTER the roles) and by Keycloak and
# kagent (to log in). One secret, two keys, replicated into the namespaces that
# need it — Kubernetes Secrets are namespace-scoped and Cilium blocks
# cross-namespace secret reads, so there is no way around the duplication.
if has_secret agentic platform-db-credentials; then
  echo "platform-db-credentials (agentic) exists — leaving alone"
else
  KEYCLOAK_DB_PASSWORD=$(gen)
  KAGENT_DB_PASSWORD=$(gen)
  kubectl -n agentic create secret generic platform-db-credentials \
    --from-literal=KEYCLOAK_DB_PASSWORD="$KEYCLOAK_DB_PASSWORD" \
    --from-literal=KAGENT_DB_PASSWORD="$KAGENT_DB_PASSWORD" >/dev/null
  echo "created platform-db-credentials (agentic)"
fi

# Mirror into keycloak/ and kagent/, which reference it as `existingSecret`.
for ns in keycloak kagent; do
  if has_secret "$ns" platform-db-credentials; then
    echo "platform-db-credentials ($ns) exists — leaving alone"
  else
    kubectl -n agentic get secret platform-db-credentials -o json \
      | python3 -c "
import json,sys
s=json.load(sys.stdin)
s['metadata']={'name':'platform-db-credentials','namespace':'$ns'}
print(json.dumps(s))" \
      | kubectl apply -f - >/dev/null
    echo "mirrored platform-db-credentials into $ns"
  fi
done

# --- 2. Keycloak bootstrap admin -------------------------------------------
# KC_BOOTSTRAP_ADMIN_* only takes effect on an empty database; after the first
# start the account lives in Postgres and this secret is just the record of it.
if has_secret keycloak keycloak-admin; then
  echo "keycloak-admin exists — leaving alone"
else
  kubectl -n keycloak create secret generic keycloak-admin \
    --from-literal=username=admin \
    --from-literal=password="$(gen)" >/dev/null
  echo "created keycloak-admin (password: kubectl -n keycloak get secret keycloak-admin -o jsonpath='{.data.password}' | base64 -d)"
fi

# --- 3. Realm secrets -------------------------------------------------------
# Substituted into realm-platform.yaml by keycloak-config-cli at apply time, so
# no client secret or user password is ever committed.
if has_secret keycloak keycloak-realm-secrets; then
  echo "keycloak-realm-secrets exists — leaving alone"
else
  kubectl -n keycloak create secret generic keycloak-realm-secrets \
    --from-literal=AGENTGATEWAY_CLIENT_SECRET="$(gen)" \
    --from-literal=KAGENT_UI_CLIENT_SECRET="$(gen)" \
    --from-literal=ALICE_PASSWORD="$(gen)" \
    --from-literal=BOB_PASSWORD="$(gen)" >/dev/null
  echo "created keycloak-realm-secrets"
fi

# --- 4. kagent database URL ------------------------------------------------
# kagent's chart takes the connection string either as a plain values string
# (`database.postgres.url`) or as a file path (`urlFile`). The first would put
# the password in git, so the URL is assembled here into a Secret and mounted.
if has_secret kagent kagent-db-url; then
  echo "kagent-db-url exists — leaving alone"
else
  KAGENT_DB_PASSWORD=$(kubectl -n kagent get secret platform-db-credentials \
    -o jsonpath='{.data.KAGENT_DB_PASSWORD}' | base64 -d)
  kubectl -n kagent create secret generic kagent-db-url \
    --from-literal=url="postgresql://kagent:${KAGENT_DB_PASSWORD}@postgres.agentic.svc.cluster.local:5432/kagent?sslmode=disable" >/dev/null
  echo "created kagent-db-url (kagent)"
fi

# --- 5. Grafana service-account token for the MCP server --------------------
# Same token Holmes already uses for its prometheus toolset, in a secret of its
# own rather than shared: mcp-grafana and Holmes have different lifecycles, and
# a secret named `holmes-env` is the wrong place for another component to read.
# The secret carries TWO tokens with opposite directions, which is worth keeping
# straight:
#   GRAFANA_SA_TOKEN  — what the MCP server presents TO Grafana Cloud (outbound)
#   MCP_SERVER_TOKEN  — what callers must present TO the MCP server (inbound)
# The second exists because mcp-grafana logs a SECURITY error when serving on a
# non-loopback address with no caller auth, and upstream states it will become a
# startup error in a future release.
GRAFANA_TOKEN_FILE="${GRAFANA_TOKEN_FILE:-$HOME/.grafana-sa-token}"
if has_secret agentic grafana-mcp-token; then
  echo "grafana-mcp-token exists — leaving alone"
elif [ -f "$GRAFANA_TOKEN_FILE" ]; then
  kubectl -n agentic create secret generic grafana-mcp-token \
    --from-literal=GRAFANA_SA_TOKEN="$(tr -d '\n' < "$GRAFANA_TOKEN_FILE")" \
    --from-literal=MCP_SERVER_TOKEN="$(gen)" >/dev/null
  echo "created grafana-mcp-token (agentic)"
else
  echo "WARNING: $GRAFANA_TOKEN_FILE not found — grafana-mcp cannot reach Grafana."
fi

# Mirror the MCP caller token into the kagent namespace, pre-formatted as a
# full Authorization header value. kagent's API blocks cross-namespace Secret
# references (a real tenancy guardrail), so it must be copied rather than
# referenced, and RemoteMCPServer.headersFrom injects the value verbatim — it
# does not prepend "Bearer ".
if has_secret kagent grafana-mcp-caller; then
  echo "grafana-mcp-caller exists — leaving alone"
elif has_secret agentic grafana-mcp-token; then
  MCP_TOKEN=$(kubectl -n agentic get secret grafana-mcp-token \
    -o jsonpath='{.data.MCP_SERVER_TOKEN}' | base64 -d)
  kubectl -n kagent create secret generic grafana-mcp-caller \
    --from-literal=AUTHORIZATION="Bearer ${MCP_TOKEN}" >/dev/null
  echo "created grafana-mcp-caller (kagent)"
fi

# --- 6. oauth2-proxy credentials for the kagent UI -------------------------
# client-id / client-secret must match the `kagent-ui` client in the realm;
# cookie-secret must be exactly 16, 24 or 32 bytes (oauth2-proxy refuses to
# start otherwise, with an error that does not name the length).
if has_secret kagent kagent-oauth2-proxy; then
  echo "kagent-oauth2-proxy exists — leaving alone"
else
  UI_SECRET=$(kubectl -n keycloak get secret keycloak-realm-secrets \
    -o jsonpath='{.data.KAGENT_UI_CLIENT_SECRET}' | base64 -d)
  kubectl -n kagent create secret generic kagent-oauth2-proxy \
    --from-literal=client-id=kagent-ui \
    --from-literal=client-secret="$UI_SECRET" \
    --from-literal=cookie-secret="$(openssl rand -base64 32 | head -c 32)" >/dev/null
  echo "created kagent-oauth2-proxy (kagent)"
fi

# --- 7. Anthropic API key ---------------------------------------------------
# Read from disk, never from an argument or env var that would land in shell
# history or the process table.
if [ ! -f "$ANTHROPIC_KEY_FILE" ]; then
  echo
  echo "WARNING: $ANTHROPIC_KEY_FILE not found — skipping Anthropic key."
  echo "  Holmes and both agents will start but cannot call a model."
  echo "  Create it, then re-run:  printf '%s' 'sk-ant-...' > $ANTHROPIC_KEY_FILE"
  exit 0
fi

ANTHROPIC_API_KEY=$(tr -d '\n' < "$ANTHROPIC_KEY_FILE")
case "$ANTHROPIC_API_KEY" in
  sk-ant-*) ;;
  *) echo "ERROR: $ANTHROPIC_KEY_FILE does not look like an Anthropic key (expected sk-ant-...)"; exit 1 ;;
esac

# kagent reads the key from its own namespace via ModelConfig.apiKeySecret.
kubectl -n kagent create secret generic kagent-anthropic \
  --from-literal=ANTHROPIC_API_KEY="$ANTHROPIC_API_KEY" \
  --dry-run=client -o yaml | kubectl apply -f - >/dev/null
echo "applied kagent-anthropic (kagent)"

# Holmes reads it via extraEnvVarsSecrets: [holmes-env]. That secret already
# exists and holds GRAFANA_SA_TOKEN, so patch rather than replace.
if has_secret agentic holmes-env; then
  kubectl -n agentic patch secret holmes-env --type merge \
    -p "{\"stringData\":{\"ANTHROPIC_API_KEY\":\"$ANTHROPIC_API_KEY\"}}" >/dev/null
  echo "patched ANTHROPIC_API_KEY into holmes-env (agentic)"
else
  kubectl -n agentic create secret generic holmes-env \
    --from-literal=ANTHROPIC_API_KEY="$ANTHROPIC_API_KEY" >/dev/null
  echo "created holmes-env (agentic) — GRAFANA_SA_TOKEN still needs adding"
fi

echo
echo "done. Secrets present:"
for ns in agentic keycloak kagent; do
  echo "  $ns: $(kubectl -n $ns get secrets --no-headers -o custom-columns=N:.metadata.name 2>/dev/null | tr '\n' ' ')"
done
