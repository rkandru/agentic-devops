# Agentic DevOps Platform — Implementation Plan (Final)

> Research inputs (to be copied into the target repo `docs/research/` and pushed after approval):
> - Framework report: `~/.claude/plans/i-m-planning-to-build-federated-lollipop-agent-aframework-research-fcd0e086e5fa9261.md`
> - Security report: `~/.claude/plans/i-m-planning-to-build-federated-lollipop-agent-asecurity-research-0d9488987476c338.md`
> - Opus architect review: delivered in-conversation (endorsed direction; trimmed phase-1 scope; settled HolmesGPT decision)

## Context

Build an agentic AI platform for DevOps automation, starting with K8s alert triage and growing into GitOps automation. Phase 1: Grafana Cloud alerts (Talos homelab cluster) → agent investigates read-only (Mimir metrics, Loki logs, K8s API) → posts root-cause analysis in the same Slack thread. Later: onboarding teams via Kustomize-overlay PRs to the ArgoCD repo, PR review, GitHub-issue work. Hard requirements: provider-agnostic LLM layer, plugin-style agents, evals, observability, homelab→work portability, **permissive licensing only**.

## Core decision: buy the investigator, build the platform

**HolmesGPT** (CNCF sandbox, Apache-2.0, v0.36 July 2026) already implements the phase-1 investigation: agentic loop, 50+ read-only toolsets (Prometheus/Grafana/Loki/K8s/ArgoCD/GitHub), provider-agnostic via embedded LiteLLM, custom toolsets + first-class runbooks, single stateless FastAPI pod via Helm. Decision (framework report §4.5 + Opus review, aligned): **adopt-then-wrap**:

- **Phase 0 spike (first)**: deploy Holmes Helm chart in-cluster, CLI/API-only (`holmes ask` / one curl to `/api/chat`) against real alerts. **No Robusta, no Slack** — the spike answers "is AI triage good on my alerts?", nothing else. Throwaway.
- **Phase 1 (wrap)**: own thin platform around it — webhook receiver → Postgres ledger → worker calls Holmes `POST /api/chat` (`stream:false`, `response_format` JSON schema: root_cause, evidence[], confidence, recommended_actions) → own Bolt Socket-Mode app renders Block Kit and posts to `thread_ts`. Slack layer is OURS (Robusta's Slack sink is MIT/self-hostable, but adopting Robusta just for threading is heavyweight throwaway coupling — skipped on operational, not licensing, grounds).
- **Convergence**: Holmes stays behind a clean `Investigator` interface — later it's just the "k8s-investigator" agent behind the LangGraph supervisor, while new agents (PR review, onboarding) are built natively.

## What is explicitly DEFERRED (Opus corrections — do not build in phase 1)

| Deferred item | Introduce when |
|---|---|
| LangGraph StateGraph | Phase 2/3 — pays off only with `interrupt()` approvals + multi-agent routing. Phase-1 orchestration is a linear worker. |
| ~~LiteLLM proxy (standalone)~~ | **NOT deferred — user decision:** deploy the LiteLLM proxy from P0 and point Holmes at it. Provider choice becomes pure config (any upstream key, swappable anytime); central cost caps/budgets from day one. Uses the same Postgres; add Valkey (BSD-3, not Redis) only if routing features need it. |
| MCP tool gateway | Write phase (security report gates it at "design P1, enforce W"). Holmes uses internal toolsets; a gateway would front nothing. |
| Langfuse + Tempo tracing | When we have our own graph nodes worth tracing. Phase 1: Holmes's own traces + structured logs; DO carry OTel trace/correlation IDs on the envelope now (cheap). |
| pgvector RAG | Phase 1.5+; Holmes runbooks cover phase 1. |
| NATS, multi-tenancy, guardrail models, signed-intent binding, WORM audit sink, ZDR agreement | Write phase / work deployment per security phase-gating. |

## Day-1 seams (cheap now, painful later — MUST exist)

1. **Normalized `MessageEnvelope`** (source, tenant_id, conversation_id, thread_id, identity, auth_context, provider_context, trace) — from the user's reference sketch, validated by all three agents.
2. **Ledger behind an interface** — Postgres table, `SELECT … FOR UPDATE SKIP LOCKED`; dedupe on Grafana **`groupKey`**; retry + dead-letter columns. NATS is a later adapter swap.
3. **`Investigator` interface** — Holmes is swappable; the platform-convergence seam.
4. **Conversation/checkpoint key** = `f"{source}:{tenant_id}:{thread_id}"` (Slack `thread_ts`).
5. **Grafana notifies ONLY our webhook**; our service posts the alert message to Slack itself → we always own `thread_ts`, no correlation problem.

## Phase-1 architecture (1–2 weekends, solo)

```
Grafana Cloud webhook contact point
  → FastAPI receiver (validate, dedupe on groupKey, suppress status=resolved,
     per-fingerprint cooldown, circuit breaker: max investigations/hr, daily token budget)
  → Postgres ledger (SKIP LOCKED)
  → worker: build envelope → Investigator.investigate() → Holmes POST /api/chat
     (read-only SA, iteration caps, response_format JSON)
  → Bolt Socket-Mode app: Block Kit analysis → chat.postMessage(thread_ts)
```

All deployed by ArgoCD (Kustomize base + `homelab` overlay) on the Talos cluster; one Postgres. New repo structure: `app/` (receiver, worker, slack), `deploy/` (kustomize), `docs/research/`, `evals/fixtures/`.

**Cost/flap controls are phase-1 requirements, not nice-to-haves** (identified by review as the concrete homelab bill risk): resolved-suppression, per-fingerprint cooldown, max-investigations-per-hour, per-day token budget, Holmes iteration caps.

## Security (phase 1 — cannot defer)

- Holmes pod: dedicated ServiceAccount, ClusterRole `get/list/watch` only, **no `secrets`**, no exec/portforward/impersonate; `automountServiceAccountToken: false` + projected bound token; `kubectl auth can-i --list` as CI check.
- **Default-deny egress** NetworkPolicy on Holmes + worker pods; FQDN allowlist: LLM provider, Slack API, Grafana Cloud, K8s API only.
- Grafana Cloud **read-only Access Policy** (`metrics:read, logs:read, alerts:read`); Slack scopes `channels:read, channels:history, chat:write` only.
- Secrets via **SOPS+age** in Git; never in model context/logs; secret-regex redaction of retrieved log lines before they reach the model.
- Alert/log text treated as untrusted data (delimited, structured extraction first); audit log line per investigation; **pin the Holmes image version**.
- Accepted homelab risk (explicit): standard provider retention (no ZDR), Holmes self-audits internal tool calls, no guardrail model — injection in a read-only agent worst-cases to a wrong Slack message or an RBAC-denied read (a tripwire we log).

## Evals & replay harness (phase 1)

Capture real Grafana webhook payloads → `evals/fixtures/` → replay harness feeds the worker offline (Socket Mode needs no ingress, so the whole loop runs on a laptop against a test channel with a stubbed or real Holmes). Same mechanism = local dev loop AND the DeepEval golden set (Apache-2.0) that becomes the CI regression gate in phase 1.5. Holmes also ships its own eval/benchmark suite — use it during the spike.

## Licensing posture (user requirement: no future-risk licenses)

MIT/Apache/BSD/PostgreSQL only in the core stack — verified: LangGraph MIT, HolmesGPT Apache-2.0, Robusta OSS MIT, Bolt MIT, DeepEval Apache-2.0, mcp-grafana & kubernetes-mcp-server Apache-2.0, Postgres/pgvector PostgreSQL, SOPS MPL-2.0 (acceptable, file-level). Open-core used OSS-only: LiteLLM (MIT core), Langfuse (MIT except `ee/` — needed features verified in MIT core: tracing, datasets, evals/scores; the OTel GenAI seam keeps it swappable for any OTel backend, with **Grafana Cloud managed Tempo** as the licensing-clean fallback — NOT self-hosted Tempo, which is AGPLv3). Substitutions: **Valkey** (BSD-3) not Redis; **OpenBao** (MPL-2.0) not Vault (BUSL); **LLM Guard** (MIT) not Llama Guard (non-OSI). Grafana AGPL irrelevant (consumed as Grafana Cloud). No BSL/BUSL/SSPL anywhere.

## Roadmap

- **P0 (this week)**: LiteLLM proxy + Holmes spike, CLI/API only, real alerts. Holmes → LiteLLM proxy → upstream provider of choice (config-only swap). Go/no-go on investigation quality.
- **P1 (1–2 weekends)**: the wrap above. Success = useful root-cause analyses in-thread for top recurring alerts.
- **P1.5**: DeepEval CI gate from replay fixtures; agent registry + capability manifests (lock the plugin seam); pgvector RAG only when Holmes runbooks stop covering.
- **P2**: LangGraph supervisor + second read-only agent (PR-review reader or issue-triage), calling the already-running LiteLLM proxy; Langfuse+Tempo OTel tracing; tenancy groundwork.
- **P3**: write actions behind `interrupt()` → Slack Approve/Reject (exact diff shown): onboarding overlay PRs via GitHub MCP behind the governed gateway; vetted+pinned MCP servers; confused-deputy controls; all cluster change via GitOps PRs only.
- **Work port**: ESO+OpenBao, multi-tenancy, two-person prod rule, break-glass, ZDR/no-training agreement, OWASP ASI/MAESTRO threat-model pass.

## Verification

- **P0**: Holmes produces a correct root cause for ≥1 known historical alert (e.g., replay a real incident).
- **P1**: replay harness green on captured fixtures; end-to-end live test (fire a test alert → analysis lands in-thread); `kubectl auth can-i --list` shows only intended verbs; egress test (curl to disallowed FQDN from pod fails); flap test (re-fire same alert within cooldown → one investigation, one Slack thread); secret-redaction unit test on seeded log lines.

## Post-approval delivery (user instruction: "push the entire thing when ready")

**Target: a NEW dedicated repo** (user-confirmed; talos repo stays infra-only, its ArgoCD points at the new repo). Create repo → seed structure (`app/`, `deploy/`, `docs/research/`, `evals/fixtures/`) → copy both research reports + this plan into `docs/` → commit → push.
