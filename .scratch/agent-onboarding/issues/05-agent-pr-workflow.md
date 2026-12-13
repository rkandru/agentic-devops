# 05: The Agent PR Workflow, the single automated writer of `agents/**`

**What to build:** `.github/workflows/agent-pr.yaml`, triggered by `workflow_dispatch`. Inputs: `op` (`create`, `update` or `delete`), `team`, `agent`, the Agent Spec as JSON, the prompt, the requester, and `base_sha`. It:
1. runs `agentspec validate`
2. writes or deletes the folder
3. regenerates `catalog-info.yaml`
4. opens a PR from `agent/<team>-<agent>-<op>-<short-id>` whose body names the requester

It authenticates as its own `agent-pr-writer` GitHub App, limited to this repo's contents and pull requests. The key is held only as an Actions secret. It accepts dispatches only from the Backstage App's bot or the builder's bot (`github.actor`). Every input is untrusted: inputs go through env vars and files, never `${{ }}` inside `run:`, and `team` and `agent` are pattern-checked before they reach a path.

**Blocked by:** 03

**Status:** not started

- [ ] Each op opens the right PR, and that PR passes the ticket 03 checks
- [ ] `update` or `delete` with a stale `base_sha` refuses with "the agent changed since you opened the form" and opens nothing
- [ ] `create` for an agent that already exists refuses
- [ ] An invalid Agent Spec refuses with `agentspec`'s messages and opens nothing
- [ ] A dispatch from any other actor (a human with repo write access, for example) is refused
- [ ] A `team`, `agent` or prompt containing shell metacharacters or `../` is refused or written literally, and never executed. A test covers this
- [ ] A dry-run input prints the branch, files and PR body without writing
