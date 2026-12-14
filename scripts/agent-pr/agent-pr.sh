#!/usr/bin/env bash
# The Agent PR Workflow's logic (.github/workflows/agent-pr.yaml, Agent
# Onboarding ticket 05): the only automated writer of agents/**.
#
#   agent-pr.sh authorize   refuse a dispatch from an actor not on the
#                           allowlist, or with malformed inputs. Reads nothing
#                           but the environment and runs before any token.
#   agent-pr.sh open        authorize again, then write the agent's folder
#                           with `agentspec write`, validate it, regenerate
#                           catalog-info.yaml, and push a branch and open a
#                           pull request (or, with IN_DRY_RUN=true, print the
#                           branch, files and PR body and stop).
#
# Every input is untrusted. It arrives in an environment variable, is checked
# against a pattern before it is used in a path or a git ref, and reaches files
# only through `printf '%s'`. Nothing here evaluates an input. Text that came
# from an input (agentspec's messages, the diff) is printed between
# ::stop-commands:: markers so it cannot issue workflow commands.
#
# Environment (all required unless marked):
#   IN_OP IN_TEAM IN_AGENT IN_SPEC_JSON IN_PROMPT IN_REQUESTER IN_BASE_SHA
#   IN_DRY_RUN IN_BASE_BRANCH   the workflow_dispatch inputs
#   ACTOR TRIGGERING_ACTOR      github.actor and github.triggering_actor
#   DISPATCHERS                 allowed dispatcher logins (vars.AGENT_PR_DISPATCHERS),
#                               separated by spaces or commas
# open also needs:
#   AGENTSPEC   the agentspec binary (built from the workflow's own commit)
#   WORK        a checkout of IN_BASE_BRANCH, the data the PR changes
#   GH_REPO     owner/repo; GH_TOKEN for gh (unless dry run)
#   COMMIT_BOT  the bot login commits are authored as, e.g. agent-pr-writer[bot]
#   TOKEN_MODE  (optional) "github-token" adds the CI-does-not-run note to the PR
#   SERVER_URL RUN_URL (optional) for links; SHORT_ID (optional) for tests
set -euo pipefail
export LC_ALL=C

NAME_RE='^[a-z0-9]([-a-z0-9]*[a-z0-9])?$'
SHA_RE='^[0-9a-f]{40}$'
# A Backstage user entity ref: user:<namespace>/<name> or user:<name>.
REQUESTER_RE='^[Uu]ser:([a-z0-9]([-a-z0-9]*[a-z0-9])?/)?[A-Za-z0-9]([-A-Za-z0-9._]*[A-Za-z0-9])?$'
BRANCH_RE='^[A-Za-z0-9][A-Za-z0-9._/-]*$'
ZW=$'\xe2\x80\x8b' # a zero-width space breaks a ``` fence inside quoted text
tmp=""

lower() { printf '%s' "$1" | tr '[:upper:]' '[:lower:]'; }

summary() { [ -n "${GITHUB_STEP_SUMMARY:-}" ] && cat >> "$GITHUB_STEP_SUMMARY" || true; }

# untrusted FILE: print a file that holds input-derived text, with workflow
# commands switched off.
untrusted() {
  local tok
  tok="agent-pr-$(od -An -N8 -tx1 /dev/urandom | tr -d ' \n')"
  echo "::stop-commands::$tok"
  cat "$1"
  echo
  echo "::$tok::"
}

# refuse MESSAGE [DETAILS-FILE]: MESSAGE is our own text with checked values
# only; DETAILS-FILE may hold input-derived text.
refuse() {
  local msg=$1 details=${2:-}
  echo "::error title=agent-pr refused::${msg//$'\n'/ }"
  [ -n "$details" ] && [ -s "$details" ] && untrusted "$details"
  {
    echo "## Agent PR Workflow: refused"
    echo
    echo "$msg"
    if [ -n "$details" ] && [ -s "$details" ]; then
      echo
      echo '```text'
      sed "s/\`\`\`/\`$ZW\`\`/g" "$details" | head -c 20000
      echo
      echo '```'
    fi
    echo
    echo "Nothing was written and no pull request was opened."
  } | summary
  exit 1
}

authorize() {
  local allowed=false d
  local list=${DISPATCHERS//,/ }
  [ -n "${list// /}" ] || refuse "No dispatchers are allowed: set the repo variable AGENT_PR_DISPATCHERS to the Backstage App's and the builder's bot logins."
  [[ "${ACTOR:-}" =~ ^[A-Za-z0-9][-A-Za-z0-9]*(\[bot\])?$ ]] || refuse "The dispatching actor is not a GitHub login."
  for who in "$ACTOR" "${TRIGGERING_ACTOR:-$ACTOR}"; do
    allowed=false
    for d in $list; do
      [ "$(lower "$d")" = "$(lower "$who")" ] && allowed=true
    done
    $allowed || refuse "Dispatches from ${who//[^-A-Za-z0-9\[\]]/?} are refused: only the logins in AGENT_PR_DISPATCHERS (the Backstage App and the builder bot) may run the Agent PR Workflow."
  done

  case "${IN_OP:-}" in
    create|update|delete) ;;
    *) refuse "op must be create, update or delete." ;;
  esac
  [[ "${IN_TEAM:-}" =~ $NAME_RE && ${#IN_TEAM} -le 63 ]] \
    || refuse "team is not a valid name: lowercase letters, digits and '-', at most 63 characters."
  [[ "${IN_AGENT:-}" =~ $NAME_RE && ${#IN_AGENT} -le 63 ]] \
    || refuse "agent is not a valid name: lowercase letters, digits and '-', at most 63 characters."
  if [ "$IN_OP" != create ]; then
    [[ "${IN_BASE_SHA:-}" =~ $SHA_RE ]] \
      || refuse "$IN_OP needs base_sha: the 40-character git blob SHA of agents/$IN_TEAM/$IN_AGENT/agent.yaml when the form was opened."
  fi
  [[ "${IN_REQUESTER:-}" =~ $REQUESTER_RE && ${#IN_REQUESTER} -le 200 ]] \
    || refuse "requester must be the Backstage user entity ref of the person asking, like user:default/jdoe."
  local b=${IN_BASE_BRANCH:-}
  if ! [[ "$b" =~ $BRANCH_RE ]] || [ ${#b} -gt 200 ] || [[ "$b" == *..* || "$b" == *//* || "$b" == */ || "$b" == *.lock || "$b" == */.* ]]; then
    refuse "base_branch is not a plain branch name."
  fi
  case "${IN_DRY_RUN:-false}" in
    true|false) ;;
    *) refuse "dry_run must be true or false." ;;
  esac
  echo "Authorized: $IN_OP agents/$IN_TEAM/$IN_AGENT into $IN_BASE_BRANCH, dispatched by $ACTOR for $IN_REQUESTER (dry run: ${IN_DRY_RUN:-false})."
}

fence() { # fence FILE: a code block that the file's text cannot close
  echo '```text'
  sed "s/\`\`\`/\`$ZW\`\`/g" "$1" | head -c 20000
  echo
  echo '```'
}

open_pr() {
  authorize
  : "${AGENTSPEC:?}" "${WORK:?}" "${GH_REPO:?}"
  local dry=${IN_DRY_RUN:-false}
  local team=$IN_TEAM agent=$IN_AGENT op=$IN_OP base=$IN_BASE_BRANCH
  local dir="agents/$team/$agent"
  local server=${SERVER_URL:-https://github.com}
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  cd "$WORK"
  [ -z "$(git status --porcelain)" ] || refuse "The checkout of $base is not clean."
  local base_commit
  base_commit=$(git rev-parse HEAD)

  # One pending pull request per agent, so two forms cannot race.
  local marker="<!-- agent-pr:$dir -->"
  if gh api --paginate "repos/$GH_REPO/pulls?state=open&per_page=100" > "$tmp/open.json" 2> "$tmp/gh.err"; then
    local pending
    pending=$(jq -rs --arg m "$marker" '[.[][] | select((.head.ref | startswith("agent/")) and ((.body // "") | contains($m)))] | first | .number // empty' "$tmp/open.json")
    [ -z "$pending" ] || refuse "Agent $team/$agent already has an open pull request (#$pending). Merge or close it first."
  else
    refuse "Could not list the open pull requests." "$tmp/gh.err"
  fi

  # Write the folder. The inputs reach agentspec only as files.
  local args=(write --repo . --op "$op" "--team=$team" "--agent=$agent")
  if [ "$op" != delete ]; then
    printf '%s' "${IN_SPEC_JSON:-}" > "$tmp/spec.json"
    printf '%s' "${IN_PROMPT:-}" > "$tmp/prompt.txt"
    args+=(--spec "$tmp/spec.json" --prompt "$tmp/prompt.txt")
  fi
  [ "$op" = create ] || args+=("--base-sha=$IN_BASE_SHA")
  if ! "$AGENTSPEC" "${args[@]}" > "$tmp/write.txt" 2>&1; then
    if grep -q 'the agent changed since you opened the form' "$tmp/write.txt"; then
      refuse "The agent changed since you opened the form: agents/$team/$agent/agent.yaml on $base is no longer the version you edited. Reopen the form and make your change again." "$tmp/write.txt"
    fi
    refuse "agentspec write refused the request." "$tmp/write.txt"
  fi
  cat "$tmp/write.txt"

  : > "$tmp/validate.txt"
  if [ "$op" != delete ]; then
    if ! "$AGENTSPEC" validate "$dir/agent.yaml" > "$tmp/validate.txt" 2>&1; then
      refuse "The Agent Spec is invalid (agentspec validate):" "$tmp/validate.txt"
    fi
    untrusted "$tmp/validate.txt"
  fi
  "$AGENTSPEC" catalog-info --write "$dir" > "$tmp/catalog-info.txt" 2>&1 \
    || refuse "agentspec catalog-info failed." "$tmp/catalog-info.txt"

  git add -A -- "$dir"
  git -c core.quotePath=true diff --cached --name-only > "$tmp/changed.txt"
  git -c core.quotePath=true diff --cached --name-status > "$tmp/files.txt"
  [ -s "$tmp/changed.txt" ] || refuse "Nothing to change: the Agent Spec and prompt are the same as on $base."
  # The same path guard CI runs, and nothing else may be touched.
  if [ -n "$(git status --porcelain -- . ":(exclude)$dir")" ] \
     || ! "$AGENTSPEC" paths --changed "$tmp/changed.txt" > "$tmp/paths.txt" 2>&1; then
    git status --porcelain >> "$tmp/paths.txt"
    refuse "The change reaches outside agents/$team/$agent/." "$tmp/paths.txt"
  fi

  local short=${SHORT_ID:-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')}
  [[ "$short" =~ ^[a-z0-9]{1,16}$ ]] || refuse "SHORT_ID is not a short id."
  local branch="agent/$team-$agent-$op-$short"
  local verb
  case "$op" in create) verb=Create ;; update) verb=Update ;; delete) verb=Delete ;; esac
  local title="$verb agent $team/$agent"
  local link="$server/$GH_REPO/tree/$branch/$dir"
  [ "$op" = delete ] && link="$server/$GH_REPO/tree/$base/$dir"

  local body="$tmp/body.md"
  {
    echo "$marker"
    echo "**$verb** of agent [\`$team/$agent\`]($link), requested by \`$IN_REQUESTER\` through the Agent PR Workflow."
    echo
    echo "| | |"
    echo "|---|---|"
    echo "| Requested by | \`$IN_REQUESTER\` |"
    echo "| Operation | \`$op\` |"
    echo "| Agent | [\`$dir\`]($link) (\`kagent/$team-$agent\` on the cluster) |"
    echo "| Base | \`$base\` at \`${base_commit:0:12}\` |"
    [ "$op" = create ] || echo "| \`agent.yaml\` when the form was opened | \`$IN_BASE_SHA\` |"
    echo "| Dispatched by | \`$ACTOR\`${RUN_URL:+ · [run]($RUN_URL)} |"
    echo
    echo "Files:"
    echo
    while read -r st path; do
      case "$st" in A) st=added ;; M) st=changed ;; D) st=deleted ;; esac
      echo "- \`$path\` ($st)"
    done < "$tmp/files.txt"
    if [ -s "$tmp/validate.txt" ]; then
      echo
      echo "<details><summary><code>agentspec validate</code></summary>"
      echo
      fence "$tmp/validate.txt"
      echo
      echo "</details>"
    fi
    echo
    echo "The agents-ci checks validate and render this change, post the rendered diff and set the Risk Tier label."
    if [ "${TOKEN_MODE:-}" = github-token ]; then
      echo
      echo "> [!NOTE]"
      echo "> Opened with the workflow's \`GITHUB_TOKEN\` (homelab fallback, \`AGENT_PR_TOKEN_MODE=github-token\`), so GitHub does not start agents-ci on this pull request. To run the checks, push an empty commit to \`$branch\` (\`git commit --allow-empty\`) or close and reopen the pull request."
    fi
  } > "$body"

  if [ "$dry" = true ]; then
    git diff --cached > "$tmp/diff.txt"
    echo "DRY RUN: nothing is committed, pushed or opened."
    echo "Branch: $branch"
    echo "Base:   $base"
    echo "Title:  $title"
    echo "Files:"
    untrusted "$tmp/files.txt"
    echo "Diff:"
    untrusted "$tmp/diff.txt"
    echo "Pull request body:"
    untrusted "$body"
    {
      echo "## Agent PR Workflow: dry run"
      echo
      echo "Nothing was committed, pushed or opened. The pull request would be:"
      echo
      echo "- branch \`$branch\` into \`$base\`"
      echo "- title: $title"
      echo
      echo "### Diff"
      echo
      echo '```diff'
      sed "s/\`\`\`/\`$ZW\`\`/g" "$tmp/diff.txt" | head -c 30000
      echo '```'
      echo
      echo "### Body"
      echo
      cat "$body"
    } | summary
    [ -n "${GITHUB_OUTPUT:-}" ] && echo "branch=$branch" >> "$GITHUB_OUTPUT"
    return 0
  fi

  : "${COMMIT_BOT:?}"
  [[ "$COMMIT_BOT" =~ ^[A-Za-z0-9][-A-Za-z0-9]*\[bot\]$ ]] || refuse "COMMIT_BOT is not a bot login."
  local bot_id
  bot_id=$(gh api "users/${COMMIT_BOT/\[bot\]/%5Bbot%5D}" | jq -r '.id // empty')
  [[ "$bot_id" =~ ^[0-9]+$ ]] || refuse "Could not look up the bot user $COMMIT_BOT."
  git -c user.name="$COMMIT_BOT" -c user.email="$bot_id+$COMMIT_BOT@users.noreply.github.com" \
    commit --quiet --no-verify -m "$title" -m "Requested by $IN_REQUESTER through the Agent PR Workflow${RUN_URL:+ ($RUN_URL)}."
  # gh supplies GH_TOKEN to git for this one push; nothing is stored.
  if ! git -c credential.helper= -c 'credential.helper=!gh auth git-credential' \
      push --quiet origin "HEAD:refs/heads/$branch" > "$tmp/push.txt" 2>&1; then
    refuse "Could not push the branch $branch." "$tmp/push.txt"
  fi
  local url
  if ! gh api -X POST "repos/$GH_REPO/pulls" -f "title=$title" -f "head=$branch" -f "base=$base" \
      -F "body=@$body" > "$tmp/pr.json" 2> "$tmp/gh.err"; then
    if [ "${TOKEN_MODE:-}" = github-token ] && grep -q 'not permitted to create or approve pull requests' "$tmp/gh.err"; then
      # The repo setting "Allow GitHub Actions to create and approve pull
      # requests" is off. Keep the branch; a person opens the PR (which also
      # starts agents-ci, unlike a GITHUB_TOKEN PR).
      local compare="$server/$GH_REPO/compare/$base...$branch?expand=1"
      echo "::error title=agent-pr: open the pull request by hand::GitHub Actions may not create pull requests on this repo. The branch $branch is pushed: open $compare with the title and body below, or use the agent-pr-writer App."
      echo "Title: $title"
      untrusted "$body"
      {
        echo "## Agent PR Workflow: branch pushed, pull request not opened"
        echo
        echo "GitHub Actions may not create pull requests on this repo (the setting *Allow GitHub Actions to create and approve pull requests* is off)."
        echo "Open [the pull request]($compare) from \`$branch\` into \`$base\` by hand, titled \`$title\`, with this body:"
        echo
        echo '````markdown'
        cat "$body"
        echo '````'
      } | summary
      [ -n "${GITHUB_OUTPUT:-}" ] && echo "branch=$branch" >> "$GITHUB_OUTPUT"
      exit 1
    fi
    git -c credential.helper= -c 'credential.helper=!gh auth git-credential' \
      push --quiet origin --delete "$branch" > /dev/null 2>&1 || true
    refuse "Could not open the pull request; the branch was deleted again." "$tmp/gh.err"
  fi
  url=$(jq -r '.html_url // empty' "$tmp/pr.json")
  echo "Opened $url from $branch into $base."
  {
    echo "## Agent PR Workflow: opened $url"
    echo
    echo "\`$title\` from \`$branch\` into \`$base\`, requested by \`$IN_REQUESTER\`."
  } | summary
  if [ -n "${GITHUB_OUTPUT:-}" ]; then
    echo "branch=$branch" >> "$GITHUB_OUTPUT"
    echo "pr_url=$url" >> "$GITHUB_OUTPUT"
  fi
}

case "${1:-}" in
  authorize) authorize ;;
  open) open_pr ;;
  *) echo "usage: $0 authorize|open (inputs in the environment; see the header)" >&2; exit 2 ;;
esac
