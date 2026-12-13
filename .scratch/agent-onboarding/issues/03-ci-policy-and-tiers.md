# 03: CI for agent pull requests: path guard, render diff, Risk Tier, auto-merge

**What to build:** The required checks on pull requests that touch `agents/**`:
1. The path guard: the PR changes nothing outside `agents/**`, and only one team's folder.
2. `agentspec validate`.
3. `helm template` plus `kubeconform`, with the rendered diff against `main` posted as a PR comment.
4. `agentspec tier`, which applies the `low-risk` or `needs-platform-review` label with its reasons and enables auto-merge for `low-risk`.
5. A check that the generated `catalog-info.yaml` is up to date (`agentspec catalog-info`).

Branch protection on `main` requires these checks and CODEOWNER review.

**Blocked by:** 01, 02

**Status:** not started

- [ ] A read-only agent PR is labelled `low-risk` and auto-merges on green checks
- [ ] Each tier rule (write tool, write external service, foreign `keyRef`, budget over cap, `byo` runtime, unapproved external skill) has a test that flips the tier, and the PR comment names the reason
- [ ] A `needs-platform-review` PR cannot merge without a DevOps approval
- [ ] A PR touching `agents/**` and any other path (including CODEOWNERS) fails the path guard, and so does a PR touching two teams' folders
- [ ] An Agent Spec naming an unregistered team fails validation
- [ ] Deleting your own agent's folder is `low-risk`
- [ ] Team A cannot approve a change under `agents/<team-b>/`
