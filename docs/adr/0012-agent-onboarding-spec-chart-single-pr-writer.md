# Developers onboard agents through an Agent Spec, one platform chart, and one PR-writing workflow

Developers at scale must onboard their own kagent agents as code, without learning kagent's alpha CRDs and without DevOps hand-writing every agent. Three decisions, taken together:

1. **The Agent Spec is the contract.** A small platform-owned file (`agents/<team>/<agent>/agent.yaml`, with a JSON Schema) is the only thing developers write. They pick MCP servers, external services and runtimes by name from a Catalog that only DevOps curates. Generated kagent resources are never edited by hand.
2. **One `kagent-agent` Helm chart, rendered by Argo CD.** An ApplicationSet makes one Application per Agent Spec. When kagent's API changes again (it already moved from `kagent.dev/v1alpha2` to `api.kagent.dev/v1alpha3`), DevOps changes the chart once and no Agent Spec changes.
3. **The Agent PR Workflow is the only automated writer of `agents/**`.** Backstage (*New*, *Edit*, *Decommission*) and the later builder agent dispatch it. They never write files themselves. Validation and Risk Tier logic live in one `agentspec` CLI used by CI, the workflow and the builder.

A CI-computed Risk Tier decides review. Read-only agents within the defaults auto-merge. Anything with a write tool, a write external service, a foreign key path, an over-cap budget, a `byo` runtime or an unapproved external skill needs a DevOps CODEOWNER.

## Considered Options

- **Developers write kagent CRDs directly:** exposes alpha API churn to every developer, and leaves no single place to apply policy.
- **Generated CRDs committed in the PR:** noisy diffs, drift between the Agent Spec and the YAML, and every chart change becomes a mass PR.
- **A custom operator (an `AgentClaim` CRD):** another controller to own, and the reviewable artifact is a CR instead of a file in git.
- **Backstage `publish:github:pull-request` writing files directly:** create-only in practice (deletes and stale-edit checks are awkward), and puts PR logic in Backstage plugin code instead of the repo.
- **A custom portal, or a commercial IDP (Port, Cortex):** a custom portal rebuilds login, catalog and forms. Commercial IDPs break the permissive-licensing rule and send corporate metadata out.
- **Always require DevOps approval:** safe, but makes DevOps the bottleneck for agents that can't change anything.

## Consequences

- Backstage can only dispatch the workflow. A separate GitHub App, used only by the workflow, writes branches and PRs.
- PRs from Backstage are authored by a bot. The requester is recorded in the PR body, and CODEOWNERS still controls approval.
- All agents share the `kagent` namespace in v1. Team isolation for keys rests on CI's `keyRef` path check plus OpenBao/Vault policies, isolation for edits rests on CODEOWNERS lines DevOps adds when a team is registered (agent PRs never touch CODEOWNERS), and an `agents` Argo AppProject limits agent Applications to a short list of resource kinds in `kagent`.
- Budgets are declared and observed, not enforced, until LLM traffic goes through agentgateway.
- Platform agents (Coder, Specialists, Holmes) stay outside `agents/`.
