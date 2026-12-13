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

**Status:** not started

- [ ] `agent-catalog` Argo Application syncs and every Catalog resource is Ready/Accepted
- [ ] Grafana MCP lists its tools and each one has an `access` tag; the old v1alpha2 file is removed
- [ ] The three runtime Harnesses exist and a throwaway Agent can reference each
- [ ] CODEOWNERS gives DevOps `catalog/**`, `charts/**`, `schemas/**`, `.github/**`, `CODEOWNERS` and every path outside `agents/`. Skill owners get `skills/<name>/`
- [ ] Two teams are registered, and each `agents/<team>/` is owned by that team plus DevOps
- [ ] A README in `catalog/` says how DevOps adds an MCP server or external service
