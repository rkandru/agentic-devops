# Agent builder: onboard an agent by describing it

Agent Onboarding ticket 09 (ADR 0012). A platform-owned MCP server, `agent-builder`, exposes the onboarding steps as tools. A platform kagent agent, `platform-agent-builder`, uses them, so a developer can describe an agent in the kagent UI (or Claude Code, or later Slack) and get the same pull request the Backstage form produces. This is the lesson from Uber's Vibe: the platform is a set of tools, and every front door calls the same ones.

| Piece | Where |
|---|---|
| Server (Go) | `src/agent-builder` (imports `src/agentspec`'s `catalog`, `spec`, `specwrite` and `tier` packages) |
| Image | `ghcr.io/rkandru/agent-builder@sha256:…`, built by `scripts/agent-builder-build.sh` (scratch, uid 65532, arm64 and amd64) |
| Deployment | `deploy/agent-builder/agent-builder.yaml`: namespace `agent-builder`, Deployment, Service, ExternalSecret, CiliumNetworkPolicy |
| Platform agent | `deploy/agent-builder/platform-agent.yaml`: Agent `kagent/platform-agent-builder` and its prompt ConfigMap. It is a platform agent, so it stays outside `agents/` |
| Argo CD | talos-homelab `apps/agent-builder.yaml` (Application `agent-builder`, plain directory source) |
| Catalog entry | `catalog/mcp/agent-builder.yaml` becomes RemoteMCPServer `kagent/agent-builder` through the `agent-catalog` Application |
| Credential | GitHub App `agent-builder`, made by `scripts/agent-builder-app-wizard.sh`, stored in OpenBao `secret/platform/agent-builder/github` |

## Tools

| Tool | Catalog access | What it does |
|---|---|---|
| `list_catalog` | read | Lists MCP servers with every tool's `read`/`write` tag, external services, runtimes, central skills and their versions, allowlisted external skill repos, and teams with their budget caps and key paths |
| `get_agent_spec` | read | `team`, `agent` → `spec_yaml`, `spec_json`, `prompt` and `base_sha` (the git blob SHA of `agent.yaml`, the same value as the contents API `sha`) |
| `draft_agent_spec` | read | Structured fields (description, runtime, model, central skills, tool allowlists, external services, budget, smoke prompt) → Agent Spec JSON. It checks nothing and writes nothing |
| `validate` | read | `op`, `team`, `agent`, `spec_json`, `prompt`, `base_sha` → `valid`, `errors`, `tier`, `reasons`, `checks`, `warnings` and the `agent_yaml` the PR would contain |
| `open_pr` | **write** | The same inputs plus `requester` (and `dry_run`). It validates again, refuses an invalid spec, then dispatches the Agent PR Workflow |

`validate` runs exactly what the Agent PR Workflow runs. `specwrite.Apply` writes the draft into a scratch copy of the agent's folder, so the create-of-existing, missing-agent, empty-prompt and **`base_sha`** checks all apply. Then `spec.Validate` and `tier.Spec` run against the live Catalog. CI recomputes the tier on the PR, and that is the tier that counts.

### Where it reads from

The server downloads the repo at `BRANCH` as one tar.gz from `codeload.github.com` (anonymous: the repo is public, and codeload has no API rate limit). It extracts only `catalog/`, `schemas/agent-spec.schema.json` and `agents/` into an emptyDir, and keeps that snapshot for `SNAPSHOT_TTL` (30 s). The commit comes from the archive's header and is returned by `list_catalog`, `get_agent_spec` and `validate`. A snapshot that is up to 30 s old can only lead to a refusal: the workflow re-checks `base_sha` against the live branch.

## Security model

- **The builder's only write is `open_pr`, and `open_pr` only dispatches the Agent PR Workflow.** The server has no git, no contents or pull-request permission, and no Kubernetes API token (`automountServiceAccountToken: false`). The workflow is still the only writer of `agents/**`. It re-checks everything and opens the PR as `agent-pr-writer`.
- **Credential:** the `agent-builder` GitHub App has only *Actions: Read and write* (plus Metadata) and is installed on this repo only. For each dispatch the server mints an installation token restricted to `{"actions":"write"}` on `agentic-devops`, whatever the App may later be granted. The key reaches the pod as an optional Secret mount (`appId`, `privateKey`), read on every `open_pr` call. Without it the server still starts, and `open_pr` answers: *"the builder has no GitHub credential yet, so it cannot open pull requests: a platform admin must run scripts/agent-builder-app-wizard.sh … Nothing was dispatched"*.
- **Actor allowlist:** the workflow refuses unless `github.actor` is in `AGENT_PR_DISPATCHERS`. The wizard adds `agent-builder[bot]` (the App's slug).
- **Edits:** `update` and `delete` need the `base_sha` from `get_agent_spec`. The builder checks it in `validate`/`open_pr`, and the workflow checks it again against the branch head: *"the agent changed since you opened the form"*.
- **Human confirmation:** the platform agent binds `open_pr` with `requireApproval: true`, so the kagent UI asks the user before every call. Its prompt also says to show the `agent.yaml`, the prompt and the tier before asking.
- **Pod:** non-root (65532), read-only root filesystem, all capabilities dropped, seccomp `RuntimeDefault`, no privilege escalation, Pod Security `restricted` on the namespace, scratch image pinned by digest.
- **Network (Cilium, default-deny both ways):** in, from kagent's controller (tool discovery), Substrate's `atenet-egress` (agents' tool calls leave sandboxes through it) and the node (probes), all on 8080. Out, only DNS and `codeload.github.com` / `api.github.com` on 443.

### Requester identity (v1: unauthenticated)

Agent-to-agent and caller authentication are deferred, so in v1 **`requester` is the caller's claim**. `open_pr` requires it in the workflow's format (`user:default/<name>` or `user:<name>`), passes it to the workflow (the PR body names it), and logs every call: `open_pr dispatched: op=… agent=… requester=… trusted=false …`. The PR's real author is still `agent-pr-writer[bot]`, dispatched by `agent-builder[bot]`, and CI, the tier and CODEOWNERS gate it as they would any agent PR. A false requester can mislabel a PR. It cannot skip review, and the run log records it.

Once a proxy authenticates callers (agentgateway in front of the server, with the identity work), set `REQUESTER_HEADER` on the Deployment to the header it sets. That header then becomes the requester (a bare name becomes `user:default/<name>`), and a `requester` argument that disagrees is refused. The server must then be reachable only through that proxy, or anyone could set the header.

## Set up

1. The image: `scripts/agent-builder-build.sh` prints the digest; put it in `deploy/agent-builder/agent-builder.yaml`. The GHCR package must be **public**, because the cluster pulls without a credential: github.com/users/rkandru/packages/container/agent-builder/settings → *Change visibility*.
2. Argo: `kubectl apply -f apps/agent-builder.yaml` (talos-homelab; root adopts it after the merge). Refresh `agent-catalog` so that RemoteMCPServer `agent-builder` appears.
3. The credential (a platform admin, once): `scripts/agent-builder-app-wizard.sh`. It registers the App (pre-filled form), installs it on this repo, writes the key to OpenBao without printing it, and adds `agent-builder[bot]` to `AGENT_PR_DISPATCHERS`. It needs OpenBao unsealed. The Agent PR Workflow itself needs its own App (`scripts/agent-pr-writer-app-wizard.sh`, ticket 05) before a PR can actually open.
4. Check: `kubectl -n agent-builder get externalsecret agent-builder-github` should be Ready. If `open_pr` still reports no credential, run `kubectl -n agent-builder rollout restart deploy/agent-builder`.

## Try it

Call the tools directly (a port-forward plus MCP `tools/call`):

```bash
kubectl -n agent-builder port-forward svc/agent-builder 18080:8080 &
url=http://127.0.0.1:18080/mcp
sid=$(curl -si -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"curl","version":"0"}}}' \
  $url | awk -F': ' 'tolower($1)=="mcp-session-id"{print $2}' | tr -d '\r')
mcp() { curl -s -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' -H "Mcp-Session-Id: $sid" \
  -d "{\"jsonrpc\":\"2.0\",\"id\":2,\"method\":\"tools/call\",\"params\":{\"name\":\"$1\",\"arguments\":$2}}" $url | sed -n 's/^data: //p' | jq .result; }
curl -s -H 'Content-Type: application/json' -H "Mcp-Session-Id: $sid" -d '{"jsonrpc":"2.0","method":"notifications/initialized"}' $url
mcp list_catalog '{}'
mcp get_agent_spec '{"team":"demo","agent":"hello"}'
mcp draft_agent_spec '{"team":"demo","agent":"dash-reader","description":"Answers questions about Grafana dashboards","tools":[{"server":"grafana-mcp","allow":["search_dashboards","get_dashboard_summary"]}]}'
mcp validate '{"team":"demo","agent":"dash-reader","spec_json":"<spec_json from the draft>","prompt":"You answer questions about Grafana dashboards."}'
mcp open_pr '{"team":"demo","agent":"dash-reader","spec_json":"…","prompt":"…","requester":"user:default/<you>","dry_run":true}'
```

In the kagent UI, choose **platform-agent-builder** and describe the agent, for example *"I want an agent for the demo team that answers questions about our Grafana dashboards"*. It lists the Catalog, drafts the spec, validates it, shows the `agent.yaml`, the prompt and the Risk Tier, then asks before calling `open_pr` (which also asks for approval in the UI).

Claude Code (or any MCP client) can use the same server: `claude mcp add --transport http agent-builder http://127.0.0.1:18080/mcp` while the port-forward runs.

## Settings (environment)

| Name | Default | |
|---|---|---|
| `REPO` | `rkandru/agentic-devops` | read and dispatched to |
| `BRANCH` | `main` (deploy: `feat/agent-onboarding`) | read from, dispatched from (`ref`) and the PR's `base_branch` |
| `WORKFLOW` | `agent-pr.yaml` | |
| `SNAPSHOT_TTL` | `30s` | how long a repo snapshot is reused |
| `ARCHIVE_URL` | `https://codeload.github.com/$REPO/tar.gz/refs/heads/$BRANCH` | |
| `GITHUB_API` | `https://api.github.com` | |
| `GITHUB_CREDENTIAL_DIR` | `/secrets/github` | files `appId`, `privateKey` |
| `WORK_DIR` | the temp dir (deploy: `/work`, an emptyDir) | |
| `REQUESTER_HEADER` | empty | a trusted proxy's user header (see above) |

## Troubleshooting

- `ImagePullBackOff`: the GHCR package is still private (Set up, step 1).
- RemoteMCPServer `agent-builder` `Accepted=False`: the server isn't Ready yet, or the network policy dropped kagent's controller. Check `kubectl -n agent-builder logs deploy/agent-builder`.
- `download the repo at branch …`: the branch doesn't exist, or GitHub can't be reached (the egress policy allows only codeload and api).
- `open_pr` gives `github POST …/dispatches: 404`: the workflow isn't registered on `BRANCH` (see agent-pr-workflow.md, "Dispatching from a branch other than the default"), or the App isn't installed on the repo. `422`: an input the workflow does not declare.
- The dispatch succeeded but no PR appeared: open the runs page `open_pr` returned. The workflow refuses (and says why) when the actor isn't in `AGENT_PR_DISPATCHERS`, `base_sha` is stale, or an agent PR for the same agent is already open.
