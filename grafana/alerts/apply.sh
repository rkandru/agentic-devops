#!/bin/sh
# Apply the alert rules in this directory to Grafana Cloud
# (rahulkandru.grafana.net) via the provisioning API. Idempotent: deletes
# rules with matching titles in the target folder first, then recreates.
# Token: a Grafana service-account token with alerting provisioning rights,
# read from ~/.grafana-sa-token (never committed).
set -eu
GRAFANA_URL="https://rahulkandru.grafana.net"
TOKEN="$(cat ~/.grafana-sa-token)"
FILE="${1:-slo-podinfo.json}"

auth="Authorization: Bearer $TOKEN"
folder_title=$(python3 -c "import json;print(json.load(open('$FILE'))['folder_title'])")

# Ensure folder exists, capture uid
folder_uid=$(curl -sf -H "$auth" "$GRAFANA_URL/api/folders" | python3 -c "
import json,sys
for f in json.load(sys.stdin):
    if f['title']=='$folder_title': print(f['uid']); break")
if [ -z "$folder_uid" ]; then
  folder_uid=$(curl -sf -X POST -H "$auth" -H 'Content-Type: application/json' \
    -d "{\"title\": \"$folder_title\"}" "$GRAFANA_URL/api/folders" | python3 -c "import json,sys;print(json.load(sys.stdin)['uid'])")
  echo "created folder $folder_title ($folder_uid)"
fi

# Delete existing provisioned rules with the same titles (idempotency)
existing=$(curl -sf -H "$auth" "$GRAFANA_URL/api/v1/provisioning/alert-rules")
python3 - "$FILE" "$folder_uid" <<'EOF' > /tmp/agentic-rules-to-apply.json
import json, sys
file, folder_uid = sys.argv[1], sys.argv[2]
spec = json.load(open(file))
rules = spec["rules"]
for r in rules:
    r["folderUID"] = folder_uid
print(json.dumps(rules))
EOF
titles=$(python3 -c "import json;print('\n'.join(r['title'] for r in json.load(open('$FILE'))['rules']))")
echo "$existing" | python3 -c "
import json,sys
titles=set('''$titles'''.split('\n'))
for r in json.load(sys.stdin):
    if r['title'] in titles: print(r['uid'])" | while read -r uid; do
  curl -sf -X DELETE -H "$auth" "$GRAFANA_URL/api/v1/provisioning/alert-rules/$uid" && echo "deleted stale rule $uid"
done

# Create rules
python3 -c "
import json
for r in json.load(open('/tmp/agentic-rules-to-apply.json')):
    print(json.dumps(r))" | while read -r rule; do
  title=$(printf '%s' "$rule" | python3 -c "import json,sys;print(json.load(sys.stdin)['title'])")
  code=$(printf '%s' "$rule" | curl -s -o /tmp/agentic-rule-resp.json -w '%{http_code}' -X POST -H "$auth" -H 'Content-Type: application/json' -d @- "$GRAFANA_URL/api/v1/provisioning/alert-rules")
  if [ "$code" = "201" ]; then echo "created: $title"; else echo "FAILED ($code): $title"; cat /tmp/agentic-rule-resp.json; fi
done
