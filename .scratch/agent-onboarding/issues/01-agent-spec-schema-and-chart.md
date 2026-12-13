# 01: Agent Spec schema, `agentspec validate` and the `kagent-agent` chart

**What to build:** The Agent Spec format and the one chart that renders it (ADR 0012).
- A JSON Schema at `schemas/agent-spec.schema.json`.
- A Go CLI at `src/agentspec` with `validate`, which checks:
  - the schema
  - Catalog references, against a fixture Catalog
  - that each allowed tool exists on its server
  - that `keyRef` is under `agents/<team>/`
  - that `<team>-<agent>` is at most 63 characters
  - that git skills are pinned to a 40-character SHA
- `charts/kagent-agent`, rendering:
  - an `api.kagent.dev/v1alpha3` `Agent`: `harnessRef`, `systemPromptFrom`, skills pinned to commits, `tools[].mcp.tools` allowlists, `egressPolicyRefs`
  - the prompt `ConfigMap`
  - when `keyRef` is set, an `ExternalSecret` plus a per-agent `ModelConfig`

**Blocked by:** None (can start immediately)

**Status:** not started

- [ ] The example Agent Spec from the spec validates, and each validation rule has a failing fixture with a clear message
- [ ] Golden `helm template` output for: default model, `keyRef`, central skill, external skill, tool allowlist, external service
- [ ] Rendered output passes `kubeconform` against the CRD schemas of the pinned kagent version
- [ ] Every rendered object carries `platform.agentic/team` and `platform.agentic/agent` labels
- [ ] Verified: an Argo CD Helm source at `charts/kagent-agent` can read `agents/<team>/<agent>/agent.yaml`, `prompt.md` (as a file parameter) and `catalog/skills.yaml` from elsewhere in the same repo. If it can't, the decision is written down and the fallback (an inline `prompt: |`) is put to the user before it is adopted
- [ ] The schema is registered for `agents/**/agent.yaml` in `.vscode/settings.json` (yaml-language-server)
