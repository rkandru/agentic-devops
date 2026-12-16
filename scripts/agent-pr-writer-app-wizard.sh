#!/usr/bin/env bash
# Creates the agent-pr-writer GitHub App for the Agent PR Workflow
# (.github/workflows/agent-pr.yaml, Agent Onboarding ticket 05) and wires it
# into the repo. Steps that need your browser are prompted; the rest is gh.
#
#   scripts/agent-pr-writer-app-wizard.sh [owner/repo]   (default rkandru/agentic-devops)
#
# The App: Contents read/write, Pull requests read/write, Metadata read; no
# webhook; installed on this one repo. Its private key goes ONLY into the
# Actions secret AGENT_PR_APP_KEY: this script reads it from the file you
# downloaded, never prints it, and offers to delete the file afterwards.
# Sets: variable AGENT_PR_APP_ID, secret AGENT_PR_APP_KEY, and (asked)
# AGENT_PR_DISPATCHERS and AGENT_PR_BOTS; removes AGENT_PR_TOKEN_MODE.
set -euo pipefail

REPO=${1:-rkandru/agentic-devops}
OWNER=${REPO%%/*}
NAME=${AGENT_PR_APP_NAME:-agent-pr-writer}

step() { printf '\n\033[1m== %s\033[0m\n' "$*"; }
ask() { local a; read -r -p "$1 " a; printf '%s' "$a"; }
pause() { read -r -p "${1:-Press Enter when done.} " _; }

command -v gh >/dev/null || { echo "gh is required"; exit 1; }
gh auth status >/dev/null 2>&1 || { echo "Log in first: gh auth login"; exit 1; }

step "1/5 Register the App (browser)"
owner_type=$(gh api "users/$OWNER" --jq .type)
if [ "$owner_type" = Organization ]; then
  base="https://github.com/organizations/$OWNER/settings/apps/new"
else
  base="https://github.com/settings/apps/new"
fi
url="$base?name=$NAME&description=Opens+agent+pull+requests+for+the+Agent+PR+Workflow&url=https://github.com/$REPO&public=false&webhook_active=false&contents=write&pull_requests=write&metadata=read"
echo "Open this URL (the form is pre-filled):"
echo "  $url"
echo "Check before you click 'Create GitHub App':"
echo "  - Webhook: Active is OFF"
echo "  - Repository permissions: Contents = Read and write, Pull requests = Read and write, Metadata = Read-only; nothing else"
echo "  - Where can this GitHub App be installed? Only on this account"
command -v open >/dev/null && open "$url" 2>/dev/null || true
pause

APP_ID=$(ask "App ID (on the App's General page):")
[[ "$APP_ID" =~ ^[0-9]+$ ]] || { echo "Not an App ID: $APP_ID"; exit 1; }
SLUG=$(ask "App slug (the last part of its URL, e.g. $NAME):")
[[ "$SLUG" =~ ^[a-z0-9][-a-z0-9]*$ ]] || { echo "Not a slug: $SLUG"; exit 1; }

step "2/5 Private key (browser download; never printed)"
echo "On the App's General page: Private keys > Generate a private key. It downloads a .pem file."
pause
PEM=$(ask "Path to the downloaded .pem:")
PEM=${PEM/#\~/$HOME}
[ -f "$PEM" ] || { echo "No such file: $PEM"; exit 1; }
head -1 "$PEM" | grep -q 'BEGIN .*PRIVATE KEY' || { echo "$PEM does not look like a private key"; exit 1; }
gh secret set AGENT_PR_APP_KEY --repo "$REPO" < "$PEM"
gh variable set AGENT_PR_APP_ID --repo "$REPO" --body "$APP_ID"
echo "Set secret AGENT_PR_APP_KEY and variable AGENT_PR_APP_ID=$APP_ID on $REPO."
if [ "$(ask "Delete $PEM now? The secret is the only copy needed. [y/N]")" = y ]; then
  rm -f "$PEM" && echo "Deleted."
fi

step "3/5 Install the App on $REPO only (browser)"
echo "Open https://github.com/apps/$SLUG/installations/new"
echo "Choose $OWNER > Only select repositories > ${REPO#*/} > Install."
command -v open >/dev/null && open "https://github.com/apps/$SLUG/installations/new" 2>/dev/null || true
pause

step "4/5 Who may dispatch, and whose PRs count as the owning team's"
echo "AGENT_PR_DISPATCHERS: the bot logins allowed to dispatch the workflow,"
echo "e.g. 'backstage-agents[bot]' (ticket 08) and the builder bot (ticket 09)."
current=$(gh variable get AGENT_PR_DISPATCHERS --repo "$REPO" 2>/dev/null || true)
d=$(ask "AGENT_PR_DISPATCHERS [${current:-none}] (Enter keeps it):")
[ -n "$d" ] && gh variable set AGENT_PR_DISPATCHERS --repo "$REPO" --body "$d"
bots=$(gh variable get AGENT_PR_BOTS --repo "$REPO" 2>/dev/null || true)
if [[ " $bots " != *" $SLUG[bot] "* ]]; then
  gh variable set AGENT_PR_BOTS --repo "$REPO" --body "${bots:+$bots }$SLUG[bot]"
  echo "Added $SLUG[bot] to AGENT_PR_BOTS (the merge jobs trust its PRs' authorship)."
fi
gh variable delete AGENT_PR_TOKEN_MODE --repo "$REPO" 2>/dev/null && echo "Removed AGENT_PR_TOKEN_MODE: the workflow now uses the App." || true

step "5/5 Check"
echo "Dry run (prints the PR it would open; needs your login in AGENT_PR_DISPATCHERS):"
echo "  gh workflow run agent-pr.yaml --repo $REPO --ref <branch> -f op=create -f team=demo -f agent=wizard-check \\"
echo "    -f spec_json='{\"spec\":{\"description\":\"check\",\"runtime\":\"kagent\"}}' -f prompt=hi -f requester=user:default/you -f dry_run=true"
echo "A real run's commit and PR are authored by $SLUG[bot], and agents-ci starts on the PR."
