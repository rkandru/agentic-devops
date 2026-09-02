# agentic-devops

Agentic AI platform for DevOps automation. Phase 1: Grafana Cloud K8s alert triage — an agent investigates alerts (read-only: Mimir, Loki, K8s API on the Talos homelab cluster) and posts root-cause analysis in the same Slack thread. Later phases add GitOps automation (team onboarding via Kustomize-overlay PRs, PR review, GitHub-issue-driven work).

**Status: planning — see [docs/PLAN.md](docs/PLAN.md) (under review).**

- [docs/PLAN.md](docs/PLAN.md) — the implementation plan (HolmesGPT wrapped as the phase-1 investigator, LiteLLM provider layer, platform seams for LangGraph later)
- [docs/reports/mvp/mvp.html](docs/reports/mvp/mvp.html) — **the MVP definition** — what ships, what the bigger cluster reverses, and the two gaps that gate it
- [docs/reports/agent-runtime-field-scan/agent-runtime-field-scan.html](docs/reports/agent-runtime-field-scan/agent-runtime-field-scan.html) — field scan: Azure/kars, mckinsey/agents-at-scale-ark and Coral-Protocol/coral-server assessed against this platform
- [docs/research/framework-research.md](docs/research/framework-research.md) — framework/architecture research (LangGraph, alternatives, HolmesGPT §4.5, Slack, MCP, evals, observability, deployment)
- [docs/research/security-research.md](docs/research/security-research.md) — security architecture research (threat model, OWASP LLM/ASI mapping, phase-gated controls)
- [docs/research/licensing-review.md](docs/research/licensing-review.md) — full license audit of the stack (all-permissive; substitutions: Valkey, OpenBao, LLM Guard)
