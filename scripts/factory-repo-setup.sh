#!/usr/bin/env bash
# Prepares a GitHub repo for the Agent Factory. Rerunnable: labels are created
# or updated in place, and branch protection is PUT (replaced) on every run.
#
#   ./scripts/factory-repo-setup.sh OWNER/REPO REQUIRED_CHECK
#   ./scripts/factory-repo-setup.sh rkandru/talos-homelab ci-gate
#   ./scripts/factory-repo-setup.sh rkandru/factory-sandbox ci-gate
#
# What it sets:
#   - the triage labels the planning skills use, plus `agent-running`, which
#     the Dispatcher sets while a Run holds the Ticket (spec: Run state machine)
#   - branch protection on the default branch: REQUIRED_CHECK must pass, and a
#     code owner must approve. Admins are not bound (enforce_admins=false), so
#     the operator can still push straight to main; the GitHub App cannot.
#
# Runs as the operator through `gh` (needs repo admin). Branch protection on a
# PRIVATE repo needs GitHub Pro or above; on the Free plan the API answers 403
# and this script stops with that reason after the labels are done.
set -euo pipefail

if [ "$#" -ne 2 ]; then
  echo "usage: $0 OWNER/REPO REQUIRED_CHECK" >&2
  exit 2
fi
REPO="$1"
CHECK="$2"

# name|color|description
LABELS=(
  "needs-triage|ededed|Not yet triaged"
  "needs-info|d876e3|Waiting on the reporter; the factory asked questions here"
  "ready-for-agent|0e8a16|Fully specified: the Agent Factory may pick this up"
  "ready-for-human|fbca04|Needs a human: the factory handed it back, or it was never agent work"
  "wontfix|ffffff|This will not be worked on"
  "agent-running|1d76db|An Agent Factory Run holds this Ticket; remove to cancel the Run"
)

for entry in "${LABELS[@]}"; do
  IFS='|' read -r name color description <<<"${entry}"
  gh label create "${name}" --repo "${REPO}" --color "${color}" \
    --description "${description}" --force >/dev/null
  echo "label ${name}"
done

BRANCH="$(gh api "repos/${REPO}" --jq .default_branch)"
protection=$(cat <<EOF
{
  "required_status_checks": {"strict": false, "contexts": ["${CHECK}"]},
  "enforce_admins": false,
  "required_pull_request_reviews": {
    "require_code_owner_reviews": true,
    "required_approving_review_count": 1,
    "dismiss_stale_reviews": true
  },
  "restrictions": null,
  "allow_force_pushes": false,
  "allow_deletions": false
}
EOF
)
if ! output=$(gh api -X PUT "repos/${REPO}/branches/${BRANCH}/protection" --input - <<<"${protection}" 2>&1); then
  echo "ERROR: could not protect ${REPO}@${BRANCH}:" >&2
  echo "  ${output}" >&2
  exit 1
fi
echo "protected ${BRANCH}: requires ${CHECK} and a code owner review"
