# Licensing Review of the Recommended Stack

*Produced by the Opus architect-review agent, July 2026. Requirement: permissive licenses only — no copyleft, BSL/BUSL, SSPL, or non-OSI licenses with future risk.*

**Verdict: the licensing posture is strong.** Essentially the entire recommended stack is permissive (MIT/Apache-2.0/BSD/PostgreSQL/MPL). There are only five real flags, and every one has either a clean permissive substitute or is already neutralized by a seam the design has. Nothing here changes the architecture — a couple of component swaps and one strategic note about open-core.

## License table

| Component | License | Class | Ruling |
|---|---|---|---|
| **HolmesGPT** | **Apache 2.0** (verified — "Copyright 2025 Robusta Dev LTD") | Permissive | Clean. Adopt. |
| Robusta (only if used for spike Slack) | **MIT** (verified) | Permissive | Slack sink is OSS, not license-gated (see below). |
| LangGraph (OSS lib) | MIT | Permissive | Clean. Platform is commercial — self-host OSS chosen, so N/A. |
| Bolt for Python | MIT | Permissive | Clean. |
| Pydantic AI | MIT | Permissive | Clean. |
| **LiteLLM (core)** | **MIT** + `enterprise/` folder (commercial) | **Open-core** | Core is enough; see watch-item. |
| **Langfuse (core)** | **MIT** + `/ee` folder (commercial) | **Open-core** | Core is enough; see watch-item. |
| ClickHouse (Langfuse dep) | Apache 2.0 | Permissive | Clean. |
| **Redis** (LiteLLM/Langfuse dep) | **AGPLv3 / SSPL / RSALv2** dual (since Redis 8, May 2025) | Copyleft + source-available | **Substitute Valkey (BSD-3).** |
| Postgres + pgvector | PostgreSQL License | Permissive | Clean. |
| DeepEval | Apache 2.0 | Permissive | Clean. |
| Promptfoo | MIT | Permissive | Clean (now under OpenAI, still MIT). |
| grafana/mcp-grafana | **Apache 2.0** (verified) | Permissive | Clean. |
| grafana/loki-mcp | **MIT** (verified) | Permissive | Clean. |
| containers/kubernetes-mcp-server | Apache 2.0 | Permissive | Clean. |
| GitHub MCP server | MIT | Permissive | Clean (phase 3). |
| NATS JetStream | Apache 2.0 | Permissive | Clean (scale-up). |
| Cilium / ArgoCD / ESO / Sealed Secrets | Apache 2.0 | Permissive | Clean. |
| SOPS | MPL-2.0 | Weak copyleft (file-level) | Fine — no network/service copyleft. |
| age | BSD-3 | Permissive | Clean. |
| OpenTelemetry SDK/Collector | Apache 2.0 | Permissive | Clean. |
| **Grafana / Loki / Tempo** | **AGPLv3** | Copyleft | Irrelevant via Grafana Cloud managed; flag only if self-hosting Tempo. |
| **HashiCorp Vault** (work-phase option) | **BUSL-1.1** | Source-available, non-OSI | **Substitute OpenBao (MPL-2.0)** or cloud SM. |
| **Llama Guard** (optional guardrail) | **Llama Community License** | **Non-OSI**, use-restricted (700M-MAU clause) | **Avoid; use LLM Guard (MIT)** if a scanner is wanted. |
| NeMo Guardrails (enterprise option) | Apache 2.0 | Permissive | Clean. |
| Qdrant (RAG scale-up) | Apache 2.0 | Permissive | Clean. |

## The five flags, ruled

1. **Redis → Valkey (BSD-3).** Redis went BSD → SSPL (Mar 2024) → added AGPLv3 in Redis 8 (May 2025); it's now dual AGPL/source-available, which trips both the copyleft and source-available filters. **Valkey** (Linux Foundation fork, BSD-3, Redis-protocol compatible) is a drop-in for both LiteLLM's cache/routing store and Langfuse's Redis dependency. Rule: standardize on Valkey wherever "Redis" appears. Caveat: LiteLLM *semantic* caching needs the RediSearch module (Redis Stack, even more restrictively licensed) — not needed for this plan; plain caching works fine on Valkey.

2. **LiteLLM + Langfuse are open-core (MIT core + commercial folder) — flagged, but neutralized by design seams.** This is the only strategic licensing risk: both "central control-plane" components are VC-backed open-core, so features can migrate from OSS to the paid tier over time (LiteLLM has had community friction here). What this plan needs is entirely in the MIT core:
   - **LiteLLM MIT core covers:** provider routing/fallbacks, virtual keys, per-key budgets, rate limits, caching. **EE-gated (not needed in phase 1; matters only at work/multi-tenant):** admin-UI SSO/JWT auth, audit logs, SCIM, some guardrails.
   - **Langfuse MIT core covers:** tracing, datasets, evals/scores, prompt management. **EE-gated:** enforced enterprise SSO, fine-grained/project-level RBAC, audit logs, and automatic data-retention/purge policies — the last is the only one with phase-relevant pull (auto-deletion of traces holding cluster data), but it's scriptable.
   - **Why it's not a real risk:** the design instruments with **OTel GenAI conventions** (Langfuse swappable for any OTel backend) and targets an **OpenAI-compatible endpoint** (LiteLLM swappable). Those two seams cap the blast radius of any future gating. Keep them; don't build hard dependencies on either's proprietary API.

3. **Self-hosted Tempo is AGPLv3.** Irrelevant while using **Grafana Cloud managed** Tempo/Loki (SaaS consumption, not distribution). It only becomes a flag if self-hosting Tempo for the trace fan-out. Since **Langfuse (MIT) is the primary agent-trace store**, the Tempo fan-out is optional; if AGPL is a concern for the work deployment, send traces to Grafana Cloud's managed Tempo instead of self-hosting. Internal, unmodified self-hosting of AGPL software is generally fine regardless, but the managed path avoids the question entirely.

4. **Vault (BUSL-1.1) → OpenBao (MPL-2.0).** Only relevant at the work/prod phase (security report names Vault as an ESO backend). BUSL is source-available/non-OSI. **OpenBao** (Linux Foundation fork, MPL-2.0) is the drop-in, or use a cloud secret manager (managed — no license exposure). Phase 1 uses SOPS+age (MPL-2.0 + BSD-3). ESO itself is Apache 2.0.

5. **Llama Guard → LLM Guard (MIT).** The Llama Community License is non-OSI with use restrictions (acceptable-use policy + the >700M-MAU clause). Guardrail models are deferred defense-in-depth anyway; if an input/output scanner is ever wanted, use **LLM Guard (MIT)** — no model-weights license at all — or **NeMo Guardrails (Apache 2.0)**. Avoid Llama Guard's weights license.

## Robusta-Slack clarification

**Robusta core, including its Slack sink, is MIT and fully self-hostable — open-source, not SaaS-license-gated.** The paywall is on the hosted Robusta *SaaS* convenience and some platform UI/routing features, not the Slack integration itself. A phase-0 spike *could* get Slack threading via self-hosted Robusta OSS at zero license cost. The "skip Robusta for the spike" recommendation stands on **operational** grounds (heavyweight throwaway Helm deployment; threading is rebuilt in the wrap phase anyway), **not** licensing grounds.

## Bottom line

No licensing landmines in the recommended architecture. Three swaps as built — **Valkey for Redis**, **OpenBao (or cloud SM) for Vault**, **LLM Guard for Llama Guard** — prefer **Grafana Cloud managed** over self-hosting AGPL Tempo, and treat **LiteLLM/Langfuse open-core as a managed risk** held in check by the OTel and OpenAI-compatible seams already in the design. HolmesGPT (Apache 2.0), the MCP servers, LangGraph, Bolt, Postgres/pgvector, and the eval/secrets/networking tooling are all cleanly permissive.
