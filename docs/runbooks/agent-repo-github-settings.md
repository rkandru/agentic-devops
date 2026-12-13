# Agent repo GitHub settings: merge gating for agent pull requests

How agent pull requests (`agents/**`) are checked, labelled and merged (Agent Onboarding ticket 03, ADR 0012), and the GitHub settings that make it binding. The design is for the company's GitHub Enterprise. The homelab runs the same workflows with less enforcement.

## What runs on a pull request

`.github/workflows/agents-ci.yaml` runs on every pull request (`pull_request`, never `pull_request_target`) and on every review:

| Job (check name) | Permissions | Does |
|---|---|---|
| `agent-checks` | `contents: read` | path guard (`agentspec paths`), `agentspec validate`, `helm template` + `kubeconform` against `schemas/`, the rendered diff against the base, `agentspec tier`, `agentspec catalog-info --check`; `agentspec teams` when `catalog/teams.yaml` or `CODEOWNERS` change. Fails if any check fails. Writes the PR comment as an artifact. On a PR touching neither `agents/` nor team files it finishes in seconds. |
| `agent-report` | `pull-requests: write`, `issues: write`; no checkout | posts the artifact as **one sticky comment** (updated on every push) and sets the label `low-risk` or `needs-platform-review`, removing the other. |
| `agent-platform-review` | `pull-requests: read` | passes for `low-risk`. For `needs-platform-review` it fails until DevOps approves the head commit. DevOps are the owners of the `CODEOWNERS` file in the base, or the logins in `DEVOPS_REVIEWERS`. |
| `agent-merge` | `contents: write`, `pull-requests: write` | only when `AGENT_AUTOMERGE=pr-token` (the homelab). It merges a green `low-risk` PR with `GITHUB_TOKEN` (squash) and deletes the branch. |

`.github/workflows/agents-merge.yaml` (`workflow_run` after `agents-ci`, only when `AGENT_AUTOMERGE=app`) is the company's merge job. It runs as the merge-bot GitHub App.

`agent-platform-review` is needed because a team's `CODEOWNERS` line is `/agents/<team>/ @<team> @<DevOps>`, and any one listed owner satisfies code-owner review. Code-owner review alone would therefore let a team approve its own write-tool agent. The check adds the DevOps requirement for `needs-platform-review` only.

A low-risk PR merges unreviewed, so both merge jobs also require the author to be in the owning team (the team's `githubTeam` from `catalog/teams.yaml`) or a bot listed in `AGENT_PR_BOTS` (the Agent PR Workflow's App, which checks the requester itself). Otherwise the PR waits for a normal code-owner review, and a comment says why. This keeps "team A cannot change team B's agents" true even for unreviewed merges.

## Company design (GitHub Enterprise)

1. **Create the merge-bot GitHub App** (e.g. `agent-merge-bot`), installed on this repo only, with these permissions:
   - Repository: Contents read/write, Pull requests read/write, Checks read
   - Organization: Members read (for the team-membership check)

   It has no webhook. Its private key goes into the repo secret `AGENT_MERGE_APP_KEY`, and nowhere else.
2. **Apply the ruleset** with `scripts/github-agent-rules.sh --repo <org>/<repo> --app-id <id> --devops "<devops logins>" [--pr-bots "<agent-pr-writer bot login>"]`. It dry-runs unless you pass `--apply`. On the default branch the ruleset sets:
   - pull requests only, squash only, no force push or deletion
   - one approval, with code-owner review required, stale approvals dismissed and approval of the last push required
   - required checks `agent-checks` and `agent-platform-review`, from GitHub Actions only
   - bypass: the merge-bot App only (always)

   `--admin-bypass` also lets repo admins merge through a PR. Leave it off at the company.

   The script also sets the variables `AGENT_AUTOMERGE=app`, `AGENT_MERGE_APP_ID`, and optionally `DEVOPS_REVIEWERS` and `AGENT_PR_BOTS`.
3. **Set the key:** `gh secret set AGENT_MERGE_APP_KEY --repo <org>/<repo> < key.pem`.

**Why the bypass actor.** Native auto-merge waits for every ruleset requirement, including code-owner review, so a low-risk PR would never merge by itself. Only an actor on the bypass list can merge a PR that has no review. The App is that actor, and only `agents-merge.yaml` holds its key.

**Why `workflow_run`, not a job in `agents-ci`.** A `pull_request` workflow runs the PR's own copy of the workflow file. Any developer who can push a branch could rewrite a merge job there to use the App's key and merge anything past the ruleset. `workflow_run` runs `agents-merge.yaml` from the default branch only. That job never executes the PR's code. It:
- reads the changed paths from the API
- repeats the path guard with default-branch `agentspec`. A PR that passes the guard cannot have changed the workflows, so the `agents-ci` run it waits for was the default branch's own.
- checks out the PR's files as data and repeats the Risk Tier against the default branch's Catalog
- checks that every other check run on the commit is green
- checks the author's team membership
- merges with `sha=<head>`, so a later push is never merged unchecked

GitHub only runs `workflow_run` workflows that are on the default branch, so this path starts working once the files are merged to `main`.

`agent-platform-review` reads the DevOps list as logins. If DevOps is a GitHub team (`@org/devops` in `CODEOWNERS`), set `DEVOPS_REVIEWERS` to its members' logins, because `GITHUB_TOKEN` cannot read team membership. If your GitHub Enterprise has the ruleset "required reviewers" rule (a team required to approve changes to file patterns), requiring the DevOps team for `agents/**` does the same job natively. Low-risk PRs still merge through the bypass.

## Homelab (`rkandru/agentic-devops`: private repo, free plan)

Branch protection and rulesets return HTTP 403 on a private repo on the free plan. So GitHub cannot enforce required checks, code-owner review or native auto-merge, and `agents-merge.yaml` cannot run before it is on `main`. What works:
- Every check runs, and the sticky comment, the label and `agent-platform-review` all show up on the PR.
- With the repo variable `AGENT_AUTOMERGE=pr-token`, `agent-merge` merges a green `low-risk` PR using the workflow's `GITHUB_TOKEN` in place of the App. This adds no power, because anyone who can push a branch here can already merge. Turn it on with `gh variable set AGENT_AUTOMERGE --body pr-token --repo rkandru/agentic-devops`, and off by deleting the variable.
- `needs-platform-review` PRs get the label, the reasons and a red `agent-platform-review`, but nothing stops a merge. The only owner, `rkandru`, cannot approve his own PRs, so the check stays red until he merges them himself.

To enforce on the homelab, either upgrade the account to GitHub Pro (rulesets on private repos) or make the repo public. Then run the script with `--admin-bypass` (a single-user repo needs admin merges for its own `needs-platform-review` PRs) and switch `AGENT_AUTOMERGE` to `app`.

## Repo variables and secrets

| Name | Kind | Used by | Value |
|---|---|---|---|
| `AGENT_AUTOMERGE` | variable | both workflows | unset or `off`: no auto-merge; `pr-token`: the `agent-merge` job (homelab); `app`: `agents-merge.yaml` (company) |
| `AGENT_MERGE_APP_ID` | variable | `agents-merge.yaml` | the merge-bot App's ID |
| `AGENT_MERGE_APP_KEY` | secret | `agents-merge.yaml` | the merge-bot App's private key |
| `DEVOPS_REVIEWERS` | variable | `agent-platform-review` | DevOps logins, space-separated. Default: the user owners of `CODEOWNERS` |
| `AGENT_PR_BOTS` | variable | both merge jobs | bot logins whose PRs count as from the owning team (the Agent PR Workflow's App, ticket 05) |

## Developer view

- The comment lists the checks, the Risk Tier with every reason (or the rules that held), warnings such as git skills that kagent alpha16 cannot load, the outputs of failed checks, and the rendered objects as a diff against the base.
- Regenerate `catalog-info.yaml` with `go -C src/agentspec run ./cmd/agentspec catalog-info --repo ../.. --write agents/<team>/<agent>`. Render locally with `... render --repo ../.. agents/<team>/<agent>`, and check the tier with `... tier --repo ../.. agents/<team>/<agent>`.
