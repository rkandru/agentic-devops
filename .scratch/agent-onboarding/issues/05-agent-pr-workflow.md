# 05: The Agent PR Workflow, the single automated writer of `agents/**`

**What to build:** `.github/workflows/agent-pr.yaml`, triggered by `workflow_dispatch`. Inputs: `op` (`create`, `update` or `delete`), `team`, `agent`, the Agent Spec as JSON, the prompt, the requester, and `base_sha`. It:
1. runs `agentspec validate`
2. writes or deletes the folder
3. regenerates `catalog-info.yaml`
4. opens a PR from `agent/<team>-<agent>-<op>-<short-id>` whose body names the requester

It authenticates as its own `agent-pr-writer` GitHub App, limited to this repo's contents and pull requests. The key is held only as an Actions secret. It accepts dispatches only from the Backstage App's bot or the builder's bot (`github.actor`). Every input is untrusted: inputs go through env vars and files, never `${{ }}` inside `run:`, and `team` and `agent` are pattern-checked before they reach a path.

**Blocked by:** 03

**Status:** built and live-tested on the homelab (2026-12-14, base `feat/agent-onboarding`). Not yet run with the `agent-pr-writer` App: the App does not exist yet. The tests used the `GITHUB_TOKEN` fallback, and a person opened each PR (see Known gaps).

- [x] Each op opens the right PR, and that PR passes the ticket 03 checks. Create #16, update #17 (diff: only `monthlyBudgetUsd: 5` → `7`), delete #18. Each had agent-checks, agent-report and agent-platform-review green and was labelled `low-risk`, then squash-merged into `feat/agent-onboarding`. The workflow pushed each branch, and a person opened each PR with the workflow's title and body, because this repo does not let Actions create PRs (Known gaps).
- [x] A stale `base_sha` refuses and opens nothing: run 49683766189, *"The agent changed since you opened the form"* (blob 535d310… vs 64e5b31…)
- [x] Create of an existing agent refuses: run 49347611702, *"agent demo/t05-create already exists"*
- [x] An invalid Agent Spec refuses with agentspec's messages: run 49683916079 (`spec.runtime: runtime "nope" is not in the Catalog`, `tool "drop_everything" does not exist on MCP server grafana-mcp`)
- [x] Another actor is refused: run 49181789780 (`rkandru` with the allowlist set to a dummy bot, refused in `authorize` before any token). Both `github.actor` and `github.triggering_actor` must be on the list, so a human re-running a bot's run is refused too (test).
- [x] Shell metacharacters and `../` are refused or written literally, never executed. Live: `agent=../x` (run 49684084437) and `agent=$(touch /tmp/pwned)` (run 49684211062) were refused in `authorize`. `scripts/agent-pr/test.sh` covers every input (`team`, `agent`, `requester`, `base_branch`, `op`, `base_sha`, `dry_run`): hostile names are refused, and hostile prompt and description text is written byte for byte. A canary file that any executed input would create never exists, and every workflow command in the output is one of ours (input-derived text sits inside `::stop-commands::`). `specwrite_test.go` covers the same at the Go level.
- [x] Dry run prints the branch, files, diff and PR body without writing: run 49221970384

## Built

- `agentspec write` (`src/agentspec/specwrite`, `cmd/agentspec/write_cmd.go`):
  - checks the names (DNS label, at most 63) before any path use; writes through `os.Root`; refuses a symlinked folder
  - update/delete compare `base_sha` with the git blob SHA of `agent.yaml`; create refuses an existing folder
  - fills `apiVersion`, `kind`, `metadata.name`/`team` and `spec.prompt` when absent
  - deterministic YAML: keys in the JSON Schema's order (read from the schema itself). On update, unchanged keys keep their place, comments and flow style, so Backstage sending a spec back unchanged reproduces every hand-written spec byte for byte. The one exception: yaml.v3 quotes a URL inside a flow map.
  - Tests: `specwrite_test.go`, `write_cmd_test.go`.
- `scripts/agent-pr/agent-pr.sh` (`authorize`, `open`) and `scripts/agent-pr/test.sh` (fixture repo, local bare origin, fake `gh`; 618 assertions).
- `.github/workflows/agent-pr.yaml`:
  - jobs `authorize` → `open-pr` (App) or `open-pr-github-token` (`AGENT_PR_TOKEN_MODE=github-token`)
  - actions pinned by SHA; `permissions: {}` and least privilege per job; inputs only through env
  - `agentspec` built from the workflow's own commit; `base_branch` checked out as data
  - concurrency per team/agent; refuses while an agent PR for the same agent is open
- `scripts/agent-pr-writer-app-wizard.sh` (not run): pre-filled App registration URL, key read from the `.pem` straight into `gh secret set` (never printed), App ID variable, install on this repo only, dispatcher allowlist, `AGENT_PR_BOTS`.
- `docs/runbooks/agent-pr-workflow.md`: the input contract, refusals, tokens, variables, dispatch from a branch, homelab testing.

## Dispatching from a non-default branch

An unregistered workflow (only on `feat/agent-onboarding`) returns 404 when dispatched. The workflow therefore has a `push` trigger limited to that branch and its own path, and its jobs skip on push. The first push registered it. After that, dispatch by file name or ID with `ref=feat/agent-onboarding` works (`gh workflow run agent-pr.yaml --ref feat/agent-onboarding`, `POST .../workflows/agent-pr.yaml/dispatches`). Nothing on `main` was needed. Drop the trigger after the merge to `main`.

## Known gaps

- **No App yet.** The user runs `scripts/agent-pr-writer-app-wizard.sh`, then sets `AGENT_PR_DISPATCHERS` to the Backstage App's bot (ticket 08) and the builder's bot (ticket 09).
- **GITHUB_TOKEN fallback:** this repo's setting *Allow GitHub Actions to create and approve pull requests* is off (left unchanged), so GitHub refuses the PR (HTTP 403). The run keeps the branch and prints a compare link, the title and the body, and a person opens the PR. A PR that `GITHUB_TOKEN` did open would not start agents-ci either. Both go away with the App.
- **The dispatcher gets no result** (`workflow_dispatch` is fire-and-forget). Ticket 08 should find the run by `run-name` (`agent-pr <op> <team>/<agent>`), or find the PR by its body marker `<!-- agent-pr:agents/<team>/<agent> -->`.
- The live test PRs #16-#18 left three squash commits on `feat/agent-onboarding` (create, update, delete of `demo/t05-create`); they cancel out. Test variables were removed afterwards; the repo has no variables again.
