#!/bin/sh
# Mint (or re-mint) the budgeted LiteLLM virtual key Holmes uses — the cost-
# governance boundary: Holmes never sees the raw Anthropic key, and this key
# carries a hard monthly budget + rate limits. Requires the LiteLLM proxy to
# be reachable (port-forward is set up by this script) and kubectl access.
#
# Idempotent: deletes any existing key with the same alias, generates a new
# one, updates the holmes-env Secret, and restarts Holmes to pick it up.
set -eu
NS=agentic
ALIAS=holmes-investigator
BUDGET_USD="${HOLMES_BUDGET_USD:-15}"     # hard cap per budget window
BUDGET_WINDOW="30d"
RPM_LIMIT=30
TPM_LIMIT=400000

MASTER_KEY=$(kubectl -n $NS get secret litellm-secrets -o jsonpath='{.data.LITELLM_MASTER_KEY}' | base64 -d)

kubectl -n $NS port-forward svc/litellm 14000:4000 >/dev/null 2>&1 &
PF_PID=$!
trap 'kill $PF_PID 2>/dev/null' EXIT
sleep 3

auth="Authorization: Bearer $MASTER_KEY"
base=http://127.0.0.1:14000

# Delete stale key with same alias (ignore errors if none)
existing=$(curl -sf -H "$auth" "$base/key/list?key_alias=$ALIAS" 2>/dev/null | python3 -c 'import json,sys
try:
    d=json.load(sys.stdin); keys=d.get("keys",[])
    print(keys[0]["token"] if keys and isinstance(keys[0],dict) else (keys[0] if keys else ""))
except Exception: print("")' ) || existing=""
if [ -n "$existing" ]; then
  curl -sf -X POST -H "$auth" -H 'Content-Type: application/json' \
    -d "{\"keys\": [\"$existing\"]}" "$base/key/delete" >/dev/null && echo "deleted stale key for $ALIAS"
fi

NEW_KEY=$(curl -sf -X POST -H "$auth" -H 'Content-Type: application/json' -d "{
  \"key_alias\": \"$ALIAS\",
  \"models\": [\"claude-sonnet-5\", \"claude-haiku-4-5\"],
  \"max_budget\": $BUDGET_USD,
  \"budget_duration\": \"$BUDGET_WINDOW\",
  \"rpm_limit\": $RPM_LIMIT,
  \"tpm_limit\": $TPM_LIMIT,
  \"metadata\": {\"owner\": \"holmes\", \"purpose\": \"phase-0 alert investigation\"}
}" "$base/key/generate" | python3 -c 'import json,sys; print(json.load(sys.stdin)["key"])')

kubectl -n $NS get secret holmes-env -o json | python3 -c "
import json,sys,base64
s=json.load(sys.stdin)
s['data']['HOLMES_LLM_KEY']=base64.b64encode('$NEW_KEY'.encode()).decode()
for k in ('creationTimestamp','resourceVersion','uid'): s['metadata'].pop(k,None)
print(json.dumps(s))" | kubectl apply -f - >/dev/null

kubectl -n $NS rollout restart deployment -l app.kubernetes.io/name=holmes >/dev/null 2>&1 || kubectl -n $NS rollout restart deployment holmes-holmes >/dev/null
echo "minted key '$ALIAS' (budget \$$BUDGET_USD/$BUDGET_WINDOW, ${RPM_LIMIT}rpm/${TPM_LIMIT}tpm), holmes-env updated, Holmes restarted"
