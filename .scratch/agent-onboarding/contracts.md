# Agent Onboarding: shared contracts between tickets

Tickets 01 (`agentspec` + chart), 02 (Catalog) and 06 (OpenBao/ESO) are built in parallel. These formats are fixed so they fit together. Change one only by updating this file in the same commit and saying so in your report.

## Catalog file formats (read by `agentspec`, written by ticket 02)

Every file has `apiVersion: platform.agentic/v1`.

`catalog/mcp/<server>.yaml`: one MCP server. `metadata.name` is also the kagent `RemoteMCPServer` name.
```yaml
apiVersion: platform.agentic/v1
kind: McpServer
metadata: {name: grafana-mcp}
spec:
  description: Read-only Grafana Cloud tools
  url: http://grafana-mcp.agentic.svc.cluster.local:8000/mcp
  protocol: STREAMABLE_HTTP
  credential:                       # optional; DevOps-owned, never given to agents
    secretPath: platform/mcp/grafana-mcp   # OpenBao/Vault path (KV v2 mount "secret")
    header: Authorization
  tools:
    - {name: query_prometheus, access: read}
    - {name: update_dashboard, access: write}
```

`catalog/external/<service>.yaml`: one external service. `metadata.name` is also the kagent `EgressPolicy` name.
```yaml
apiVersion: platform.agentic/v1
kind: ExternalService
metadata: {name: github-api-read}
spec:
  description: ...
  origin: https://api.github.com
  access: read                      # read | write
```

`catalog/runtimes/<name>.yaml`: one runtime. `metadata.name` is also the kagent `Harness` name, prefixed `runtime-` (e.g. `runtime-kagent`).
```yaml
apiVersion: platform.agentic/v1
kind: Runtime
metadata: {name: kagent}
spec:
  description: ...
  harnessType: kagent               # kagent | claude | codex | byo
  requiresReview: false             # true for byo
```

`catalog/skills.yaml`: central skills, version → digest-pinned OCI image (decided by ticket 02, see below).
```yaml
apiVersion: platform.agentic/v1
kind: SkillIndex
repo: https://github.com/rkandru/agentic-devops
skills:
  diagnosing-bugs:
    v1.0: {oci: ghcr.io/rkandru/agent-skills/diagnosing-bugs@sha256:<64-hex>, commit: <40-hex>}
```
- `oci` is what the chart renders as `source.oci`. Images come from `scripts/catalog-publish-skill.sh` and have `SKILL.md` at the image root, so central entries have **no `path`** (if an entry ever has one, it is a path inside the image).
- `commit` is provenance only: the commit tagged `skills/<name>/<version>` that the image was built from. The chart must not render it when `oci` is set.

`catalog/skill-sources.yaml`: allowlisted external skill repos.
```yaml
apiVersion: platform.agentic/v1
kind: SkillSources
sources:
  - url: https://github.com/mattpocock/skills
    approvedCommits: [<40-hex>]     # a commit not listed → needs-platform-review
```

`catalog/teams.yaml`:
```yaml
apiVersion: platform.agentic/v1
kind: Teams
teams:
  platform: {githubTeam: rkandru, secretPath: agents/platform, budgetCapUsd: 200}
  demo:     {githubTeam: rkandru, secretPath: agents/demo,     budgetCapUsd: 50}
```

`catalog/policy.yaml`:
```yaml
apiVersion: platform.agentic/v1
kind: Policy
defaultBudgetCapUsd: 50
```

**Skill sources (decided by ticket 02, 2026-12-13):** on kagent 1.0.0-alpha16 a `git` (or `s3`) skill is fetched inside the agent's golden runtime, which has no network even when the Agent has an EgressPolicy, so **every git skill fails the Agent** (golden actor crashes; public repos too). An `oci` skill is pulled by the Substrate worker with no registry credential, so it must be a **public** image. Central skills are therefore public GHCR images (`ghcr.io/rkandru/agent-skills/<name>`), see `catalog/README.md`. Ticket 01's chart keeps supporting `git` entries for external skills, but they cannot load until kagent fixes this; CI may warn on them.

## Names on the cluster

- Everything is in the `kagent` namespace.
- Agent: `<team>-<agent>`.
- Prompt ConfigMap: `<team>-<agent>-prompt` (key `prompt.md`).
- Per-agent ModelConfig and Secret: `<team>-<agent>-model`.
- Default model: `default-model-config`, which already exists.
- Labels on every rendered object: `platform.agentic/team`, `platform.agentic/agent`, `app.kubernetes.io/managed-by: kagent-agent-chart`.

## Secrets (ticket 06 provides, tickets 02/10/11 consume)

- OpenBao is reached in-cluster. The KV v2 mount is `secret`.
- ESO `ClusterSecretStore` name: `platform-secrets`. The company's Vault store uses the same name.
- Paths: `platform/...` (DevOps) and `agents/<team>/...` (teams).
- A bring-your-own model key is stored at the Agent Spec's `model.keyRef` with property `apiKey`. The kagent-agent chart renders `ExternalSecret`/`ModelConfig` `<team>-<agent>-model`, and the Secret key is `apiKey`.
- An `ExternalSecret` refers to `remoteRef.key: agents/<team>/<name>` (or `platform/...`) with a `property`.

## Git and GitOps workflow for every ticket

- Integration branch: `feat/agent-onboarding` in **both** `rkandru/agentic-devops` and `rkandru/talos-homelab`. Nothing is merged to `main`; the user reviews the final PRs.
- The Argo CD root app stays on `talos-homelab@main`. **Do not patch `root` or any existing Application.**
- For each new Application your ticket adds:
  1. Commit the manifest to `talos-homelab` `apps/<name>.yaml` on `feat/agent-onboarding`, with `targetRevision: feat/agent-onboarding` for `agentic-devops` sources.
  2. For live testing, `kubectl apply` that same Application manifest yourself. When the user later merges `talos-homelab`, root adopts it unchanged.
- Changes to existing Applications or to Argo CD's own values (e.g. turning on ApplicationSet) are user-gated. Commit them to the branch and report them; don't apply them.
- Work in your own git worktree. Commit small, then `git fetch && git rebase origin/feat/agent-onboarding && git push origin HEAD:feat/agent-onboarding`, retrying on a non-fast-forward. Push after every working increment.
- Stay inside your ticket's paths. Shared files (`CODEOWNERS`, `GLOSSARY.md`, network policies other tickets own) are edited only by the ticket that owns them.
- Secrets never enter git, chat or your own context. Scripts write them to `~/.secrets/` (chmod 600) or straight into OpenBao, and never print them.
