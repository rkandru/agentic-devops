---
status: accepted (temporary; to be superseded when phase 2 starts)
---

# Phase 1 runs on the homelab without auth, LiteLLM, ESO, webhooks or GitOps

The goal is production grade, but phase 1 is a local MVP that proves the Run loop on the Talos-in-Docker homelab (arm64, Kubernetes 1.36.1, kagent 1.0.0-alpha16). It deliberately skips the following:

| Area | Phase 1 (homelab) | Phase 2 (remote cluster) |
|---|---|---|
| Auth on the path into agents | none; nothing exposed beyond port-forward | Keycloak client-credentials + agentgateway JWT/CEL; the controller is reachable only from agentgateway |
| Model path | kagent → OpenAI directly (Responses API), key injected at egress | kagent → agentgateway → LiteLLM (virtual keys, per-Run spend attribution, per-Ticket budgets) |
| Spend control | dedicated OpenAI project with a hard monthly limit, plus Run Limits | LiteLLM budgets |
| Secrets | static Kubernetes Secrets created by a script the operator runs from their own environment | External Secrets Operator |
| S3 access | static keys for an IAM user restricted to a `factory-local/` prefix | web identity |
| Triggers | sweep only | GitHub App webhooks + sweep |
| Delivery | manual, but scripted and repeatable | GitOps |
| Concurrency | 1 Run at a time | 5 |
| Specialists | none | Jenkins, Artifactory, Grafana |

Every deviation sits behind a seam (model `baseUrl`, Forge, AgentRuntime, ArtifactStore, CI-provider adapter), so phase 2 is a change of configuration and adapters, not a redesign. Phase 2 starts only after the Pilot Repo metrics (ADR 0010) are met.
