# 03: CI for agent pull requests: path guard, render diff, Risk Tier, auto-merge

**What to build:** The required checks on pull requests that touch `agents/**`:
1. The path guard: the PR changes nothing outside `agents/**`, and only one team's folder.
2. `agentspec validate`.
3. `helm template` plus `kubeconform`, with the rendered diff against `main` posted as a PR comment.
4. `agentspec tier`, which applies the `low-risk` or `needs-platform-review` label with its reasons and enables auto-merge for `low-risk`.
5. A check that the generated `catalog-info.yaml` is up to date (`agentspec catalog-info`).

Branch protection on `main` requires these checks and CODEOWNER review.

**Blocked by:** 01, 02

**Status:** done on the homelab, live-tested (PRs #7-#13); merge gating is enforceable only once the repo has rulesets (see Known gaps)

- [x] A read-only agent PR is labelled `low-risk` and auto-merges on green checks (#7: labelled, merged by `agent-merge` into `feat/agent-onboarding`, branch deleted)
- [x] Each tier rule (write tool, write external service, foreign `keyRef`, budget over cap, `byo` runtime, unapproved external skill) has a test that flips the tier, and the PR comment names the reason (`tier/tier_test.go` `TestEachRuleFlipsTheTier`; live: #8 over-budget, #9 byo + foreign keyRef + unapproved skill. Write tool and write service are unit tests only: the real Catalog has no write entries)
- [ ] A `needs-platform-review` PR cannot merge without a DevOps approval (built: `agent-platform-review` stays red until DevOps approves the head commit, live on #8; binding only with the ruleset from `scripts/github-agent-rules.sh`, which the free private repo cannot have)
- [x] A PR touching `agents/**` and any other path (including CODEOWNERS) fails the path guard, and so does a PR touching two teams' folders (#10 agents + CODEOWNERS, which also failed `agentspec teams`; #11 demo + platform)
- [x] An Agent Spec naming an unregistered team fails validation (#12, plus tier reason `unregistered-team`)
- [x] Deleting your own agent's folder is `low-risk` (#13: labelled, merged, removed #7's agent)
- [ ] Team A cannot approve a change under `agents/<team-b>/` (design: CODEOWNERS team lines + required code-owner review in the ruleset; both merge jobs also refuse to auto-merge a low-risk PR whose author is not in the owning team. Not testable here: one user, no enforcement)

## Built

- `agentspec` (`src/agentspec`) subcommands, each with table tests:
  - `paths`: the path guard. An agent change may touch only files directly in `agents/<team>/<agent>/`, all of one team.
  - `tier`: the Risk Tier of a change's paths, read from the tree after the change. Prints `low-risk` or `needs-platform-review`; `--format text|json|markdown`. Rules (stable `rule` ids in the JSON): `write-tool`, `write-external-service`, `foreign-key-ref`, `over-budget` (team `budgetCapUsd`, else `defaultBudgetCapUsd`; no declared budget is within the defaults), `byo-runtime` (name `byo`, or a Catalog runtime with `harnessType: byo` or `requiresReview`), `unapproved-external-skill`, plus conservative ones: `not-in-catalog`, `unregistered-team`, `unreadable-spec`, `path-guard`, `no-agent-folder`. A removed `agent.yaml` is a `delete`, which is low-risk. The JSON also lists the rules that held, warnings and the owning `githubTeam`s.
  - `teams`: `catalog/teams.yaml` against CODEOWNERS (GitHub's lookup order). Every team has exactly one `/agents/<team>/` line naming `@<githubTeam>` and DevOps (the owners of CODEOWNERS itself). No line under `agents/` is anything but `/agents/<team>/`, no later line overrides a team's line (a CODEOWNERS pattern matcher), and no `agents/<x>/` folder or line exists for an unregistered team. `--devops` prints DevOps.
  - `catalog-info`: the Backstage `Component` (type `ai-agent`, name `<team>-<agent>`, owner `group:<team>`, `dependsOn` `resource:<mcp server>` / `resource:<external service>`). Annotations: `argocd/app-name: agent-<team>-<agent>`, `backstage.io/source-location`, `backstage.io/edit-url`, `github.com/project-slug`, `platform.agentic/{agent-spec,kagent-agent,runtime}`. Generated from `agent.yaml` alone (repo URL from `catalog/skills.yaml` `repo`, branch `main`); `--write`, `--check`. `agents/demo/hello/catalog-info.yaml` is generated.
  - `render`: `helm template` exactly as the ApplicationSet's Argo source does.
- **Git skills (decision):** `validate` and `tier` print a *warning* on every git skill (kagent alpha16 cannot load one), and the PR comment shows it. It does not change the tier or fail validation. It is a platform defect, not a risk, and `skill-sources.yaml` has no approved commits, so any git skill is already `needs-platform-review`. Remove the warning (`tier.GitSkillsLoad`) once kagent fetches skills outside the golden runtime.
- `.github/workflows/agents-ci.yaml` (`pull_request` and `pull_request_review`; every action pinned by SHA; `permissions: {}` at the top and per job; event data only through `env`):
  - `agent-checks` (`contents: read`): guard, validate, render + `kubeconform -strict` against `schemas/`, the diff against the base (HEAD^1 of the merge commit), tier, catalog-info, and `teams` when `catalog/teams.yaml` or CODEOWNERS change. helm v4.1.0 and kubeconform v0.8.0 are downloaded with pinned sha256; Go uses the setup-go cache. About 35 s.
  - `agent-report` (`pull-requests`/`issues: write`, no checkout): one sticky comment, found by a marker and updated in place (#8 kept one comment across two pushes), and the label.
  - `agent-platform-review` (`pull-requests: read`): the DevOps gate.
  - `agent-merge` (`contents`/`pull-requests: write`, only with `AGENT_AUTOMERGE=pr-token`): squash-merges with `GITHUB_TOKEN`, pinned to the head SHA, after the author-in-team check, then deletes the branch.
- `.github/workflows/agents-merge.yaml`: the company merge (`AGENT_AUTOMERGE=app`, `workflow_run`, default-branch code only). It repeats the guard and tier on the PR's files as data, waits for every other check run, checks team membership, and merges as the bypass App. Not live-tested: `workflow_run` needs the file on `main`.
- `scripts/github-agent-rules.sh` (dry run by default, `--apply`): the ruleset (squash-only PRs, code-owner review, stale reviews dismissed, last-push approval, required `agent-checks` + `agent-platform-review` from GitHub Actions, merge-bot App as the only bypass, optional `--admin-bypass`) plus the repo variables. Not run against GitHub, only against a stub `gh`.
- `docs/runbooks/agent-repo-github-settings.md`: the jobs, the company design and why (bypass actor; `workflow_run` so a PR cannot steal the App key; why `agent-platform-review` exists), the homelab mode, and the variables.

Live test (base `feat/agent-onboarding`, 2026-12-13):

| PR | Change | Result |
|---|---|---|
| #7 | new read-only agent `demo/t03-lowrisk` | `low-risk`, all green, merged by `agent-merge` |
| #8 | over-budget agent ($500, then $75) | checks green, `needs-platform-review` (`over-budget`), `agent-platform-review` red, not merged; one comment updated in place; a review re-ran the gate |
| #9 | byo runtime + foreign keyRef + unapproved git skill | `needs-platform-review` with all three reasons and the git-skill warning; validate and render fail |
| #10 | agent prompt + CODEOWNERS `/agents/ghost/` | guard fails, `teams` fails, `needs-platform-review` |
| #11 | `agents/demo/` + `agents/platform/` | guard fails (2 teams) |
| #12 | `agents/nope/t03-x` | validate fails (unregistered), `unregistered-team` |
| #13 | delete `demo/t03-lowrisk` | `low-risk` (delete), merged |

#8-#12 are closed and every `test/ticket03-*` branch is deleted. `AGENT_AUTOMERGE` was set for the test and removed afterwards, so the repo has no variables again.

## Known gaps

- **No enforcement on the homelab:** on a private repo on the free plan, rulesets and branch protection return 403. Required checks, code-owner review and the DevOps gate are advisory: a `needs-platform-review` PR can be merged by hand. The user must choose GitHub Pro, a public repo, or label-only, then run `scripts/github-agent-rules.sh` (with `--admin-bypass` on a single-user repo).
- **Auto-merge is off:** enable it on the homelab with `gh variable set AGENT_AUTOMERGE --body pr-token --repo rkandru/agentic-devops`. At the company, create the merge-bot App and use `app`. `agents-merge.yaml` (company) is untested until it is on `main`.
- **Self-approval:** the homelab's only user cannot approve his own PRs, so `agent-platform-review` stays red on his `needs-platform-review` PRs.
- **DevOps as a GitHub team:** `agent-platform-review` and the homelab merge job read logins only (`GITHUB_TOKEN` cannot read team membership). At the company, set `DEVOPS_REVIEWERS`. The App-based merge job checks team membership with `members: read`.
- **Cross-team approval and non-owner authors:** these were not exercised (one GitHub user).
- **Forks:** the report and merge jobs need same-repo branches (a fork PR's `GITHUB_TOKEN` is read-only), which fits a company-internal repo.
- **Catalog changes:** a change to the Catalog or the chart does not re-render or re-tier existing agents. It goes through normal DevOps review.
- **Squash merges:** the test merges left two `test:` commits (#7, #13) on `feat/agent-onboarding`. They cancel out.
