#!/usr/bin/env bash
# Creates Backstage's GitHub App `backstage-agents` with GitHub's App
# manifest flow, stores its credentials straight into OpenBao
# (secret/platform/backstage/github-app) without printing them, then tests
# that it can read but not push or open a pull request.
#
#   scripts/backstage-github-app-wizard.sh [APP_NAME]     # default backstage-agents
#
# Needs your browser (you click "Create GitHub App" and then "Install"),
# python3, openssl, jq, curl, kubectl, and ~/.secrets/openbao-init.json.
#
# The App (spec, Backstage section):
#   permissions: contents read (catalog discovery), actions write
#   (github:actions:dispatch of the Agent PR Workflow), metadata read.
#   No webhook, no events, private (only installable on this account).
#   Install it on rkandru/agentic-devops ONLY ("Only select repositories").
# It cannot push or open pull requests: the Agent PR Workflow uses a
# different App. Runbook: docs/runbooks/backstage.md "GitHub App".
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source-path=SCRIPTDIR source=lib/openbao.sh
. "${SCRIPT_DIR}/lib/openbao.sh"

APP_NAME="${1:-backstage-agents}"
OWNER="${GITHUB_OWNER:-rkandru}"
REPO="${GITHUB_REPO:-agentic-devops}"
PORT="${WIZARD_PORT:-8765}"
WORK="$(mktemp -d)"
chmod 700 "${WORK}"
trap 'rm -rf "${WORK}"; [ -n "${SERVER_PID:-}" ] && kill "${SERVER_PID}" 2>/dev/null || true' EXIT
STATE="$(openssl rand -hex 16)"

step() { printf '\n== %s\n' "$*"; }
pause() { read -r -p "$* [Enter to continue] " _; }

step "1/5 Create the App in your browser"
cat > "${WORK}/manifest.json" <<EOF
{
  "name": "${APP_NAME}",
  "url": "https://github.com/${OWNER}/${REPO}",
  "description": "Backstage for the agent platform: reads agents/*/*/catalog-info.yaml and dispatches the Agent PR Workflow. Cannot push or open PRs.",
  "redirect_url": "http://localhost:${PORT}/callback",
  "public": false,
  "hook_attributes": {"url": "https://example.invalid/backstage-agents", "active": false},
  "default_permissions": {"contents": "read", "actions": "write", "metadata": "read"},
  "default_events": []
}
EOF
# A one-shot local page: auto-submits the manifest to GitHub, then receives
# the redirect with the temporary code (valid 1 hour, single use) and writes
# it to a private file. It listens on localhost only.
python3 -I - "${PORT}" "${WORK}" "${STATE}" <<'PY' &
import html, json, os, sys, urllib.parse
from http.server import BaseHTTPRequestHandler, HTTPServer
port, work, state = int(sys.argv[1]), sys.argv[2], sys.argv[3]
manifest = open(os.path.join(work, "manifest.json")).read()
class H(BaseHTTPRequestHandler):
    def log_message(self, *a): pass
    def do_GET(self):
        u = urllib.parse.urlparse(self.path)
        if u.path == "/":
            body = ('<html><body><form id="f" method="post" action="https://github.com/settings/apps/new?state=%s">'
                    '<input type="hidden" name="manifest" value="%s"><button>Create the GitHub App</button></form>'
                    '<script>document.getElementById("f").submit()</script></body></html>') % (state, html.escape(manifest, quote=True))
        elif u.path == "/callback":
            q = urllib.parse.parse_qs(u.query)
            if q.get("state", [""])[0] != state or "code" not in q:
                self.send_response(400); self.end_headers(); return
            fd = os.open(os.path.join(work, "code"), os.O_WRONLY | os.O_CREAT, 0o600)
            os.write(fd, q["code"][0].encode()); os.close(fd)
            body = "<html><body>Done. Go back to the terminal.</body></html>"
        else:
            self.send_response(404); self.end_headers(); return
        self.send_response(200); self.send_header("Content-Type", "text/html"); self.end_headers()
        self.wfile.write(body.encode())
        if u.path == "/callback":
            raise SystemExit
HTTPServer(("127.0.0.1", port), H).serve_forever()
PY
SERVER_PID=$!
echo "Opening http://localhost:${PORT}/ : GitHub shows the App form pre-filled."
echo "Check: name ${APP_NAME}; Repository permissions Actions=Read and write, Contents=Read-only, Metadata=Read-only;"
echo "no webhook; 'Only on this account'. Then click 'Create GitHub App'."
open "http://localhost:${PORT}/" 2>/dev/null || echo "Open http://localhost:${PORT}/ in your browser."
for _ in $(seq 1 600); do [ -s "${WORK}/code" ] && break; sleep 1; done
[ -s "${WORK}/code" ] || die "no callback from GitHub within 10 minutes"

step "2/5 Exchange the code for the App's credentials (kept in memory only)"
CODE="$(cat "${WORK}/code")"
CONV="$(curl -sf -X POST -H 'Accept: application/vnd.github+json' \
  "https://api.github.com/app-manifests/${CODE}/conversions")" || die "code exchange failed (expired or already used?)"
unset CODE
SLUG="$(printf '%s' "${CONV}" | jq -r .slug)"
APP_ID="$(printf '%s' "${CONV}" | jq -r .id)"
PAYLOAD="$(printf '%s' "${CONV}" | jq -c '{appId: (.id|tostring), clientId: .client_id, clientSecret: .client_secret, privateKey: .pem, webhookSecret: (.webhook_secret // ""), slug: .slug}' | base64 | tr -d '\n')"
PEM="$(printf '%s' "${CONV}" | jq -r .pem)"
unset CONV
echo "created App ${SLUG} (id ${APP_ID})"

step "3/5 Store the credentials in OpenBao secret/platform/backstage/github-app"
read_root_token ROOT_TOKEN
{
  admin_prelude
  cat <<'SCRIPT'
printf '%s' "$PAYLOAD" | base64 -d | bao kv put -mount=secret platform/backstage/github-app - >/dev/null
unset PAYLOAD
echo "wrote secret/platform/backstage/github-app (properties: appId, clientId, clientSecret, privateKey, webhookSecret, slug)"
SCRIPT
} | bao_in_pod ROOT_TOKEN PAYLOAD
unset ROOT_TOKEN PAYLOAD

step "4/5 Install it on ${OWNER}/${REPO} ONLY"
echo "In the page that opens: Install -> 'Only select repositories' -> ${REPO} -> Install."
open "https://github.com/apps/${SLUG}/installations/new" 2>/dev/null || echo "Open https://github.com/apps/${SLUG}/installations/new"
pause "Installed on ${OWNER}/${REPO} only?"

step "5/5 Test: it can read ${REPO}, and cannot push or open a pull request"
printf '%s\n' "${PEM}" | "${SCRIPT_DIR}/backstage-github-app-test.sh" "${APP_ID}"
unset PEM

if kubectl -n backstage get externalsecret backstage-github-app >/dev/null 2>&1; then
  kubectl -n backstage annotate externalsecret backstage-github-app force-sync="$(date +%s)" --overwrite >/dev/null
  for _ in $(seq 1 30); do
    kubectl -n backstage get secret backstage-github-app >/dev/null 2>&1 && break; sleep 2
  done
  kubectl -n backstage rollout restart deployment/backstage >/dev/null
  echo "Backstage restarted with the GitHub integration (start.sh loads app-config.github-app.yaml)."
fi
