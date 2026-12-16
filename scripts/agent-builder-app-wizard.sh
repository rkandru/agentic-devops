#!/usr/bin/env bash
# Creates the agent-builder GitHub App: the builder MCP server's only write
# credential (Agent Onboarding ticket 09, docs/runbooks/agent-builder.md).
# Steps that need your browser are prompted; the rest is gh and OpenBao.
#
#   scripts/agent-builder-app-wizard.sh [owner/repo]   (default rkandru/agentic-devops)
#
# The App: Repository permissions Actions = Read and write and Metadata =
# Read-only, nothing else; no webhook; installed on this one repo. All it can
# do is dispatch workflows (the server mints each token with only
# actions:write on this repo). The Agent PR Workflow then refuses any actor
# not in AGENT_PR_DISPATCHERS, so this script adds <slug>[bot] there.
#
# The private key goes ONLY into OpenBao secret/platform/agent-builder/github
# (properties appId and privateKey). It is read from the .pem you downloaded
# and sent on kubectl exec's stdin, never printed or passed as an argument.
# ExternalSecret agent-builder/agent-builder-github turns it into the files the
# server reads. Uses the OpenBao root token from ~/.secrets/openbao-init.json
# through scripts/lib/openbao.sh (a 15-minute child token, revoked on exit).
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source-path=SCRIPTDIR source=lib/openbao.sh
. "${SCRIPT_DIR}/lib/openbao.sh"

REPO=${1:-rkandru/agentic-devops}
OWNER=${REPO%%/*}
NAME=${AGENT_BUILDER_APP_NAME:-agent-builder}

step() { printf '\n\033[1m== %s\033[0m\n' "$*"; }
ask() { local a; read -r -p "$1 " a; printf '%s' "$a"; }
pause() { read -r -p "${1:-Press Enter when done.} " _; }

for c in gh jq kubectl base64; do command -v "$c" >/dev/null || die "$c is required"; done
gh auth status >/dev/null 2>&1 || die "log in first: gh auth login"

step "1/5 Register the App (browser)"
if [ "$(gh api "users/$OWNER" --jq .type)" = Organization ]; then
  base="https://github.com/organizations/$OWNER/settings/apps/new"
else
  base="https://github.com/settings/apps/new"
fi
url="$base?name=$NAME&description=Dispatches+the+Agent+PR+Workflow+for+the+platform+agent+builder&url=https://github.com/$REPO&public=false&webhook_active=false&actions=write&metadata=read"
echo "Open this URL (the form is pre-filled):"
echo "  $url"
echo "Check before you click 'Create GitHub App':"
echo "  - Webhook: Active is OFF"
echo "  - Repository permissions: Actions = Read and write, Metadata = Read-only; NOTHING else (no Contents, no Pull requests)"
echo "  - Where can this GitHub App be installed? Only on this account"
command -v open >/dev/null && open "$url" 2>/dev/null || true
pause

APP_ID=$(ask "App ID (on the App's General page):")
[[ "$APP_ID" =~ ^[0-9]+$ ]] || die "not an App ID: $APP_ID"
SLUG=$(ask "App slug (the last part of its URL, e.g. $NAME):")
[[ "$SLUG" =~ ^[a-z0-9][-a-z0-9]*$ ]] || die "not a slug: $SLUG"

step "2/5 Install the App on $REPO only (browser)"
echo "Open https://github.com/apps/$SLUG/installations/new"
echo "Choose $OWNER > Only select repositories > ${REPO#*/} > Install."
command -v open >/dev/null && open "https://github.com/apps/$SLUG/installations/new" 2>/dev/null || true
pause

step "3/5 Private key into OpenBao (browser download; never printed)"
echo "On the App's General page: Private keys > Generate a private key. It downloads a .pem file."
pause
PEM=$(ask "Path to the downloaded .pem:")
PEM=${PEM/#\~/$HOME}
[ -f "$PEM" ] || die "no such file: $PEM"
chmod 600 "$PEM"
grep -q 'PRIVATE KEY-----' "$PEM" || die "$PEM is not a PEM private key"
PAYLOAD="$(jq -cRs --arg id "$APP_ID" '{appId: $id, privateKey: .}' < "$PEM" | base64 | tr -d '\n')"
read_root_token ROOT_TOKEN
{
  admin_prelude
  cat <<'SCRIPT'
printf '%s' "$PAYLOAD" | base64 -d | bao kv put -mount=secret platform/agent-builder/github - >/dev/null
unset PAYLOAD
echo "wrote secret/platform/agent-builder/github"
SCRIPT
} | bao_in_pod ROOT_TOKEN PAYLOAD
unset ROOT_TOKEN PAYLOAD
if [ "$(ask "Delete $PEM now? OpenBao holds the only copy needed. [y/N]")" = y ]; then
  rm -f "$PEM" && echo "Deleted."
fi
if kubectl -n agent-builder get externalsecret agent-builder-github >/dev/null 2>&1; then
  kubectl -n agent-builder annotate externalsecret agent-builder-github force-sync="$(date +%s)" --overwrite >/dev/null
  echo "Asked ESO to refresh agent-builder/agent-builder-github."
fi

step "4/5 Allow the builder's bot to dispatch the Agent PR Workflow"
BOT="$SLUG[bot]"
current=$(gh variable get AGENT_PR_DISPATCHERS --repo "$REPO" 2>/dev/null || true)
if [[ " ${current//,/ } " == *" $BOT "* ]]; then
  echo "AGENT_PR_DISPATCHERS already has $BOT."
else
  gh variable set AGENT_PR_DISPATCHERS --repo "$REPO" --body "${current:+$current }$BOT"
  echo "AGENT_PR_DISPATCHERS is now: ${current:+$current }$BOT"
fi

step "5/5 Check"
echo "Wait for the Secret (up to a minute), then:"
echo "  kubectl -n agent-builder get externalsecret agent-builder-github   # Ready=True"
echo "The server reads the credential on every open_pr call; if open_pr still says the"
echo "credential is missing after a few minutes, restart it:"
echo "  kubectl -n agent-builder rollout restart deploy/agent-builder"
echo "Then try open_pr with dry_run=true (docs/runbooks/agent-builder.md, 'Try it')."
