# Agent Onboarding: developers onboard kagent agents through a spec file and a pull request

> Draft spec from a grilling session on 2026-12-13. Not yet published to the tracker. Vocabulary follows `GLOSSARY.md` (Agent Onboarding section); the core decision is ADR 0012. Built on the homelab first, then replicated on the corporate platform.

## Problem Statement

Every agent on the platform is captured as code, and that principle stays. But today "as code" means a DevOps engineer hand-writes several kagent and cluster resources per agent:
- an `Agent`, which needs a `Harness`
- `RemoteMCPServer` references and their credentials
- an `EgressPolicy`
- a ServiceAccount, Cilium network policies and Secrets made by a script

At the company this has to scale to many developers onboarding their own agents. Developers shouldn't need to learn kagent's alpha CRDs (which already changed API group once, from `kagent.dev/v1alpha2` to `api.kagent.dev/v1alpha3`). DevOps shouldn't be the bottleneck for every low-risk agent. And DevOps must keep control over what agents can reach: which MCP servers, which external services, which skills, and which model keys.

## Solution

A developer describes their agent in one small **Agent Spec** file (`agents/<team>/<agent>/agent.yaml`). The Agent Spec picks:
- a runtime
- a model, either the platform default or the team's own key held in Vault/OpenBao
- skills
- MCP servers, with an explicit tool allowlist
- external services
- a budget

The developer picks MCP servers, external services and runtimes by name from a **Catalog** that only DevOps curates.

They write the Agent Spec by hand or through **Backstage**, which already exists at the company and will be upgraded and brought back into use. Backstage has *New agent*, *Edit agent* and *Decommission agent* templates. Every route goes through the **Agent PR Workflow** in the repo, which is the only thing that writes `agents/**` and opens the pull request.

CI validates the Agent Spec, renders it with the platform's single `kagent-agent` Helm chart, posts the rendered diff and assigns a **Risk Tier**:
- An agent that uses only read tools and stays within the defaults is **low-risk** and auto-merges on green CI.
- Anything else needs DevOps CODEOWNER approval.

An Argo CD ApplicationSet turns each Agent Spec into one Argo Application. After sync, a smoke check confirms the agent is Ready and answers, and reports back on the pull request.

The approach is modelled loosely on Uber's Vibe platform (one contract, the platform owning permissions, many front doors over the same tools), adapted to a pull request plus human review for anything risky.

## User Stories

### Creating an agent

1. As a developer, I want to log in to Backstage with my Keycloak/SSO identity and fill in a *New agent* form, so that I can onboard an agent without learning kagent's CRDs.
2. As a developer, I want the form's pickers to list only Catalog MCP servers, their tools, external services, runtimes and approved skills, so that I can only ask for things the platform supports.
3. As a developer, I want submitting the form to open a pull request containing my Agent Spec, so that my agent is captured as code like everything else.
4. As a developer, I want to write the Agent Spec by hand in my IDE instead, with schema autocompletion, so that I'm not forced through a UI.
5. As a developer, I want the pull request to show the exact kagent resources my Agent Spec renders to, so that a reviewer and I see the same thing.
6. As a developer, I want a low-risk agent to merge and deploy without waiting for DevOps, so that read-only agents ship in minutes.
7. As a developer, I want a comment on my pull request after deployment saying whether the agent is Ready and how it answered a smoke prompt, so that I know it works.
8. As a developer, I want to reach my agent in the kagent UI behind Keycloak once it is deployed, so that I can use it straight away.

### Updating and removing an agent

9. As a developer, I want an *Edit* button on my agent's Backstage page that opens the form pre-filled with the current Agent Spec, so that changing a tool or the prompt is as easy as creating the agent.
10. As a developer, I want my edit to open a pull request with a normal file diff, so that the reviewer sees exactly which fields changed.
11. As a developer, I want an edit to be refused when the Agent Spec changed since I opened the form, so that two people's edits never overwrite each other silently.
12. As a developer, I want a *Decommission* action that opens a pull request deleting my agent's folder, and Argo to remove the agent once it merges, so that nothing is left running.
13. As a developer, I want decommissioning my own agent to auto-merge, so that clean-up is never blocked on review.

### Risk tiers and review

14. As DevOps, I want every pull request labelled `low-risk` or `needs-platform-review` by a CI policy check, so that review effort goes where the risk is.
15. As DevOps, I want a pull request to be low-risk only if:
    - every tool it allows and every external service it uses is tagged `read` in the Catalog
    - its model is the default, or a key reference under the team's own path
    - its budget is under the cap
    - it uses no `byo` runtime and no first-time external skill

    so that only agents that can't change anything merge unreviewed.
16. As DevOps, I want `needs-platform-review` pull requests to require a DevOps CODEOWNER approval, so that write tools, custom runtimes and new skill sources always get a human look.
17. As DevOps, I want registering a team (a DevOps pull request adding it to `catalog/teams.yaml` and CODEOWNERS) to be the only way `agents/<team>/` gets an owner, so that teams can't change each other's agents and agent pull requests never touch CODEOWNERS.
18. As DevOps, I want any agent pull request that touches a path outside `agents/**` to fail a required check, so that a developer can't change the platform through the agent path in this shared repo.

### Catalog (DevOps-owned)

19. As DevOps, I want to add an MCP server to the Catalog with every tool tagged `read` or `write`, so that I control what tools exist and the policy knows what each tool can do.
20. As DevOps, I want MCP server credentials to live with the Catalog entry, not with agents, so that no agent holds a tool credential.
21. As DevOps, I want external services (direct egress) to exist only as Catalog entries with a host, an auth method and a read/write tag, so that egress is never arbitrary.
22. As DevOps, I want a small set of shared runtimes (`kagent`, `claude`, `codex`) as Catalog entries, so that developers pick a runtime without owning a Harness.
23. As a skill author, I want to publish a skill to the central `skills/` folder through a pull request reviewed by the skill's CODEOWNERS and tagged with a version, so that agents can pin a reviewed version.
24. As a developer, I want to use a skill from an external git repo, pinned to a commit, as long as the repo is on DevOps's allowlist, so that I'm not limited to central skills.

### Models and keys

25. As a developer, I want my agent to use the platform's default model with no configuration, so that the common case needs nothing.
26. As a developer, I want to use my team's own model key by putting it in Vault (OpenBao on the homelab) under my team's path and referencing that path in the Agent Spec, so that the key never appears in a form, a pull request or git.
27. As DevOps, I want CI to reject a key reference outside the agent's team path, so that teams can't use each other's keys even though all agents share one namespace.
28. As DevOps, I want each agent's declared monthly budget checked against a cap at review time and its spend visible per agent in Grafana, so that cost is visible before enforcement exists.

### Operating the platform

29. As DevOps, I want one Argo Application per agent, so that each agent's sync state and health show separately in Argo and Backstage.
30. As DevOps, I want to change how every agent renders (for example a kagent API bump) by changing the `kagent-agent` chart once, so that no developer has to touch their Agent Spec.
31. As DevOps, I want platform agents (the factory Coder, Specialists, Holmes) to stay outside `agents/`, so that the self-service path can never change them.
32. As DevOps, I want the homelab and the company to differ only in configuration (OpenBao vs Vault, Keycloak vs corporate SSO, the GitHub org), so that what I prove on the homelab carries over.
33. As DevOps, I want Backstage running on the homelab with the same hardening as the company deployment, so that I can see the whole flow end to end before rolling it out.
34. As DevOps, I want Backstage to hold no credential that can write code: only the right to dispatch the Agent PR Workflow and read the repo, so that a compromised Backstage can't change agents without leaving a reviewable pull request.
35. As DevOps, I want agent Argo Applications to be unable to create any kind of resource beyond the allowed set, so that a chart bug or a crafted Agent Spec can't create RBAC, workloads or anything in other namespaces.

## Implementation Decisions

### The Agent Spec (`agents/<team>/<agent>/agent.yaml`)

```yaml
apiVersion: platform.agentic/v1
kind: Agent
metadata:
  name: jenkins-triage          # kagent name: <team>-<agent> = ci-jenkins-triage
  team: ci                      # must be registered in catalog/teams.yaml; the Backstage owner
spec:
  description: Summarises failed Jenkins builds
  runtime: kagent               # Catalog runtime: kagent | claude | codex | byo (review)
  model:                        # omitted → default-model-config
    provider: anthropic
    name: claude-sonnet-5-5
    keyRef: agents/ci/anthropic # Vault/OpenBao path; must sit under agents/<team>/
  prompt: prompt.md             # file in the same folder
  skills:
    - central: {name: diagnosing-bugs, version: v1.2}
    - git: {url: https://github.com/org/skills, commit: <40-hex sha>, path: jenkins}
  tools:
    - server: jenkins-mcp       # Catalog MCP server
      allow: [get_build, get_build_log]   # explicit; no "all tools"
  externalServices: [artifactory-read]    # Catalog external services
  limits:
    monthlyBudgetUsd: 50
  smoke:                        # optional post-sync check
    prompt: "List the tools you can use."
```

- A JSON Schema (`schemas/agent-spec.schema.json`) is the one definition of the format. Backstage form parameters, CI validation and IDE autocompletion (`yaml-language-server`) all use it.
- `metadata.team` must be registered in `catalog/teams.yaml`.
- `<team>-<agent>` must be a valid Kubernetes name of at most 63 characters, and unique across the cluster, because every agent shares the `kagent` namespace.
- The Agent Spec has no `triggers:` field in v1 (see Out of Scope).

### The Catalog (DevOps-owned, in this repo)

| Path | Contents | Rendered into the cluster as |
|---|---|---|
| `catalog/mcp/<server>.yaml` | description, URL, credential reference, every tool with `access: read\|write` | one `RemoteMCPServer` (`api.kagent.dev/v1alpha3`), credentials in a DevOps-owned Secret |
| `catalog/external/<service>.yaml` | host, auth method, `access: read\|write` | one `EgressPolicy` per service, which an agent refers to through `egressPolicyRefs` |
| `catalog/runtimes/<name>.yaml` | `kagent`, `claude`, `codex` | one shared `Harness` per runtime |
| `catalog/teams.yaml` | registered teams: GitHub team, OpenBao/Vault path, budget cap | nothing; read by CI. Registering a team also adds its `agents/<team>/` CODEOWNERS line, both in one DevOps pull request |
| `catalog/policy.yaml` | the default budget cap and Risk Tier settings | nothing; read by CI |
| `catalog/skill-sources.yaml` | allowlisted external skill repos | nothing; read by CI only |
| `catalog/skills.yaml` | central skill `name@version` → commit SHA | nothing; read by the chart and CI |
| `skills/<name>/` | central skills (`SKILL.md` plus files), versioned by git tag `skills/<name>/vX.Y` | referenced by the chart as a `git` skill source pinned to a commit |

- A separate Argo Application (`agent-catalog`) syncs the Catalog's cluster resources. Developers never touch it.
- The existing `deploy/kagent/mcp-and-identity.yaml` is stale (`kagent.dev/v1alpha2`, and its `grafana-mcp` server isn't on the cluster). Grafana is rebuilt as the first Catalog MCP entry on v1alpha3.

### The `kagent-agent` Helm chart (`charts/kagent-agent`)

For each Agent Spec it renders:
- an `Agent` (`api.kagent.dev/v1alpha3`) with:
  - `harnessRef` set to the Catalog runtime's Harness
  - `template.inline` holding the description, `modelConfig`, `systemPromptFrom` (a ConfigMap built from `prompt.md`) and `skills[]` (git sources pinned to commits)
  - `tools[].mcp`, each with `server` and `tools` (the allowlist)
  - `egressPolicyRefs` for each external service
- a `ConfigMap` holding the prompt
- when `model.keyRef` is set: an `ExternalSecret` (to OpenBao or Vault) and a per-agent `ModelConfig` whose `apiKeySecret` points at it. kagent requires that Secret to be in the same namespace as the ModelConfig.
- labels `platform.agentic/team` and `platform.agentic/agent` on everything, for cost and telemetry attribution

The chart, the Catalog and `agents/` live in the same repo (`agentic-devops`). The Application's Helm source therefore points at `charts/kagent-agent` and pulls in, as values and file parameters, `agents/<team>/<agent>/agent.yaml`, `prompt.md` and `catalog/skills.yaml`. Ticket 01 must confirm that Argo CD accepts those repo-relative paths outside the chart directory. If it doesn't, fall back to an inline `prompt: |` block in the Agent Spec. That fallback changes the format, so it needs your sign-off first.

### `agentspec` CLI (`src/agentspec`, Go)

One tool holds all the logic, so CI, the Agent PR Workflow and the v2 builder agent can't disagree:
- `agentspec validate`: the schema; that Catalog references exist; that allowed tools exist on the server; the key path is under the team; the name length; that external skills are allowlisted and pinned to a 40-character SHA.
- `agentspec tier`: prints `low-risk` or `needs-platform-review`, with the reasons.
- `agentspec teams`: checks that `catalog/teams.yaml` and the CODEOWNERS `agents/<team>/` lines agree. This runs on DevOps team-registration pull requests.
- `agentspec catalog-info`: generates the Backstage `catalog-info.yaml` for an agent.

### Risk Tier (computed by `agentspec tier`)

`low-risk` requires **all** of:
- every allowed tool is `read` in the Catalog
- every external service is `read`
- the model is the default, or `keyRef` is under `agents/<team>/`
- `monthlyBudgetUsd` ≤ the cap in `catalog/policy.yaml`
- the runtime is not `byo`
- every external skill source+commit has already been approved, recorded in `catalog/skill-sources.yaml`

Deleting your own agent's folder is `low-risk`. Everything else is `needs-platform-review`, and the reasons go in a PR comment.

### CI on agent pull requests (GitHub Actions, required checks)

1. **Path guard:** a pull request that changes `agents/**` may change nothing else, and may touch only one team's folder.
2. **`agentspec validate`.**
3. **Render:** `helm template` the chart with the Agent Spec, then `kubeconform` against the kagent CRD schemas extracted from the pinned kagent version. The rendered diff against `main` is posted as a PR comment.
4. **`agentspec tier`:** applies the label. `low-risk` turns on GitHub auto-merge. `needs-platform-review` needs a DevOps CODEOWNER approval.
5. **Generated file is current:** `catalog-info.yaml` must match what `agentspec catalog-info` generates.

### Agent PR Workflow (`.github/workflows/agent-pr.yaml`)

- Triggered by `workflow_dispatch` with `op` (`create`, `update` or `delete`), `team`, `agent`, the Agent Spec as JSON, the prompt text, the requester's identity, and `base_sha` (the git blob SHA of `agent.yaml` when the form was opened, for `update` and `delete`).
- It is the only automated writer of `agents/**`. It writes or deletes the folder, regenerates `catalog-info.yaml`, and opens a pull request from `agent/<team>-<agent>-<op>-<short-id>`. The PR body names the requester.
- If the current blob SHA differs from `base_sha`, it refuses with "the agent changed since you opened the form" and opens nothing.
- It authenticates as its own GitHub App (`agent-pr-writer`), limited to this repo's contents and pull requests. That App's key exists only as a GitHub Actions secret on this repo.
- It refuses any dispatch whose `github.actor` isn't the Backstage App's bot or the builder's bot. So the `requester` input is only accepted from callers that authenticated the user themselves.
- It treats every input as untrusted data. Inputs go through environment variables and files, never interpolated into `run:` scripts (GitHub Actions script injection). `team` and `agent` are checked against the name pattern before they are used in any path.

### Argo CD

- An `agents` AppProject that every agent Application belongs to:
  - destination: only the `kagent` namespace on the local cluster
  - namespaced resource allowlist: `Agent`, `ModelConfig`, `ConfigMap`, `ExternalSecret`, and the smoke-check `Job`
  - cluster-scoped resource allowlist: empty
  - source repo: only `agentic-devops`

  This is the backstop if the chart or an Agent Spec tries to create anything else.
- Enable the ApplicationSet controller in `talos-homelab/argocd/values.yaml` (currently `applicationSet.enabled: false`).
- One `agents` ApplicationSet (owned by `talos-homelab`) uses a git **files** generator over `agents/*/*/agent.yaml` in `agentic-devops`. It makes one Application per agent, named `agent-<team>-<agent>`, destination namespace `kagent`, with `automated: {prune: true, selfHeal: true}`.
- The kagent install itself stays script-applied (`scripts/install-kagent.sh`). Argo owns only Catalog and agent resources.

### Secrets and model keys

- Homelab: deploy **OpenBao** and **External Secrets Operator**, both in the existing licensing review. At the company, Vault replaces OpenBao with the same `ClusterSecretStore` name, so Agent Specs don't change.
- Teams write their own keys under `agents/<team>/…`. OpenBao/Vault policies limit each team to its path. CI enforces the same rule on `keyRef`.
- The default model stays `default-model-config`, with the platform-owned key.

### Post-sync smoke check

- An Argo `PostSync` hook Job in the chart:
  - waits up to 5 minutes for the `Agent` to be Ready
  - if `smoke.prompt` is set, sends it over A2A and checks for a non-empty reply
  - comments the result on the merged PR, found through the commit's associated PR
- Its failure marks the Application Degraded. It never rolls anything back.

### Backstage (deployed on the homelab first, then the company's instance upgraded to match)

**Deployment (homelab, Argo-managed, the same shape as the company's):**
- **Image:**
  - built from a pinned Backstage release, with plugins pinned and updated by Renovate
  - multi-arch, published to GHCR and deployed by digest
  - scanned (Trivy), with an SBOM attached
- **Runtime:**
  - 2 replicas (stateless) with a PodDisruptionBudget
  - non-root, read-only root filesystem, all capabilities dropped, `seccompProfile: RuntimeDefault`, no ServiceAccount token
- **Database:** its own database and user on the shared Postgres (the company uses a managed HA Postgres).
- **Secrets:** OIDC client secret, backend auth keys, GitHub App key and database password all come from OpenBao (Vault at the company) through External Secrets Operator. None are created by a script or put in a values file.
- **Network:**
  - Cilium default-deny
  - ingress only through the platform Gateway (HTTPRoute) over TLS
  - egress only to Keycloak, `api.github.com`, Postgres and the Argo CD API

**Login and authorization:**
- **Login:**
  - OIDC through Keycloak only (corporate SSO at the company); the guest provider is disabled
  - sign-in resolves to a User entity ingested from the org (Keycloak or GitHub org), and an unknown user is refused (`dangerouslyAllowSignInWithoutUserInCatalog` stays off)
- **Permission framework on:**
  - anyone signed in can run *New agent*
  - *Edit agent* and *Decommission agent* are allowed only for members of the agent's owning team
  - DevOps can do anything
  - the Agent PR Workflow and CODEOWNERS enforce the same rules again, so Backstage isn't the only gate
- **Scaffolder:**
  - only the actions the templates need are installed (`github:actions:dispatch`, plus built-ins that don't execute code)
  - no `publish:*`
  - templates load only from this repo
- **GitHub access:** Backstage's GitHub App (`backstage-agents`) has read-only contents (for catalog discovery) and `actions: write` (for dispatch) on this repo only. It can't push or open PRs. The Agent PR Workflow uses a different App.
- **Argo CD plugin:** uses a read-only Argo CD account limited to the `agents` AppProject.
- **Audit:** audit events and scaffolder task logs go to Loki, keyed by user.

**Templates and catalog:**
- Templates:
  - *New agent*: the form comes from the JSON Schema.
  - *Edit agent*: opened from the entity page's Edit button with `formData` pre-filled from the current Agent Spec and its blob SHA. Confirm that the version you deploy supports `formData` pre-fill.
  - *Decommission agent*.

  All three dispatch the Agent PR Workflow, passing the signed-in user's entity ref as `requester`.
- Custom field extensions:
  - Catalog MCP server picker, then a tool multi-picker showing read/write
  - external service picker
  - runtime picker
  - skill picker (central versions, or an allowlisted repo plus commit)
- Catalog entities:
  - each agent is a `Component` of type `ai-agent`, from its generated `catalog-info.yaml`, found by GitHub discovery
  - each Catalog MCP server and external service is a `Resource`, so agents show `dependsOn` relations
- The Argo CD plugin shows each agent Application's sync state and health.

### Identity (v1)

- Keycloak (corporate SSO at the company) is used only to log in to Backstage and the kagent UI (the `kagent-ui` client already exists).
- Agents hold no tool credentials. Credentials live with the Catalog entry, as `grafana-mcp-caller` does today. Caller identity and agent-to-agent auth come later.

### Scaling to the company (what changes and what doesn't)

- **Many developers, one repo:** agent PRs touch only one team's folder and never a shared file (no generated CODEOWNERS, no index file), so concurrent PRs don't conflict. Turn on a GitHub merge queue once PR volume needs it.
- **Many agents:** one Argo Application per agent through the ApplicationSet. Argo controller sharding and a longer ApplicationSet requeue interval when agents run into the thousands. The chart keeps the per-agent object count small (4–6 objects).
- **Backstage:** stateless replicas behind the Gateway. Catalog discovery runs on a schedule through a GitHub App, so it uses App rate limits, not a user's.
- **Teams:** registering a team is one DevOps PR. A namespace per team stays possible later: the chart already labels everything by team, and only the AppProject destination and the ApplicationSet template would change.
- **Same everywhere:** the Agent Spec, the Catalog format, the chart, `agentspec`, the Agent PR Workflow and the Backstage templates.
- **Different at the company:** Vault replaces OpenBao, corporate SSO replaces Keycloak, and the GitHub org and Backstage hostname change.

## Testing Decisions

- **`agentspec`:** table tests over fixture Agent Specs and a fixture Catalog. Each tier rule gets one test that flips it. Each validation error gets one test.
- **Chart:** golden-file tests of `helm template` for fixture Agent Specs (default model, `keyRef`, skills, tool allowlist, external service), plus `kubeconform` against the pinned kagent CRD schemas.
- **Agent PR Workflow:** a dry-run mode that prints the branch, files and PR body, run in CI against a fixture. One live run against a sandbox repo for each op, including the stale-`base_sha` refusal.
- **End to end on the homelab:**
  - a hand-written low-risk agent auto-merges, syncs, passes its smoke check and answers in the kagent UI
  - a write-tool agent is held for review
  - a delete prunes the agent

## Out of Scope

- `triggers:` (schedules and events): autonomous runs need the agent's own identity, which is deferred
- on-behalf-of caller identity through agentgateway token exchange, and agent-to-agent auth
- enforced budgets: LiteLLM was removed and models are called directly, so v1 only declares and observes spend; enforcement comes once LLM traffic goes through agentgateway's LLM route
- a namespace per team: everything is in `kagent` until there's the scale for it
- staging environments or preview agents (Vibe-style staging slots)
- Slack as a front door
- developers onboarding MCP servers or external services
- moving platform agents (Coder, Specialists, Holmes) into `agents/`
- the v2 builder agent (an MCP server over `agentspec` plus the Agent PR Workflow), which is ticket 09 but follows v1

## Further Notes

- **Reference:** Uber's Vibe platform (https://www.uber.com/in/en/blog/ai-vibe-coding/). Ideas borrowed:
  - one contract with many front doors (form, hand edit, and later an agent), all over the same tools
  - credentials kept away from the thing developers build
  - a catalog of approved building blocks
  - verification after publish

  Where we differ: Uber skips review because any publish can be rolled back. We gate on risk, because an agent with write tools can act on real systems before anyone rolls back.
- **Facts verified on the live cluster (kagent alpha16):**
  - `Agent` requires `harnessRef`
  - `template.inline.skills[].source` accepts `git {url, commit}`, `oci` or `bucket.s3`
  - `tools[].mcp` has a `tools` allowlist and `requireApproval`
  - `systemPromptFrom` and `apiKeySecret` must be in the same namespace
  - Harness types are `kagent`, `claude`, `codex` and `byo`
  - the only ModelConfig is `default-model-config`
- **Later idea:** `requireApproval: true` on write tools could let some write-tool agents become low-risk, because each write would need a human click. That's worth revisiting once there's real usage.
