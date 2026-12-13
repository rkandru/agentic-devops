# 10: Bring-your-own model keys

**What to build:** An Agent Spec with `model.keyRef` renders an `ExternalSecret` (from `agents/<team>/…` in OpenBao) plus a per-agent `ModelConfig` whose `apiKeySecret` points at it. Without `keyRef`, the agent keeps `default-model-config`. CI rejects a `keyRef` outside the agent's team path.

**Blocked by:** 04, 06

**Status:** not started

- [ ] A team writes a key under its path, and an agent referencing it answers using that key
- [ ] An Agent Spec referencing another team's path fails `agentspec validate`
- [ ] Rotating the key in OpenBao reaches the agent without a PR
- [ ] The key never appears in git, a PR, CI logs or Argo's rendered manifests
