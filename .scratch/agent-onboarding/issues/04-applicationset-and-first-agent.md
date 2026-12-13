# 04: ApplicationSet, one Argo Application per agent, and the first hand-written agent

**What to build:** Turn on the ApplicationSet controller in `talos-homelab` (`argocd/values.yaml`). Add an `agents` ApplicationSet with a git files generator over `agents/*/*/agent.yaml` in `agentic-devops`, making one Application `agent-<team>-<agent>` per agent in the `kagent` namespace, rendered by the chart, with prune and selfHeal on. Every agent Application belongs to an `agents` AppProject:
- destination: `kagent` only
- namespaced allowlist: `Agent`, `ModelConfig`, `ConfigMap`, `ExternalSecret`, `Job`
- no cluster-scoped kinds
- source: `agentic-devops` only

Then onboard one real read-only agent by hand-writing its Agent Spec and going through CI.

**Blocked by:** 01, 02

**Status:** not started

- [ ] Merging a new Agent Spec creates its Application, and the kagent `Agent` becomes Ready
- [ ] The agent answers in the kagent UI with only its allowlisted tools
- [ ] Changing the Agent Spec (e.g. dropping a tool) changes the live Agent after sync
- [ ] Deleting the folder removes the Application and every resource it rendered
- [ ] A chart change that renders a `Role`, a `Deployment` or an object in another namespace is refused by the AppProject (tested by a temporary fixture agent)
- [ ] A broken Agent Spec that somehow reached `main` degrades only its own Application
