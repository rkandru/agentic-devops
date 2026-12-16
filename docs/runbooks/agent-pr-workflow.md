# Agent PR Workflow: the only automated writer of `agents/**`

`.github/workflows/agent-pr.yaml` (Agent Onboarding ticket 05, ADR 0012). Backstage's *New / Edit / Decommission agent* templates (ticket 08) and the builder agent (ticket 09) dispatch it. It writes, updates or deletes `agents/<team>/<agent>/` and opens a pull request. The agents-ci checks then validate and tier that PR, and merge it if it is low-risk ([agent-repo-github-settings.md](agent-repo-github-settings.md)).

## What a dispatch does

1. **authorize** (`contents: read`, no other token): refuses unless `github.actor` **and** `github.triggering_actor` are in `AGENT_PR_DISPATCHERS`. Checking both means a human re-running a bot's run is refused too. It also checks every input's shape (below).
2. **open-pr**:
   - builds `agentspec` from the workflow's own commit, never from `base_branch` (that checkout is data only)
   - runs `scripts/agent-pr/agent-pr.sh open`:
     - refuses if the agent already has an open agent PR (a marker `<!-- agent-pr:agents/<team>/<agent> -->` in the PR body)
     - `agentspec write`: re-checks the names, compares `base_sha` with the git blob SHA of `agent.yaml`, and writes `agent.yaml` (keys in the schema's order; on update, unchanged keys keep their place, comments and style) and the prompt file, or deletes the folder
     - `agentspec validate`, then `agentspec catalog-info --write`, then `agentspec paths` (the CI path guard)
   - commits as the bot and pushes `agent/<team>-<agent>-<op>-<8 hex>`
   - opens the PR into `base_branch`. Its title is `Create|Update|Delete agent <team>/<agent>`, and its body names the requester, the op, the agent's link, the base commit, `base_sha`, the dispatcher, the run and the files.
   - with `dry_run: true`, prints the branch, files, diff and body (log and job summary) and stops. Every refusal check still runs.

A refusal ends the run red. The message goes in an `::error` annotation and in the job summary. Text derived from inputs (agentspec's messages) is printed only between `::stop-commands::` markers, so it cannot issue workflow commands. Nothing is pushed or opened.

## Inputs (the contract for Backstage and the builder)

| Input | Required | Accepted |
|---|---|---|
| `op` | yes | `create`, `update`, `delete` |
| `team` | yes | `^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`, at most 63; must be registered (`catalog/teams.yaml`) |
| `agent` | yes | same pattern; `<team>-<agent>` at most 63 |
| `spec_json` | create, update | the Agent Spec as one JSON object, validated against `schemas/agent-spec.schema.json`. `apiVersion`, `kind`, `metadata.name`, `metadata.team` and `spec.prompt` (`prompt.md`) are filled in if absent; values that are present must match |
| `prompt` | create, update | the prompt text, not empty; written literally (CRLF to LF, one trailing newline) to the file named by `spec.prompt` |
| `requester` | yes | Backstage user entity ref: `user:<namespace>/<name>` or `user:<name>` |
| `base_sha` | update, delete | 40-hex git blob SHA of `agents/<team>/<agent>/agent.yaml` when the form was opened (the `sha` of `GET /repos/{repo}/contents/{path}?ref=<base_branch>`) |
| `dry_run` | no | `true` / `false` (default `false`) |
| `base_branch` | no | a plain branch name (default `main`) |

Refusals (each tested in `scripts/agent-pr/test.sh`):
- an actor not on the allowlist
- a malformed input: a name with `..`, `/`, `$(…)`, a backtick, `;`, a space, uppercase or a newline is refused before it reaches a path
- create of an existing agent
- update or delete of a missing agent
- a stale `base_sha`: *"the agent changed since you opened the form"*
- an invalid Agent Spec, with agentspec's messages
- an empty prompt
- a `spec.prompt` that is not a `.md` file name
- no change at all
- an open agent PR for the same agent

`workflow_dispatch` is fire-and-forget: the dispatcher gets no result. To report back, find the run by `run-name` (`agent-pr <op> <team>/<agent>`), then read its conclusion and summary, or wait for the PR whose body carries the marker.

One run per agent at a time (`concurrency: agent-pr-<team>/<agent>`, not cancelled). A newer queued dispatch for the same agent replaces an older *pending* one (GitHub concurrency). The open-PR and `base_sha` checks refuse whatever such a race would produce.

## Tokens

| `AGENT_PR_TOKEN_MODE` | Job | Token | Notes |
|---|---|---|---|
| unset / `app` | `open-pr` | `agent-pr-writer` App: `actions/create-github-app-token`, contents + pull requests write, this repo | the design. A PR opened by an App starts agents-ci |
| `github-token` | `open-pr-github-token` | the job's `GITHUB_TOKEN` (`contents: write`, `pull-requests: write`) | homelab fallback. GitHub does not start workflows for PRs opened with `GITHUB_TOKEN`, so agents-ci must be started by a person (empty commit, or close and reopen). If the repo setting *Allow GitHub Actions to create and approve pull requests* is off (it is here), GitHub refuses the PR. The run then keeps the branch, prints a compare link, the title and the body, and fails, and a person opens the PR (which also starts agents-ci). |

**Create the App:** run `scripts/agent-pr-writer-app-wizard.sh` (browser steps prompted). It sets the variable `AGENT_PR_APP_ID`, the secret `AGENT_PR_APP_KEY` (read from the downloaded `.pem`, never printed), `AGENT_PR_DISPATCHERS`, and adds `<slug>[bot]` to `AGENT_PR_BOTS`. It also removes `AGENT_PR_TOKEN_MODE`. The App: Contents and Pull requests read/write, Metadata read, no webhook, installed on this repo only.

## Repo variables and secrets

| Name | Kind | Value |
|---|---|---|
| `AGENT_PR_DISPATCHERS` | variable | bot logins allowed to dispatch, separated by spaces or commas, e.g. `backstage-agents[bot] agent-builder[bot]`. Unset means every dispatch is refused |
| `AGENT_PR_TOKEN_MODE` | variable | unset (App) or `github-token` (homelab fallback) |
| `AGENT_PR_APP_ID` | variable | the agent-pr-writer App's ID |
| `AGENT_PR_APP_KEY` | secret | its private key |
| `AGENT_PR_BOTS` | variable | (ticket 03) add `agent-pr-writer[bot]`, so a low-risk PR it opens may auto-merge. The workflow itself checked the requester |

## Dispatching from a branch other than the default

GitHub accepts a `workflow_dispatch` only for a workflow it has registered. A workflow that exists only on a non-default branch is unregistered until it has run once there: dispatching it returned 404 ("not found on the default branch"). The workflow therefore also has a `push` trigger, limited to `feat/agent-onboarding` and its own path. The first push ran it (all jobs skip on `push`), which registered it. After that, `gh workflow run agent-pr.yaml --ref feat/agent-onboarding` and `POST /actions/workflows/agent-pr.yaml/dispatches` with `ref=feat/agent-onboarding` both work, by file name or ID. Backstage's `github:actions:dispatch` uses the same API (`workflowId: agent-pr.yaml`, `branchOrTagName: <ref>`). Drop the `push` trigger once the workflow is on `main`.

## Homelab testing

```bash
gh variable set AGENT_PR_DISPATCHERS --body "<your login>" --repo rkandru/agentic-devops    # temporary
gh variable set AGENT_PR_TOKEN_MODE --body github-token --repo rkandru/agentic-devops     # until the App exists
gh workflow run agent-pr.yaml --repo rkandru/agentic-devops --ref feat/agent-onboarding \
  -f op=create -f team=demo -f agent=my-agent -f base_branch=feat/agent-onboarding \
  -f spec_json='{"spec":{"description":"…","runtime":"kagent"}}' -f prompt='…' \
  -f requester=user:default/<you> -f dry_run=true
# afterwards
gh variable delete AGENT_PR_DISPATCHERS --repo rkandru/agentic-devops
gh variable delete AGENT_PR_TOKEN_MODE --repo rkandru/agentic-devops
```

Local tests: `scripts/agent-pr/test.sh` (fixture repo, local bare origin, fake `gh`; it includes hostile inputs checked against a canary file) and `go -C src/agentspec test ./...`.
