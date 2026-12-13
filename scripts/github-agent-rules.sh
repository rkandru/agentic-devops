#!/usr/bin/env bash
# Applies the agent repo's merge gating on GitHub (docs/runbooks/agent-repo-github-settings.md):
#   - a repository ruleset on the default branch: pull requests only, squash,
#     code-owner review, stale approvals dismissed, and the required checks
#     agent-checks and agent-platform-review from GitHub Actions;
#   - the merge-bot GitHub App as the ruleset's only bypass actor, so
#     agents-merge.yaml can merge low-risk agent PRs without a review;
#   - the repo variables the workflows read (AGENT_AUTOMERGE=app,
#     AGENT_MERGE_APP_ID, optionally DEVOPS_REVIEWERS and AGENT_PR_BOTS).
#
# Needs a plan with rulesets for the repo (GitHub Enterprise/Team, Pro for a
# personal private repo, or a public repo) and an admin `gh` login. The App's
# private key is set separately (it never passes through this script):
#   gh secret set AGENT_MERGE_APP_KEY --repo <owner/repo> < merge-bot.private-key.pem
#
# Prints what it would do unless --apply is given.
#
# usage: scripts/github-agent-rules.sh --repo OWNER/REPO --app-id ID
#          [--devops "login1 login2"] [--pr-bots "agent-pr-writer[bot]"]
#          [--admin-bypass] [--apply]
set -euo pipefail

repo="" app_id="" devops="" pr_bots="" admin_bypass=false apply=false
ruleset_name="agents: required checks and reviews"

usage() { sed -n '2,/^set -euo/p' "$0" | sed '$d; s/^# \{0,1\}//'; exit "${1:-0}"; }
while [ $# -gt 0 ]; do
  case "$1" in
    --repo) repo=${2:?}; shift 2 ;;
    --app-id) app_id=${2:?}; shift 2 ;;
    --devops) devops=${2:?}; shift 2 ;;
    --pr-bots) pr_bots=${2:?}; shift 2 ;;
    --admin-bypass) admin_bypass=true; shift ;;
    --apply) apply=true; shift ;;
    -h|--help) usage 0 ;;
    *) echo "unknown argument: $1" >&2; usage 2 ;;
  esac
done
[[ "$repo" =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$ ]] || { echo "--repo OWNER/REPO is required" >&2; exit 2; }
[[ "$app_id" =~ ^[0-9]+$ ]] || { echo "--app-id (the merge bot's numeric GitHub App ID) is required" >&2; exit 2; }

# The GitHub Actions app, so only Actions can satisfy the required checks
# (15368 on github.com; looked up for GHES).
actions_id=$(gh api /apps/github-actions --jq .id 2>/dev/null || echo 15368)

bypass=$(jq -n --argjson app "$app_id" --argjson admin "$admin_bypass" '
  [{actor_id: $app, actor_type: "Integration", bypass_mode: "always"}]
  + (if $admin then [{actor_id: 5, actor_type: "RepositoryRole", bypass_mode: "pull_request"}] else [] end)')

ruleset=$(jq -n --arg name "$ruleset_name" --argjson bypass "$bypass" --argjson actions "$actions_id" '{
  name: $name,
  target: "branch",
  enforcement: "active",
  conditions: {ref_name: {include: ["~DEFAULT_BRANCH"], exclude: []}},
  bypass_actors: $bypass,
  rules: [
    {type: "deletion"},
    {type: "non_fast_forward"},
    {type: "pull_request", parameters: {
      required_approving_review_count: 1,
      require_code_owner_review: true,
      dismiss_stale_reviews_on_push: true,
      require_last_push_approval: true,
      required_review_thread_resolution: false,
      allowed_merge_methods: ["squash"]}},
    {type: "required_status_checks", parameters: {
      strict_required_status_checks_policy: false,
      do_not_enforce_on_create: false,
      required_status_checks: [
        {context: "agent-checks", integration_id: $actions},
        {context: "agent-platform-review", integration_id: $actions}]}}
  ]}')

existing=$(gh api "repos/$repo/rulesets" --jq ".[] | select(.name == \"$ruleset_name\") | .id" 2>/dev/null | head -n1 || true)

echo "Ruleset for $repo (${existing:+update id $existing}${existing:-create}):"
echo "$ruleset" | jq .
echo "Repo variables: AGENT_AUTOMERGE=app AGENT_MERGE_APP_ID=$app_id${devops:+ DEVOPS_REVIEWERS=\"$devops\"}${pr_bots:+ AGENT_PR_BOTS=\"$pr_bots\"}"

if [ "$apply" != true ]; then
  echo
  echo "Dry run. Re-run with --apply to make these changes."
  exit 0
fi

if [ -n "$existing" ]; then
  echo "$ruleset" | gh api -X PUT "repos/$repo/rulesets/$existing" --input - --jq '"updated ruleset \(.id)"'
else
  echo "$ruleset" | gh api -X POST "repos/$repo/rulesets" --input - --jq '"created ruleset \(.id)"'
fi
gh variable set AGENT_AUTOMERGE --repo "$repo" --body app
gh variable set AGENT_MERGE_APP_ID --repo "$repo" --body "$app_id"
[ -z "$devops" ] || gh variable set DEVOPS_REVIEWERS --repo "$repo" --body "$devops"
[ -z "$pr_bots" ] || gh variable set AGENT_PR_BOTS --repo "$repo" --body "$pr_bots"
if ! gh secret list --repo "$repo" --json name --jq '.[].name' | grep -qx AGENT_MERGE_APP_KEY; then
  echo "Next: gh secret set AGENT_MERGE_APP_KEY --repo $repo < <merge bot private key .pem>"
fi
