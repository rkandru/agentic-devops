# Runbook: self-service agents in Argo CD

Each Agent Spec under `agents/<team>/<agent>/` becomes one Argo CD Application,
`agent-<team>-<agent>`. That Application renders `charts/kagent-agent` into the
`kagent` namespace. The `agents` AppProject fences every such Application.

| What | Where |
|---|---|
| ApplicationSet `agents` | talos-homelab `apps/agents-applicationset.yaml` |
| AppProject `agents` | talos-homelab `apps/agents-project.yaml` |
| The chart | `charts/kagent-agent` (README there) |
| Inputs per agent | `agents/<team>/<agent>/agent.yaml`, its prompt file (`spec.prompt`, normally `prompt.md`), `catalog/skills.yaml` |
| Objects per agent (namespace `kagent`) | `Agent <team>-<agent>`, `ConfigMap <team>-<agent>-prompt`; with `spec.model` also `ExternalSecret` and `ModelConfig <team>-<agent>-model` |
| Argo CD | v3.4.4, chart argo-cd 10.1.2, namespace `argocd`; UI: `kubectl port-forward svc/argocd-server -n argocd 8080:443` |

## How an agent becomes an Application

```mermaid
flowchart LR
  PR["PR adds agents/team/agent/"] --> M["merged to the tracked branch"]
  M --> G["ApplicationSet git files generator<br/>agents/*/*/agent.yaml (polls every 3 min)"]
  G --> A["Application agent-team-agent<br/>project agents"]
  A --> H["helm template charts/kagent-agent<br/>+ agent.yaml + skills.yaml + prompt"]
  H --> P{"AppProject agents<br/>allows it?"}
  P -->|yes| K["Agent, ConfigMap, ...<br/>in kagent"]
  P -->|no| F["sync fails:<br/>not permitted in project"]
  K --> R["kagent builds the golden snapshot<br/>Agent Ready (about 15-20 s)"]
```

- **Generator.** A git files generator matches `agents/*/*/agent.yaml` on the tracked revision (`feat/agent-onboarding` until the branch merges, then `main`). There is one parameter set per file.
- **Names come from the path.** The template takes team and agent from `path.segments[1]` and `[2]`, never from the file's content. A crafted spec can't rename its Application or pick another project, repo or destination. (The generator also writes `path` after copying the file's keys, so a `path:` key in the file can't spoof it.) The only content value used is `spec.prompt`, read with `dig` and defaulting to `prompt.md`. The schema limits it to a bare `*.md` name.
- **Application.** `agent-<team>-<agent>` in project `agents`. Its Helm source is `path: charts/kagent-agent`, with `valueFiles: [../../agents/<team>/<agent>/agent.yaml, ../../catalog/skills.yaml]` and `fileParameters: [{name: promptText, path: ../../agents/<team>/<agent>/<spec.prompt>}]`. Sync is automated with prune and selfHeal, `FailOnSharedResource=true`, retry (5 attempts, 10 s doubling to 3 min) and `resources-finalizer.argocd.argoproj.io`. Labels: `platform.agentic/team`, `platform.agentic/agent`, `platform.agentic/managed-by: applicationset-agents`.
- **Update.** Any change to the spec, the prompt, `catalog/skills.yaml` or the chart is a new revision, and auto-sync applies it. Verified on 2026-12-13, all within about 15 s of a refresh:
  - changing `description` changed the live Agent;
  - adding two `grafana-mcp` tools and then dropping one changed `spec.template.inline.tools`;
  - a prompt-only change updated the ConfigMap, and kagent rebuilt the Agent on its own (generation unchanged, new `status.desiredRevision`, back to Ready).
- **Delete.** Removing the folder makes the generator stop producing the Application. `applicationsSync: sync` lets the ApplicationSet delete it, and the resources finalizer deletes every object it rendered. Deleting `agent-demo-hello` by hand removed its Agent and ConfigMap at once (2026-12-13).
- **Refresh now** instead of waiting for the 3-minute poll: `kubectl -n argocd annotate application agent-<team>-<agent> argocd.argoproj.io/refresh=normal --overwrite`. To regenerate the ApplicationSet (to pick up a new or deleted folder), annotate the ApplicationSet the same way.

### The ApplicationSet's own lifecycle

- `preserveResourcesOnDeletion: false` makes folder deletion clean up. It also means **deleting the ApplicationSet deletes every agent**. The manifest therefore carries `argocd.argoproj.io/sync-options: Prune=false,Delete=false`, so root never prunes or cascades it away. To retire it and keep the agents: `kubectl -n argocd delete applicationset agents --cascade=orphan`.
- The ApplicationSet adopts an existing Application with the same name (it sets its controller `ownerReference` and replaces its labels and annotations). The resources tracked under that name don't churn. That is how the hand-applied `agent-demo-hello` (label `platform.agentic/handover: ticket-04-manual`) is taken over: once adopted, the label disappears and `ownerReferences` names ApplicationSet `agents`.

## How the AppProject protects the cluster

AppProject `agents`:

| Field | Value | Stops |
|---|---|---|
| `sourceRepos` | `https://github.com/rkandru/agentic-devops.git` only | rendering from another repo |
| `destinations` | in-cluster server, namespace `kagent` only | objects in any other namespace |
| `clusterResourceWhitelist` | empty | every cluster-scoped kind (ClusterRole, CRD, Namespace, webhooks, ...) |
| `namespaceResourceWhitelist` | `api.kagent.dev` `Agent` and `ModelConfig`, core `ConfigMap`, `external-secrets.io` `ExternalSecret`, `batch` `Job` (ticket 07's PostSync smoke hook) | everything else namespaced: Role, RoleBinding, ServiceAccount, Secret, Deployment, Pod, Service, NetworkPolicy, RemoteMCPServer, Harness, EgressPolicy, ... |

The ESO-created Secret is not in the list, and doesn't need to be: ESO creates it with an ownerReference, and Argo never applies it.

Argo checks the whole rendered set before applying anything. One forbidden object fails the sync, and nothing from that render is applied, including the allowed objects. Verified on 2026-12-13 with a throwaway Application in project `agents`, pointed at a copy of the chart that also rendered a Role, a Deployment and a ConfigMap in `default`:

```
ConfigMap default/demo-t04-fixture-t04-elsewhere: SyncFailed namespace default is not permitted in project 'agents'
Role kagent/demo-t04-fixture-t04-role: SyncFailed resource rbac.authorization.k8s.io:Role is not permitted in project agents
Deployment kagent/demo-t04-fixture-t04-deploy: SyncFailed resource apps:Deployment is not permitted in project agents
```

No Agent, ConfigMap, Role or Deployment was created.

What the AppProject does **not** do:
- It does not stop a team overwriting another team's *allowed* object in `kagent`, for example by naming its Agent after someone else's. The chart derives every name from `<team>-<agent>`, CI checks that the spec's `metadata` matches its folder, and the template sets `FailOnSharedResource=true`, so Argo fails the sync instead of taking over an object another Application already manages. Verified on 2026-12-13: a second Application rendering `agents/demo/hello` got `Shared resource found: Agent/demo-hello is part of applications argocd/t04-shared-check and agent-demo-hello`, and the Agent kept its owner.
- `orphanedResources` is off on purpose: `kagent` is shared with kagent itself, the Catalog and the factory, so it would warn on every agent app.
- Ticket 07's smoke Job can't bring its own ServiceAccount, Role or RoleBinding (all refused). It must run as a ServiceAccount the platform creates outside the agent path (for example in `charts/agent-catalog`).
- Adding a kind to the whitelist is a talos-homelab change reviewed by DevOps. Do it only together with the chart change that needs it.

## Debugging an agent app that is not Synced/Healthy

Start in the Argo CD UI (filter by project `agents`, or label `platform.agentic/team=<team>`), or:

```sh
kubectl -n argocd get applications -l platform.agentic/managed-by=applicationset-agents
kubectl -n argocd get application agent-<team>-<agent> -o json \
  | jq '{sync: .status.sync.status, health: .status.health.status, conditions: .status.conditions,
         op: .status.operationState.message,
         failed: [.status.operationState.syncResult.resources[]? | select(.status != "Synced") | "\(.kind) \(.namespace)/\(.name): \(.message)"]}'
kubectl -n kagent get agent <team>-<agent> -o json | jq '.status.conditions[] | {type, status, reason, message}'
```

| Symptom | Meaning | Fix |
|---|---|---|
| Sync `Unknown`, condition `ComparisonError ... failed to execute helm template ... Error: <message>` | The spec doesn't render. The message names the cause, e.g. `spec.description is required`, `failed to parse .../agent.yaml: error converting YAML to JSON`, or a chart `fail` such as a foreign `keyRef`. Only this Application is affected. An existing agent keeps running its last good objects. | Fix the spec in a PR. Run `agentspec validate` locally (CI runs it too). |
| Sync `OutOfSync`, operation `one or more synchronization tasks are not valid`, resources `not permitted in project agents` | The chart rendered a kind or namespace outside the AppProject. | A chart bug, so DevOps fixes the chart. The app retries with backoff. **Deleting such an app hangs** while its sync is retrying: terminate the operation first (`argocd app terminate-op`, or `kubectl -n argocd patch application <name> --type merge -p '{"status":{"operationState":{"phase":"Terminating"}}}'`). |
| Synced/Healthy, but the Agent is `Ready=False` | Argo has no health check for kagent `Agent` yet, so it reports Healthy whatever the Agent's state. `ActorTemplatePending` is normal for about 15-20 s after every change. `GoldenActorCrashed` usually means a skill could not load (a private OCI image, or any `git` skill on alpha16). `ResolvedRefs`/`Compatible`/`Accepted` False means a missing Harness, RemoteMCPServer, EgressPolicy or ModelConfig, or a model the runtime can't use. | Read the Agent's conditions (above). Fix the spec or the Catalog. |
| ExternalSecret `SecretSyncedError` | The team's key is not at `spec.model.keyRef` (property `apiKey`), or OpenBao is sealed. | `docs/runbooks/openbao.md` |
| The Agent is Ready, but a session fails with `OpenAI API error: 401 Unauthorized` | The model key is bad (on 2026-12-13 this was the platform default `default-model-config`, Secret `kagent-openai`). | Replace the key; it is not an Argo problem. |
| A new folder gets no Application | The ApplicationSet has `ErrorOccurred=True`: `kubectl -n argocd get applicationset agents -o json \| jq '.status.conditions'`. One unparseable `agent.yaml` (the files generator parses every match), or a template error, **stops the whole ApplicationSet**. It creates, updates and deletes nothing until fixed (Argo CD v3.4.4 `applicationset_controller.go`, which returns before touching Applications). Existing agent Applications are untouched and keep syncing from git. | Fix or revert the bad `agent.yaml`. CI's schema check is meant to keep it out of the tracked branch. |

## Scaling notes

- **Generation cost.** Each reconcile lists the repo tree and reads every `agent.yaml` at the tracked revision. The repo-server caches by commit SHA, so cost grows with commits, not with agents. The default requeue is 3 minutes. Set `requeueAfterSeconds` on the git generator to poll less often, or add a GitHub webhook to the ApplicationSet controller (port 7000; needs exposing) so merges regenerate at once.
- **Application sync.** Every agent app polls the same repo and revision. The repo-server dedupes the `git ls-remote` and caches the Helm render per (revision, source, values), so 100 agents cost one fetch and about 100 small `helm template` runs per new commit. Any commit to the tracked branch, even outside `agents/`, re-renders every agent app. That's fine at tens of apps. Beyond a few hundred, raise `reposerver.parallelism.limit` and repo-server replicas, or point the apps at a narrower revision source.
- **Controller sharding.** One application-controller replica handles everything here. Argo CD shards by *cluster*, so more controller replicas don't help a single cluster. On one cluster, raise `controller.status.processors` and `controller.operation.processors` (argocd-cmd-params-cm) first. Sharding only matters once agents span several clusters.
- **kagent.** Each Agent change rebuilds a golden snapshot (about 15-20 s). A chart change rebuilds every agent at once, so expect a burst of `ActorTemplatePending`. Use an ApplicationSet `strategy: RollingSync` (needs `applicationsetcontroller.enable.progressive.syncs`) if that becomes a problem.
- **Requeue on errors.** A failed generation is retried by the ApplicationSet controller on its error requeue (`ReconcileRequeueOnValidationError`, 3 minutes). A failed sync retries per the Application's `retry` (5 attempts, up to 3 minutes apart), then waits for the next commit or a manual sync.

## Status on 2026-12-13

- AppProject `agents` and Application `agent-demo-hello` are applied by hand (`agent-demo-hello` exactly as the ApplicationSet template renders it). The ApplicationSet is committed to talos-homelab `feat/agent-onboarding` but **not applied**: applying it is the user's call. The ApplicationSet controller itself is already running. argo-cd chart 10.1.2 always deploys it, and the old `applicationSet.enabled: false` was a no-op (talos-homelab PR #2 removes it).
- To hand over: `kubectl apply -f apps/agents-applicationset.yaml` from the talos-homelab branch, or merge it so root applies it. Then check that `agent-demo-hello` has an `ownerReference` to ApplicationSet `agents` and no `platform.agentic/handover` label.

## Smoke check (ticket 07)

Every agent's chart renders two Argo CD hook Jobs (`charts/kagent-agent/templates/smoke-job.yaml`). Both run `ghcr.io/rkandru/agent-smoke` (`src/agent-smoke`) as ServiceAccount `agent-smoke`:

| Job | Hook | What it does | Exit |
|---|---|---|---|
| `<team>-<agent>-smoke` | PostSync | Waits up to 5 min for the Agent to be `Ready` at its current generation and revision, read twice in a row. If `spec.smoke.prompt` is set, it opens a Session as user `agent-smoke`, sends the prompt over A2A (`POST /agents/kagent/<name>`, JSON-RPC), requires a non-empty answer that is not an error, and deletes the Session. Then it comments on the pull request. | 1 on failure: the sync **operation** fails. Nothing is rolled back. |
| `<team>-<agent>-smoke-syncfail` | SyncFail | Runs when the sync itself failed, e.g. the model key's ExternalSecret was Degraded. It reports the Agent's conditions (`ResolvedRefs=False ... secret <name>-model not found`). It does not overwrite a PostSync result for the same commit. | Always 0 |

**What it needs** (all platform-owned, in `charts/agent-catalog`):
- ServiceAccount, Role and RoleBinding `agent-smoke`. It can get, list and watch `agents.api.kagent.dev` in `kagent`, and nothing else. Check with `kubectl auth can-i --list -n kagent --as=system:serviceaccount:kagent:agent-smoke`.
- CiliumNetworkPolicy `agent-smoke`, the only egress the Job has: the API server, kagent-controller:8083, DNS, and api.github.com:443. No ingress.
- ExternalSecret `agent-smoke-github`, from OpenBao `platform/agent-smoke/github`. It holds either `token` (a fine-grained PAT with Pull requests: write on agentic-devops) or `appId` + `privateKey` (a GitHub App installed on the repo; the Job mints installation tokens limited to `pull_requests: write` on this one repo). Store it with `scripts/agent-smoke-github-credential.sh app <id> <key.pem>` or `... token`. Without it, the Job logs the result, skips the comment, and still passes or fails on the check.
- The synced commit, from Helm parameter `smokeCheck.revision=$ARGOCD_APP_REVISION` on the Application. Argo CD substitutes build-environment variables into Helm parameters. Without it, the Job logs `no synced revision was passed`.

**The comment:** one sticky comment per agent per pull request (marker `<!-- agent-smoke:kagent/<name> -->`). A re-run edits it. The Job finds the PR with `GET /repos/{repo}/commits/{sha}/pulls`; if the token can't read commits, it looks for a matching `merge_commit_sha` among recently closed PRs. It comments only if the PR changed `agents/<team>/<agent>/`. A chart or Catalog PR that re-syncs every agent therefore gets no comments.

**Bounds** (finding 15): `activeDeadlineSeconds` is 600 for PostSync and 120 for SyncFail. A `podFailurePolicy` fails the Job at once on exit 1 (verdict) or 3 (bad configuration). Anything else (an evicted pod) gets at most one retry (`backoffLimit: 1`). Delete policy is `BeforeHookCreation,HookSucceeded`: a failed Job stays for `kubectl -n kagent logs job/<name>-smoke` until the next sync replaces it. After a PostSync failure, Argo also runs the SyncFail Job (that is how SyncFail hooks work). Automated sync retries (limit 5) re-run the hook each time.

**Where to look:**
- Argo CD UI: the Application's *Last Sync* shows `Failed` with `one or more synchronization tasks completed unsuccessfully`, and the hook Job is in the resource tree. Click it for its logs; the last log line is `smoke check result` with `summary` and `detail`.
- On the PR: the comment headed *Agent smoke check passed/failed: `<name>`*.

**Health and "Degraded".** Argo CD excludes hook resources from Application health (v3.4.4 `controller/health.go`), so a failed smoke Job marks the sync failed, not the app Degraded. The app is Degraded when a real resource is, e.g. the ExternalSecret of a missing key (Argo's built-in ExternalSecret check). We deliberately add **no Lua health check for `Agent`**:
- reporting a not-yet-Ready Agent as `Progressing` holds the sync. PostSync hooks never run, and an Agent that never becomes Ready wedges the Application until someone terminates the operation (finding 15 again);
- reporting `ResolvedRefs=False` as `Degraded` races the ESO Secret on a new agent's first sync and fails syncs that would have succeeded seconds later.

If an ongoing health signal is wanted, the safe subset is `Degraded` only for `Ready=False` with reason `GoldenActorCrashed`, and `Healthy` otherwise. Add it to talos-homelab `argocd/values.yaml` `configs.cm."resource.customizations.health.api.kagent.dev_Agent"`; that is user-gated.

**Recovery if a hook holds a sync:** the deadline should end it. If a Job's pod is stuck `Terminating` (seen on 2026-12-14 while worker-1 was overloaded: the Job sat at `FailureTarget` waiting for its pod, and the operation waited on the Job), run `kubectl -n kagent delete pod <pod> --grace-period=0 --force`. The operation then completes and the automated retry continues. Don't delete the Job in a loop (finding 15).
