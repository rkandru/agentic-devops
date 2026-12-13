# 02: The DevOps-owned Catalog

**What to build:** The Catalog that Agent Specs pick from, synced by its own `agent-catalog` Argo Application:
- `catalog/runtimes/`: shared `kagent`, `claude` and `codex` Harnesses
- `catalog/mcp/`: Grafana MCP rebuilt on `api.kagent.dev/v1alpha3`, replacing the stale v1alpha2 `deploy/kagent/mcp-and-identity.yaml`, with every tool tagged `access: read|write` and the credential in a DevOps-owned Secret
- `catalog/external/`: one example read-only external service with its `EgressPolicy`
- `skills/`: the central skills folder, with one migrated skill tagged `skills/<name>/v1.0`
- `catalog/skills.yaml`: maps `name@version` to a commit
- `catalog/skill-sources.yaml`: the allowlist of external skill repos
- `catalog/policy.yaml`: the default budget cap
- `catalog/teams.yaml` plus CODEOWNERS: registering a team (GitHub team, OpenBao/Vault path, budget cap) is a DevOps PR that adds both, checked by `agentspec teams`

**Blocked by:** None (can start immediately)

**Status:** done, except the OpenBao credential (pending: OpenBao was still sealed; see Known gaps)

- [x] `agent-catalog` Argo Application syncs and every Catalog resource is Ready/Accepted (Synced/Healthy before ESO landed; now Degraded only by the ExternalSecret until OpenBao is unsealed and seeded)
- [x] Grafana MCP lists its tools and each one has an `access` tag; the old v1alpha2 file is removed
- [x] The three runtime Harnesses exist and a throwaway Agent can reference each
- [x] CODEOWNERS gives DevOps `catalog/**`, `charts/**`, `schemas/**`, `.github/**`, `CODEOWNERS` and every path outside `agents/`. Skill owners get `skills/<name>/`
- [x] Two teams are registered, and each `agents/<team>/` is owned by that team plus DevOps
- [x] A README in `catalog/` says how DevOps adds an MCP server or external service

## Built

- `catalog/`: `runtimes/{kagent,claude,codex}.yaml`, `mcp/grafana-mcp.yaml` (all 57 tools from the live server's `tools/list`, each `access: read`: the server runs `--disable-write` and every tool reports `readOnlyHint`), `external/github-api-read.yaml` (anonymous `https://api.github.com`), `skills.yaml`, `skill-sources.yaml`, `teams.yaml` (`platform`, `demo`, owner `rkandru`), `policy.yaml`, and `README.md` (how DevOps adds an MCP server, external service, runtime, skill or team).
- `charts/agent-catalog`: renders the cluster resources **straight from the catalog files** through a `catalog -> ../../catalog` symlink and `.Files.Glob`, so nothing is written twice and there is no generated YAML to check. Values hold only environment settings. It renders `Harness runtime-<name>`, `RemoteMCPServer <server>` with `headersFrom` Secret `<server>-credential` (key `value`), an `ExternalSecret` for it (only once the cluster serves `external-secrets.io/v1`, or with `externalSecrets.enabled=true`), `EgressPolicy <service>`, and a CiliumNetworkPolicy letting Substrate's `atenet-egress` reach grafana-mcp. It fails the render on a wrong apiVersion/kind, a file name that isn't `<name>.yaml`, or a missing `access`.
- talos-homelab `apps/agent-catalog.yaml` (`feat/agent-onboarding`): the Application, applied directly for testing.
- `skills/diagnosing-bugs/` (copied from `deploy/factory-harness/skills`, which keeps its own copy for the harness image), tagged `skills/diagnosing-bugs/v1.0`, published as `ghcr.io/rkandru/agent-skills/diagnosing-bugs@sha256:f5775dd2…` by `scripts/catalog-publish-skill.sh`.
- `scripts/catalog-seed-secrets.sh`: copies the grafana-mcp bearer token (`agentic/grafana-mcp-token` key `MCP_SERVER_TOKEN`) into OpenBao `secret/platform/mcp/grafana-mcp` property `value` as `Bearer <token>`, never printing it, then removes the interim Secret. `--interim` writes `kagent/grafana-mcp-credential` directly (used now).
- `CODEOWNERS` (root): DevOps on `*`, `catalog/`, `charts/`, `schemas/`, `.github/`, `CODEOWNERS`, `skills/`; skill owners on `skills/<name>/`; `/agents/platform/` and `/agents/demo/` per team.
- Removed `deploy/kagent/mcp-and-identity.yaml`: its RemoteMCPServer was v1alpha2 and absent, and its two ServiceAccounts (`holmes-investigator`, `grafana-analyst`) were not on the cluster and served agents that no longer exist.
- contracts.md: `skills.yaml` entries are `{oci: <image>@sha256:…, commit: <provenance>}`, no `path`.

Verified live: Application `Synced`; `remotemcpserver/grafana-mcp` `Accepted=True DiscoverySucceeded: Discovered 57 MCP tools`, the same 57 names as the Catalog file; Harnesses `runtime-kagent/-codex/-claude` and EgressPolicy `github-api-read` created; throwaway Agents on `runtime-kagent` and `runtime-codex` (with `github-api-read` and a grafana-mcp allowlist) reached `Ready`; `runtime-claude` reached `Ready` with a throwaway Anthropic ModelConfig (dummy key; Claude rejects the OpenAI default with `Compatible=False`). From a `runtime-kagent` session the sandbox's MCP `initialize` and `tools/list` to grafana-mcp returned 200 through atenet-egress (after the network policy above). Throwaways deleted.

## Known gaps

- **Credential pending:** OpenBao (ticket 06) was sealed when this finished, and running the seed script (it uses ticket 06's root-token admin path) needs the user. Until then `kagent/grafana-mcp-credential` is an interim Secret labelled `platform.agentic/interim=true` and the ExternalSecret is Degraded. To finish: unseal OpenBao, run `scripts/catalog-seed-secrets.sh`, then check `kubectl -n kagent get externalsecret grafana-mcp-credential` is Ready and the RemoteMCPServer still `Accepted`.
- **Skills:** kagent alpha16 fetches `git` (and `s3`) skills inside the golden runtime, which has no network ("Actor has no egress policy; blocking all DNS queries" even with an EgressPolicy), so any git skill crashes the golden actor. `oci` skills are pulled by the Substrate worker with no registry credential: the private GHCR package fails `UNAUTHORIZED`. Central skills therefore need the GHCR package made **public** (user decision; not done). External git skills (`skill-sources.yaml`) cannot load at all until kagent changes this.
- **Default model key:** an agent turn on `default-model-config` got `OpenAI API error: 401 Unauthorized`, so no full agent answer was checked. Not a Catalog problem.
- `runtime-claude` needs an Anthropic ModelConfig; none exists yet (ticket 10).
- External services carry no credential: the contract has no field for `EgressPolicy` header injection yet.
- A new in-cluster MCP server needs a hand-written rule in `charts/agent-catalog/templates/netpol-mcp-servers.yaml`.
- `scripts/bootstrap-secrets.sh` still creates the old `kagent/grafana-mcp-caller` Secret, now unused (not this ticket's file).
- CODEOWNERS only binds once branch protection requires code-owner review on `main`.
