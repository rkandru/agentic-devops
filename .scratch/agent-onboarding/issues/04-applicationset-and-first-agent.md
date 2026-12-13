# 04: ApplicationSet, one Argo Application per agent, and the first hand-written agent

**What to build:** Turn on the ApplicationSet controller in `talos-homelab` (`argocd/values.yaml`). Add an `agents` ApplicationSet with a git files generator over `agents/*/*/agent.yaml` in `agentic-devops`, making one Application `agent-<team>-<agent>` per agent in the `kagent` namespace, rendered by the chart, with prune and selfHeal on. Every agent Application belongs to an `agents` AppProject:
- destination: `kagent` only
- namespaced allowlist: `Agent`, `ModelConfig`, `ConfigMap`, `ExternalSecret`, `Job`
- no cluster-scoped kinds
- source: `agentic-devops` only

Then onboard one real read-only agent by hand-writing its Agent Spec and going through CI.

**Blocked by:** 01, 02

**Status:** built and verified live with a hand-applied Application. Two things wait on the user: applying the ApplicationSet, and a working default model key.

- [~] Merging a new Agent Spec creates its Application, and the kagent `Agent` becomes Ready: the Application the template generates for `agents/demo/hello` (applied by hand) synced, and `demo-hello` was Ready about 20 s later. Generation itself waits for the ApplicationSet to be applied (user-gated).
- [~] The agent answers in the kagent UI with only its allowlisted tools: the Agent is Ready and its tool allowlist follows the spec. A session reached the model and failed with `OpenAI API error: 401 Unauthorized` (platform default key, user must replace it).
- [x] Changing the Agent Spec (e.g. dropping a tool) changes the live Agent after sync: description, adding two tools then dropping one, and a prompt-only change. Each was live within about 15 s.
- [~] Deleting the folder removes the Application and every resource it rendered: deleting the Application removed its Agent and ConfigMap at once (resources finalizer). Folder deletion relies on the ApplicationSet (`applicationsSync: sync`), which is not applied yet.
- [x] A chart change that renders a `Role`, a `Deployment` or an object in another namespace is refused by the AppProject (tested by a temporary fixture agent)
- [x] A broken Agent Spec that somehow reached `main` degrades only its own Application: a ComparisonError on that Application only. Caveat: an *unparseable* `agent.yaml` also stops the ApplicationSet generating anything (see Known gaps).

## Built

- talos-homelab `apps/agents-project.yaml` (on `feat/agent-onboarding`, applied live): AppProject `agents`. Source is agentic-devops only; destination is in-cluster `kagent` only; `clusterResourceWhitelist: []`; the namespaced whitelist is exactly `Agent` and `ModelConfig` (`api.kagent.dev`), `ConfigMap`, `ExternalSecret` (`external-secrets.io`) and `Job` (`batch`, for ticket 07). The chart renders Agent, ConfigMap, ExternalSecret and ModelConfig today. `orphanedResources` is left off because `kagent` is shared and it would warn on everything. Sync wave -1.
- talos-homelab `apps/agents-applicationset.yaml` (on `feat/agent-onboarding`, **not applied**):
  - git files generator over `agents/*/*/agent.yaml` at `feat/agent-onboarding`; `goTemplate` with `missingkey=error`;
  - `agent-<team>-<agent>` named from `path.segments` (never from file content); the prompt path comes from `dig "spec" "prompt" "prompt.md"`;
  - project `agents`; automated prune, selfHeal and retry; `FailOnSharedResource=true`; resources finalizer;
  - `applicationsSync: sync` and `preserveResourcesOnDeletion: false`, plus `Prune=false,Delete=false` sync-options so root can never cascade-delete every agent.
  - The template was rendered locally with Helm's sprig engine for `prompt.md`, `system.md` and a missing `prompt`.
- **The ApplicationSet controller was already on.** argo-cd chart 10.1.2 always deploys it (its README says so), and `argocd-applicationset-controller` v3.4.4 has been Ready for 156 days. `applicationSet.enabled: false` was a no-op. talos-homelab PR #2 to `main` (unmerged) and `feat/agent-onboarding` remove the dead key; `helm template` output is byte-identical.
- Live: Application `agent-demo-hello`, applied by hand exactly as the template renders it, plus the handover label `platform.agentic/handover: ticket-04-manual`. Synced/Healthy; Agent `demo-hello` Ready.
- `docs/runbooks/agents-argocd.md`: how an agent becomes an Application, the AppProject, debugging, scaling.

Evidence (2026-12-13, Argo CD v3.4.4, kagent 1.0.0-alpha16):
- Updates: description change, then grafana-mcp tools `[check_datasources_health, generate_deeplink]`, then `[check_datasources_health]`. The live `spec.template.inline.tools` followed each push within about 5-15 s of a refresh, and the Agent went `ActorTemplatePending` then Ready. A prompt-only change updated the ConfigMap, and kagent rebuilt the Agent by itself (generation unchanged, new `desiredRevision`, Ready). This closes ticket 01's open question. `agents/demo/hello/` was restored to its original content afterwards.
- AppProject refusal: a throwaway Application in project `agents` on branch `test/ticket04-refusal` (a copy of the chart plus a Role, a Deployment and a ConfigMap in `default`) got `namespace default is not permitted in project 'agents'`, `resource rbac.authorization.k8s.io:Role is not permitted in project agents` and `resource apps:Deployment is not permitted in project agents`. Nothing was created, not even the allowed Agent and ConfigMap. The throwaway and the branch were deleted.
- Broken specs: throwaway Applications for an unparseable `agent.yaml` and one missing `description` both showed `ComparisonError` (`failed to parse .../agent.yaml` and `spec.description is required`). `agent-demo-hello` stayed Synced and Ready. Throwaways and branch deleted.
- Shared objects: a second Application rendering `agents/demo/hello` failed with `Shared resource found: Agent/demo-hello is part of applications ...`. The Agent's tracking stayed with `agent-demo-hello`.
- Delete: `kubectl delete application agent-demo-hello` removed `agent/demo-hello` and `configmap/demo-hello-prompt` at once (0 left). The Application was then re-applied for handover.
- Model: `kagent agent session create --agent demo-hello` then `invoke` gave `TASK_STATE_FAILED`, `llm error response (code STREAM_ERROR): "OpenAI API error: 401 Unauthorized"`. The session was deleted afterwards.

## Known gaps

- **User step: apply the ApplicationSet.** Applying it live was blocked in auto mode, so generation, folder add and folder delete have not run for real. Either run `kubectl apply -f apps/agents-applicationset.yaml` (talos-homelab `feat/agent-onboarding`), or merge so root applies it. It adopts `agent-demo-hello` by name: the controller sets its ownerReference and replaces its labels (Argo CD v3.4.4 `createOrUpdateInCluster`, `SetControllerReference`). Check afterwards that the Application has `ownerReferences` naming ApplicationSet `agents` and no `platform.agentic/handover` label, then add a folder on a branch to see a new Application appear. No delete-before-handover is needed.
- **User step: the default model key** (`default-model-config`, Secret `kagent-openai`) returns 401, so "answers in the kagent UI" is unverified past reaching the model.
- An *unparseable* `agent.yaml` (or a template error) on the tracked branch makes the ApplicationSet controller return before touching any Application. No agent is created, updated by the ApplicationSet, or deleted until it is fixed. Existing agent Applications keep syncing from git, and the broken agent's own Application shows ComparisonError. If that blast radius is too large, the alternative is a git *directories* generator (`agents/*/*`) with the prompt file fixed to `prompt.md`. That is a schema change for ticket 01.
- No Argo health check for kagent `Agent` or `ModelConfig`: the Application reports Healthy while the Agent is `ActorTemplatePending` or `GoldenActorCrashed`. A Lua check (`resource.customizations.health.api.kagent.dev_Agent` in argocd values) would fix that. It also changes ticket 07, though: PostSync hooks run only after every resource is Healthy, so a never-Ready agent would never run the smoke hook or get its failure comment. Left for ticket 07 to decide.
- Ticket 07's smoke Job can't render its own ServiceAccount, Role or RoleBinding (all refused by the AppProject). It needs a platform-owned ServiceAccount (e.g. from `charts/agent-catalog`), or a whitelist change reviewed by DevOps.
- Deleting an Application whose sync is being refused hangs until its retrying operation ends. Terminate it first (runbook).
- `targetRevision`/`revision` are `feat/agent-onboarding` and must become `main` when the branches merge.
