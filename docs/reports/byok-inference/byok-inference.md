# BYOK LLM Inference at Platform Level — LiteLLM Evaluation

**Date:** 2026-08-29 · **Scope:** bring-your-own-API-key access to hosted LLM providers (Anthropic, OpenAI, Bedrock) for internal teams, with platform-level routing, metering, budgets, and audit. Currently deployed: LiteLLM proxy v1.77.3-stable (DB-backed, virtual keys with budgets/rate limits) against Postgres 17.5.

---

## 1. Executive summary

**Keep LiteLLM as the metering and budget system of record — nothing else in open source does its job — but the deployment we have today is a liability, and the "teams bring personal keys" framing of BYOK is a provider-ToS violation that must be redesigned.**

The blunt version, in five points:

1. **No OSS alternative replicates LiteLLM's core**: virtual keys with dollar-denominated budgets, per-team spend tracking persisted to Postgres, custom cost maps, and 100+ provider breadth — all in the MIT-licensed free tier. Envoy AI Gateway v1.0 and agentgateway (in Kubernetes mode) do *token-count* rate limiting only — no dollars, no durable spend ledger; agentgateway's v1.5.0 dollar-budget policies are standalone-mode only, with the K8s budget CRD and spend dashboards paid Solo Enterprise; Portkey's OSS gateway has no virtual keys or budgets at all (those live in its paid platform); Helicone is in maintenance mode after being acquired by Mintlify (March 2026); BricksLLM is too small and of uncertain maintenance; Kong gates token-aware rate limiting behind Enterprise; OpenRouter is a hosted service and disqualified by policy. The prior internal conclusion — **agentgateway in front for protocol/authz, LiteLLM behind as system of record** — is validated by this research (§6).
2. **v1.77.3-stable is ~11 months and ~21 minor versions behind** (latest stable: [v1.98.0, 2026-08-23](https://github.com/BerriAI/litellm/releases)) and predates LiteLLM's April 2026 security-hardening wave. It is affected by the privilege-escalation-to-RCE chain (CVE-2026-47101/47102/40217, complete fix only in v1.83.14-stable) and the weak-password-hashing/`/config/update` fixes (v1.83.0). It is *not* affected by the actively exploited pre-auth SQL injection CVE-2026-42208 (introduced in v1.81.16) — by luck of being too old. **Upgrade is the single most urgent action** (§9).
3. **LiteLLM's security track record is poor**: 16 CVEs across 2024–2026, a pre-auth SQLi exploited in the wild within 36 hours of disclosure, and a PyPI supply-chain compromise (litellm 1.82.7/1.82.8, ~40 minutes live, March 2026). BerriAI's response has improved (bug bounty, external audit by Veria Labs, disclosure blog), but the pattern says: treat the proxy as a sensitive internal workload — never network-exposed, image pinned by digest, default-deny egress, admin UI not reachable from tenant namespaces.
4. **LiteLLM is mid-rewrite.** The project is migrating its data path to a Rust core (`litellm-rust`), with `/chat/completions` and `/v1/messages` scheduled for Sep 1, 2026, router functions Sep 15, and **full server replacement Dec 1, 2026** ([migration announcement](https://docs.litellm.ai/blog/litellm-rust-launch)). The performance upside is real (sub-1 ms claimed overhead vs ~7.5 ms Python), but a platform should not ride a rewrite: pin a post-CVE-fix, pre-rewrite stable and re-validate deliberately after the dust settles.
5. **BYOK must mean "per-team provider credentials owned by the platform," not "engineers paste personal keys."** Anthropic's own tenancy answer is [Console workspaces](https://platform.claude.com/docs/en/manage-claude/workspaces): up to 100 per organization, each with workspace-scoped API keys, monthly spend caps, per-model-tier rate limits, and usage/cost reporting by `workspace_id`. The right design is one org account → one workspace per team → workspace key stored (encrypted) in LiteLLM → teams only ever see LiteLLM virtual keys (§2.3).

Open-core risk is real but manageable: the features we need day-to-day (virtual keys, teams, budgets, rate limits, spend logs, Prometheus metrics, OTel, tag routing, custom pricing) are in the free tier *today*; JWT auth on the proxy, audit logs, SSO beyond 5 users, org-level admin, secret-manager read/write, and scheduled key rotation are paid (§7). The compensating pattern for the biggest gap (JWT auth) is exactly the layering already proposed: Keycloak-issued JWTs are validated at agentgateway, and LiteLLM virtual keys remain an internal platform credential.

---

## 2. Architecture overview

### 2.1 How LiteLLM proxy works

LiteLLM proxy is a Python (FastAPI/uvicorn) server — with a Rust core progressively taking over the data path in 2026 — that exposes OpenAI-compatible endpoints (plus native `/v1/messages` for Anthropic) and translates to 100+ providers. Components:

- **Postgres** — system of record: virtual keys (stored **hashed**), teams, users, budgets, model/credential config written via API, and the `LiteLLM_SpendLogs` ledger ([what is stored in the DB](https://docs.litellm.ai/docs/proxy/db_info)).
- **Redis 7.0+** (Valkey should work; unverified — see §10) — required only for **multi-instance** deployments: shares rate-limit counters, router state, and response cache across replicas. Without it, each replica enforces limits independently ([production guide](https://docs.litellm.ai/docs/proxy/prod)).
- **config.yaml / DB-stored model list** — deployments with `litellm_params` (provider, upstream key, api_base, optional custom pricing).
- **Router** — load balancing, fallbacks, retries, cooldowns across deployments of the same model group; tag-based routing (free, `enable_tag_filtering`) to pin requests to specific deployments ([tag routing](https://docs.litellm.ai/docs/proxy/tag_routing)).

**Request flow:** client presents virtual key → auth lookup (hash match, DB + in-memory/Redis cache) → budget and tpm/rpm checks (budget *reservation*: estimated cost checked pre-request, reconciled post-response — reduces but does not eliminate concurrent overrun, [budgets doc](https://docs.litellm.ai/docs/proxy/users)) → router selects deployment → provider call with the **upstream key attached to that deployment/credential** → cost computed from the model cost map (overridable per model via `input_cost_per_token`/`output_cost_per_token`, free tier — [custom pricing](https://docs.litellm.ai/docs/proxy/custom_pricing)) → spend written to Postgres (batched, default every 60 s in prod config) + emitted to Prometheus/OTel callbacks. Budget exhaustion returns a **401** `ExceededTokenBudget` error; budget resets are evaluated on a ~10-minute cycle, so a "30d" budget can be exceeded slightly at the boundary.

**Key material handling:** virtual keys are stored hashed (not reversible). Upstream provider credentials, model `litellm_params`, and DB-stored env vars are **encrypted at rest** using `LITELLM_SALT_KEY` (recommended) or, absent a salt key, the master key doubles as the encryption key. With a salt key set, master-key rotation is a config change + restart, no re-encryption; without one, rotation requires `POST /key/regenerate` re-encrypting all stored credentials. Master-key rotation is free-tier; *scheduled* virtual-key rotation and secret-manager read/write (OpenBao/Vault, AWS KMS, etc.) are **enterprise** ([master key rotations](https://docs.litellm.ai/docs/proxy/master_key_rotations), [secret managers](https://docs.litellm.ai/docs/secret)). In OSS, upstream keys therefore live encrypted in Postgres, injected via env vars from Kubernetes Secrets (which can themselves be sourced from OpenBao via external-secrets — the integration point just moves out of LiteLLM).

### 2.2 Per-team upstream credentials — what LiteLLM actually supports

Two mechanisms, both newer than our v1.77.3:

1. **Per-team/project credential routing** ([docs](https://docs.litellm.ai/docs/proxy/credential_routing)) — credentials stored once in a central credentials table; teams reference them by name in team metadata (`model_config.defaultconfig.<provider>.litellm_credentials`). Resolution precedence: client-side creds in request body → project model-specific → project default → team model-specific → team default → deployment default. Disabled by default (`enable_model_config_credential_overrides: true`). This is exactly the BYOK-per-team shape we want: same model name (`claude-sonnet-5`) resolves to *that team's* Anthropic workspace key. **The docs page does not state the introducing version or tier** — verify hands-on before depending on it (§10).
2. **Client auth-header pass-through** ([forward_client_headers](https://docs.litellm.ai/docs/proxy/forward_client_headers), **v1.82+**) — forwards `x-api-key`/`api-key`/`x-goog-api-key` from the client to the provider instead of using proxy-configured keys. This is "true" pass-through BYOK, but the docs are silent on whether spend tracking still works when the client's key is used, and it hands raw provider keys to every workload. **Not recommended** as the platform pattern: it defeats central custody, rotation, and probably metering.

Fallback that works on *any* version including v1.77.3, pure OSS: define **separate model deployments per team** (`claude-sonnet-5-team-a` with team A's key) and restrict each team's virtual keys/teams to their models. Cruder (model-name proliferation), but zero new features required.

### 2.3 The right BYOK tenancy design (provider side + platform side)

**Provider terms rule out personal keys.** Anthropic's usage policies treat account sharing as a violation, and OpenAI's service terms restrict redistribution of API access similarly; both push organizations toward their org/workspace constructs ([OpenAI service terms](https://openai.com/policies/service-terms/)). An internal platform routing traffic over keys minted from engineers' *personal* accounts mixes consumer/individual terms with organizational use and breaks attribution, billing, and data-handling assumptions. This is a compliance constraint on the whole "teams bring personal keys" idea — the platform should never accept them.

**The compliant, and operationally better, design** (verified against [Anthropic workspaces docs](https://platform.claude.com/docs/en/manage-claude/workspaces)):

```
Anthropic org account (company-owned, one commercial agreement)
  └─ Console workspace per team (≤100/org; per-workspace monthly spend cap,
     per-model-tier rate limits, usage/cost API grouped by workspace_id)
       └─ workspace-scoped API key  ──stored encrypted──▶  LiteLLM credential
            └─ LiteLLM team (budget, tpm/rpm)  ──▶  virtual keys per agent
                 (minted by the existing mint script: $-budget, rpm, tpm)
```

This gives **two independent layers of spend control** (Anthropic workspace cap = hard backstop the platform can't bypass; LiteLLM budget = fine-grained, per-agent, near-real-time), **two layers of rate limiting** (workspace limits isolate teams from each other *at the provider* — the noisy-neighbor fix, see §4.3), and reconcilable metering (LiteLLM SpendLogs vs Anthropic Usage & Cost API per `workspace_id`, plus the `anthropic-workspace-id` response header for spot checks). OpenAI has an analogous projects/organization structure; Bedrock is different in kind — credentials are IAM (SigV4), so "per-team key" becomes "per-team IAM role/access key on the deployment," which LiteLLM's deployment-level AWS credentials support, and chargeback can additionally lean on AWS cost allocation tags.

The OSS tenancy hierarchy inside LiteLLM is effectively **teams → users → keys**. An organization layer above teams exists in the product but org-level administration ("Organizations, org & team admins, delegated admin roles") is listed as **enterprise** ([enterprise docs](https://docs.litellm.ai/docs/enterprise)); docs are ambiguous on how much of the org object works in OSS (§10). For a single-org internal platform this is a MINOR gap: one LiteLLM "instance = the org," teams are the tenancy unit. It becomes a real gap only if this platform later serves multiple business units with delegated administration — note it as a future seam.

---

## 3. Enterprise-readiness assessment

**Project & governance.** LiteLLM is built by BerriAI (YC W23), ~57.5k GitHub stars, MIT-licensed core with a commercial `/enterprise` directory ([repo](https://github.com/BerriAI/litellm)). Governance is a two-founder venture-backed company, not a foundation — no CNCF-style neutrality, and the open-core boundary is theirs to move (it has moved; see Prometheus history in §7). Release cadence is aggressive: weekly stable minors plus dev/rc builds ([release cycle](https://docs.litellm.ai/docs/proxy/release_cycle)); latest stable **v1.98.0 (2026-08-23)**.

**Release quality.** Mixed, and this is a considered judgment, not a cheap shot: the issue tracker runs >1,000 open issues; the weekly cadence ships regressions (the SQLi CVE-2026-42208 was *introduced* in v1.81.16 and shipped for ~7 weeks); real-world reports show meaningful proxy overhead under load ([issue #21046](https://github.com/BerriAI/litellm/issues/21046): ~16 → ~9 req/s through the proxy on a small VM at 500 concurrent). The `-stable` channel and a record-and-replay provider test harness (added mid-2026) are genuine improvements. Practical posture: **pin a chosen stable, upgrade deliberately on a monthly-ish cycle after reading release notes, never track weeklies.**

**CVE history (the load-bearing part).** 16 CVEs across 2024–2026 per the GitHub Advisory Database. The 2026 highlights:

| CVE | Severity | Nature | Affected | Fixed |
|---|---|---|---|---|
| [CVE-2026-42208](https://github.com/advisories/GHSA-r75f-5x8p-qvmc) | 9.3 Critical | **Pre-auth SQL injection** in API-key verification; exploited in the wild ~36 h after disclosure ([Sysdig](https://www.sysdig.com/blog/cve-2026-42208-targeted-sql-injection-against-litellms-authentication-path-discovered-36-hours-following-vulnerability-disclosure)) | v1.81.16–v1.83.6 (**v1.77.3 not affected**) | v1.83.7 (2026-04-19) |
| CVE-2026-47101 + 47102 + 40217 | 9.9 chain | Route-authz bypass → self-promotion to `proxy_admin` → guardrail sandbox escape = **RCE** ([Obsidian write-up](https://www.obsidiansecurity.com/blog/litellm-privilege-escalation-rce)) | includes v1.77.3 | complete only in **v1.83.14-stable** (2026-04-25) |
| CVE-2026-35030 | Critical | OIDC cache-collision auth bypass (`token[:20]` cache key), only with `enable_jwt_auth` | JWT-auth deployments | v1.83.0 |
| CVE-2026-35029 + password storage | High | Any authed user could hit `/config/update`; unsalted SHA-256 passwords, pass-the-hash ([hardening post](https://docs.litellm.ai/blog/security-hardening-april-2026)) | includes v1.77.3 | v1.83.0 |
| Supply chain (no CVE) | — | PyPI packages litellm 1.82.7/1.82.8 compromised via Trivy CI dependency; live ~40 min on 2026-03-24 ([disclosure](https://docs.litellm.ai/blog/security-update-march-2026)) | those two wheels | quarantined |

BerriAI's handling has matured under pressure: coordinated-disclosure blogs, a bug bounty ($1,500–3,000 critical), scrypt password storage, and an engagement with Veria Labs for ongoing auditing. But the two-month gap between the Feb 19 report and the Apr 25 complete fix of the RCE chain, and a pre-auth SQLi shipping in a stable line, mean the **compensating controls are non-negotiable**: cluster-internal only (no Ingress — true in the lab by construction), Cilium default-deny both directions, image pinned by digest (not tag) to defang supply-chain surprises, admin UI unreachable from tenant namespaces, `disable_error_logs` considered, and Postgres query auditing available.

**Production track record.** Widely deployed as the de-facto OSS LLM gateway (the ecosystem — Coder, HolmesGPT, countless internal platforms — standardizes on it). It is production-proven *in exactly our configuration*: single-purpose internal proxy, DB-backed keys, modest RPS. Reports of pain concentrate at high concurrency and large SpendLogs tables (§4.1).

**The Rust migration.** The README now bills LiteLLM as "Rust core with Python SDK." Verified staging ([blog](https://docs.litellm.ai/blog/litellm-rust-launch), [issue #31263](https://github.com/BerriAI/litellm/issues/31263)): OCR Aug 15, `/messages` + `/chat/completions` Sep 1, router Sep 15, **full server replacement Dec 1, 2026**. Claimed numbers (vendor benchmark, [their post](https://docs.litellm.ai/blog/rust-ai-gateway-benchmarks)): ~0.05 ms added overhead vs ~7.5 ms for the Python path, ~6,800 RPS at ~32 MB peak memory. If it lands cleanly this erases the main scaling criticism; until then it is schedule risk on every weekly release. Auth, callbacks, and budget logic remain in Python during the transition — precisely the code with the CVE history — so the rewrite is not a security reset either way.

---

## 4. Limitations & blockers

### 4.1 Scaling

- **MAJOR — SpendLogs write amplification.** One row per request; at high traffic the table can reach "hundreds of GB in a month" and outrun autovacuum ([issue #15360](https://github.com/BerriAI/litellm/issues/15360), [PR #17742](https://github.com/BerriAI/litellm/pull/17742)). Mitigations exist but note the tiers: batched writes every 60 s (free, prod default), `disable_spend_logs: true` keeps aggregate cost metrics but drops per-request rows (free — kills per-request chargeback detail), and **automated retention/deletion of spend logs is enterprise-flagged** ([spend-log retention](https://docs.litellm.ai/docs/proxy/spend_logs_deletion)). Compensating control in OSS: own the retention ourselves with native Postgres range partitioning on `startTime` + `DROP TABLE` of old partitions, or a cron delete. This is an operations task to plan for the DC, not a reason to reject.
- **MAJOR (DC) / N/A (lab) — Redis required for correct multi-replica limits.** Without shared state each replica enforces budgets/rpm/tpm independently (limits effectively multiply by replica count) ([prod guide](https://docs.litellm.ai/docs/proxy/prod)). DC deployment needs Valkey (per repo licensing policy Redis→Valkey; protocol-compatible, but LiteLLM-with-Valkey is unverified — §10) and, at ≥1000 RPS, the Redis transaction buffer to avoid Postgres deadlocks on concurrent spend updates. The lab's single replica needs none of this.
- **MINOR→MAJOR with scale — Python-path overhead.** ~7.5 ms added latency per request (vendor's own measurement) is noise against multi-second LLM calls; the real cost is throughput per pod under concurrency ([issue #21046](https://github.com/BerriAI/litellm/issues/21046)). Scale horizontally (1 uvicorn worker/pod, more pods, HPA at 60% CPU). The Rust core, if it lands, moots this.
- **MINOR — budget enforcement granularity.** Reservation-based checks plus a ~10-min reset sweep mean small overruns at boundaries and under concurrency bursts. The Anthropic workspace spend cap is the hard backstop.

### 4.2 Authentication / authorization

- **MAJOR — JWT/OIDC auth on the proxy is enterprise.** OSS clients must authenticate with virtual keys; validating Keycloak-issued JWTs directly at LiteLLM ([JWT auth](https://docs.litellm.ai/docs/proxy/jwt_key_mapping)) is paid. Compensating control (and the better architecture anyway): **agentgateway terminates/validates Keycloak JWTs at the platform edge; LiteLLM virtual keys are internal plumbing credentials** held by the platform per agent. Given CVE-2026-35030 lived in the JWT path, not being able to enable it is almost a feature.
- **MAJOR — audit logs are enterprise.** No OSS record of *admin* actions (who minted/deleted keys, changed budgets). Compensating controls: drive all key/team mutations through the GitOps'd mint script so Git history + K8s API audit is the audit trail; Postgres logs the rest. Imperfect (UI/API changes bypass it) — lock the admin UI down to platform operators.
- **MINOR — admin UI SSO limited to 5 users free** ([pricing](https://www.litellm.ai/pricing)); fine while the platform team is small, budget for enterprise or accept local-admin-only beyond that.
- **MAJOR (posture, not feature) — the proxy's own attack surface**, per the CVE record in §3. The controls listed there are mandatory, not optional hardening.

### 4.3 Multi-tenancy / BYOA

- **MAJOR (design, solvable) — noisy neighbor on shared provider credentials.** If all teams ride one org-default Anthropic key, one team's burst consumes the org's provider rate limit and every team 429s. Fix at the provider: per-team workspace keys with per-workspace rate limits (§2.3) so throttling is contained; fix at LiteLLM: per-team tpm/rpm caps below the workspace limits, plus multiple deployments/fallbacks. With both layers, BLOCKER → managed.
- **MAJOR (version gap) — our v1.77.3 has none of the per-team-credential machinery** (credential routing, header pass-through v1.82+). Today's deployment can only do the "separate model deployments per team" fallback. The upgrade unlocks the clean design.
- **MINOR — no org layer / delegated admin in OSS** (§2.3). Single-org tenancy fits teams-as-tenants; flag for external multi-tenancy later.
- **MINOR — Bedrock asymmetry.** IAM/SigV4 rather than API keys; per-team isolation means per-team IAM credentials on deployments and IRSA-style credential plumbing. Workable, just different — don't promise "same BYOK flow" for Bedrock.

**Net:** no BLOCKERs for single-org internal use *provided* the upgrade happens and the workspace-per-team provider design is adopted. The current v1.77.3 deployment, unpatched and long-lived, is the closest thing to a blocker in this whole area.

---

## 5. Integration with this stack

- **agentgateway (protocol edge):** validated layering — agentgateway owns MCP/A2A, tool-level authz, and Keycloak JWT validation; it forwards LLM traffic to LiteLLM carrying the agent's virtual key. agentgateway's own LLM controls cannot replace LiteLLM as system of record, and the split is mode-dependent (cross-checked with the agentgateway evaluation): in **Kubernetes mode**, OSS gives API-key auth plus a Redis-backed rate-limit server enforcing **token budgets only** — no dollar budgets, no spend ledger; real token/dollar budget policies (agentgateway **v1.5.0**) are **standalone-mode only**; and the K8s budget CRD, spend dashboards, and key-management UI are **paid Solo Enterprise** ([agentgateway rate limits](https://agentgateway.dev/docs/standalone/main/configuration/resiliency/rate-limits/)). Duplicate token-limiting at both layers is optional defense-in-depth; keep budgets solely in LiteLLM to avoid two sources of truth.
- **A2A overlap worth knowing:** LiteLLM itself now ships an OSS **A2A agent gateway** (introduced [v1.80.8-stable, 2025-12-06](https://docs.litellm.ai/release_notes/v1.80.8-stable/v1-80-8); serves A2A 0.3 or 1.0 wire format per agent via a2a-sdk 1.x, with per-team/per-key access gating and spend attribution through the same virtual-key machinery — [A2A docs](https://docs.litellm.ai/docs/a2a); note the config key changed from `agent_list` to `agents` after v1.95.0). This strengthens LiteLLM's position as the system of record — agent invocations can be metered like LLM calls — but it does not change the layering: agentgateway remains the protocol edge/authz layer, and running two A2A gateways would duplicate responsibility. Treat LiteLLM's A2A support as a fallback if agentgateway's A2A path disappoints, not as a parallel deployment.
- **Keycloak:** OSS LiteLLM cannot consume Keycloak JWTs directly (§4.2); the integration point is agentgateway. Keycloak SSO for LiteLLM's admin UI works free up to 5 users.
- **Observability (Grafana Cloud today, LGTM candidate):** Prometheus metrics are currently free-tier — `litellm_spend_metric`, input/output token counters, remaining-budget and remaining-rate-limit gauges per key/team/model, latency histograms ([prometheus docs](https://docs.litellm.ai/docs/proxy/prometheus)). **Cardinality warning:** per-key × per-model label combinations will eat into the 15k active-series Grafana Cloud cap as agent count grows — relabel/drop per-key series at Alloy, keep per-team.
- **OTel emission — version matters, and there are two generations:**
  - **What our pinned v1.77.3 runs (OTel "v1" integration):** verified from [source at the v1.77.3-stable tag](https://raw.githubusercontent.com/BerriAI/litellm/v1.77.3-stable/litellm/integrations/opentelemetry.py) — prompt/completion content is emitted as OpenLLMetry-style **indexed span attributes**: `gen_ai.prompt.{n}.role` / `gen_ai.prompt.{n}.content` and `gen_ai.completion.{n}.role` / `gen_ai.completion.{n}.content` / `gen_ai.completion.{n}.finish_reason`, with optional log events `gen_ai.content.prompt` / `gen_ai.content.completion` behind an `enable_events` flag. Content is disabled via `litellm.turn_off_message_logging` or the callback's `message_logging` setting. This is **not** conformant with the official OTel GenAI semantic conventions — a PII-redaction processor targeting v1.77.3 must match the indexed `gen_ai.prompt.*`/`gen_ai.completion.*` pattern.
  - **OTel v2 (opt-in, `LITELLM_OTEL_V2=true`):** a rewrite that follows the official GenAI semconv — content lands in **`gen_ai.input.messages`** / **`gen_ai.output.messages`** (or `llm.input_messages`/`llm.output_messages` depending on the active vocabulary mapper), capture governed by `OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT` (`no_content` default / `span_only` / `event_only` / `span_and_event`), with a legacy-compat mapper (`LITELLM_OTEL_LEGACY_COMPAT`) that double-emits old keys during migration ([OTel v2 docs](https://docs.litellm.ai/docs/observability/opentelemetry_v2), [migration guide](https://docs.litellm.ai/docs/observability/opentelemetry_v2_migration)). OTel-standard tracing shipped in the **v1.86.0** line (["OTel-Standard Tracing" release, 2026-06](https://docs.litellm.ai/release_notes/v1.86.0/v1-86-0)); free tier. **Conclusion: semconv-conformant spans require the LiteLLM upgrade** — one more reason for recommendation 1.
  - Caveat shared with the LGTM pillar: the OTel GenAI semantic conventions themselves are **not stable** (moved to a dedicated semantic-conventions repo in June 2026, no tagged release), so even v2's "conformant" attribute names may shift; keep the redaction matcher configurable.
- **kagent / BYOA agents:** each deployed agent gets a minted virtual key (the existing mint script already does budgets/rpm/tpm) bound to its team; agent → agentgateway → LiteLLM. Nothing new needed beyond wiring team membership into the mint script.
- **HolmesGPT:** already a LiteLLM client; becomes just another team ("platform-sre") with its own workspace key and budget.
- **Showback dashboards:** build from `LiteLLM_SpendLogs` in the existing Postgres (per-team/key/model spend over time) with Grafana's Postgres datasource; cross-check monthly against Anthropic's Usage & Cost API per `workspace_id`. **Unverified:** exact SpendLogs schema stability across the 1.77→1.98 migration — inspect after upgrading.

---

## 6. Open-source alternatives

Compared on the criteria that matter for *this* function: virtual keys + dollar budgets in OSS, durable spend ledger, provider breadth, multi-tenant hierarchy, license, operational weight.

| Candidate | Version (Aug 2026) | Virtual keys + $-budgets in OSS | Spend ledger | Providers | License | Verdict |
|---|---|---|---|---|---|---|
| **LiteLLM** | v1.98.0 | ✅ full | ✅ Postgres | 100+ | MIT (+commercial `/enterprise`) | Keep, upgraded |
| **[Envoy AI Gateway](https://aigateway.envoyproxy.io/docs/capabilities/traffic/usage-based-ratelimiting/)** | v1.0 (2026-06-23) | ❌ token-count limits per `x-tenant-id`; **no dollar budgets** | ❌ Redis counters only, no chargeback persistence | major hosted + AWS cred chain | Apache-2.0 (CNCF/Envoy) | Best-engineered edge (stable v1 CRDs, hardened by Tetrate/Bloomberg/Nutanix; OTel GenAI semconv) — but it's a *limiter*, not a *meter*. Would still need a spend system behind it. Strongest future candidate if LiteLLM's open-core squeezes us. |
| **agentgateway** | v1.5.0 (this stack's edge) | ❌ in K8s mode (token limits per key via CEL/Redis RLS); token/$ budget policies standalone-only; K8s budget CRD + spend dashboards = paid Solo Enterprise | ❌ | LLM routing present, narrower | Apache-2.0 | Complementary, not a replacement — validates the layered design. |
| **[Portkey gateway](https://github.com/Portkey-AI/gateway)** | OSS repo, 12.9k★ | ❌ **virtual keys, budgets, spend analytics are hosted/enterprise-only**; OSS is routing/fallbacks/guardrails | ❌ in OSS | 250+ | MIT (gateway only) | Open-core with the *metering* half withheld — exactly the half we need. No. |
| **[Helicone](https://www.helicone.ai/blog/joining-mintlify)** | — | partial | ✅ (hosted-oriented) | broad | Apache-2.0 | **Acquired by Mintlify 2026-03; maintenance mode** (security/bugfix only, no roadmap). Disqualified. |
| **[BricksLLM](https://github.com/bricks-cloud/BricksLLM)** | 1.2k★ | ✅ keys with spend + rate limits | ✅ | OpenAI/Anthropic/Azure/vLLM | MIT | Right feature shape, wrong project health: tiny community, unclear 2026 maintenance cadence, no team/tenancy depth. Too risky as a foundation. |
| **Kong AI Gateway** | — | ❌ **AI Rate Limiting Advanced (token-aware) and AI plugins are Kong Enterprise** | enterprise analytics | broad (enterprise) | OSS core + paid plugins | Paid where it counts. No. |
| **OpenRouter** | hosted | ✅ (their keys/limits) | ✅ (their ledger) | widest | proprietary SaaS | **Disqualified**: traffic and prompts leave the network, platform fee on credits/BYOK, no self-host, conflicts with the portability-to-regulated-DC requirement (consistent with the prior repo ruling). At most a future *upstream* behind LiteLLM for long-tail models. |

**Verdict on the field:** LiteLLM's free tier is, uncomfortably but genuinely, the only OSS package where per-consumer dollar budgets, durable spend accounting, and wide provider translation coexist. Every alternative either meters in tokens (Envoy AI GW, agentgateway), withholds metering for the paid tier (Portkey, Kong), is unmaintained-by-policy (Helicone) or under-maintained (BricksLLM), or is hosted (OpenRouter). The prior "agentgateway in front, LiteLLM behind as system of record" conclusion **stands**, with one refinement: if LiteLLM's open-core line moves against us (e.g., Prometheus or spend features re-gate), **Envoy AI Gateway v1.0 + a thin custom spend ledger** is the credible exit, and the seams to preserve now are OpenAI-compatible client config and OTel-based usage export.

---

## 7. Licensing

- **LiteLLM:** MIT for the core; `/enterprise` directory under a commercial license in the same repo ([repo](https://github.com/BerriAI/litellm)). Fits the "open-core acceptable if seams allow exit" policy — seams (OpenAI-compatible API, OTel, Postgres data we own) are intact.
- **Paid gates as of 2026-08 ([enterprise docs](https://docs.litellm.ai/docs/enterprise), [pricing](https://www.litellm.ai/pricing)):** SSO+SCIM beyond 5 users, JWT/OIDC request auth, audit logs with retention, organizations & delegated org/team admins, secret-manager read/write + scheduled key rotations, tag-based **budgets** and model-specific budgets per key, per-key/team logging routing, spend-log retention automation, region-outage alerting, IP ACLs, multi-region, custom branding. **Free:** virtual keys, teams, users, budgets + tpm/rpm at key/team/user level, fallbacks/load balancing, tag-based **routing**, custom pricing/cost-map overrides, Prometheus metrics, OTel, Slack/Teams/webhook budget alerts (webhooks beta: `budget_crossed`, `threshold_crossed`, `projected_limit_exceeded`, `spend_tracked` — [alerting](https://docs.litellm.ai/docs/proxy/alerting)), master-key rotation, guardrails incl. Presidio PII masking.
- **Tier drift is a live risk:** Prometheus metrics were announced as enterprise-gated during 2025, then appear back in the free tier on the current pricing page and docs. Whatever we depend on from the free list, re-verify at every upgrade; scrape-level dependence on `litellm_spend_metric` should have a fallback (spend queries straight off Postgres).
- **Alternatives:** Envoy AI Gateway Apache-2.0 (CNCF-governed — the only foundation-owned option in the table); agentgateway Apache-2.0; Portkey gateway MIT (metering withheld); BricksLLM MIT; Helicone Apache-2.0; Kong open-core; OpenRouter proprietary.

---

## 8. Resource footprint

**Lab (2-node Talos-in-Docker on a MacBook):** already running, and correctly sized: 1 replica, no Redis needed (single instance enforces limits alone), existing Postgres 17.5. Official guidance is 1 vCPU / **4 Gi** per pod — the 4 Gi floor is Prisma's query-engine memory ratchet, not throughput ([prod guide](https://docs.litellm.ai/docs/proxy/prod)); if the lab pod runs tighter than that today and hasn't OOMed, fine, but expect the upgrade (bigger schema, Rust artifacts in the wheel) to want the full 4 Gi. Storage: SpendLogs at lab request volumes is negligible on local-path.

**DC (multi-team production):** 2–3 replicas × 1 vCPU/4 Gi (one uvicorn worker each, HPA on 60% CPU), a small Valkey (shared limit state — single instance + PDB is enough to start; limits degrade to per-replica rather than fail closed if it's down — verify that failure mode, §10), Postgres with the SpendLogs table **range-partitioned by month from day one** plus a retention job, batched spend writes, `disable_error_logs`. Rough storage math: SpendLogs rows are O(1–2 KB) without prompt storage — at 1M requests/month that's ~1–2 GB/month before indexes; keep `store_prompts_in_spend_logs` off (content belongs in OTel with redaction, not the billing ledger). Alerting via the free Slack/webhook budget events wired to the platform's alert route.

---

## 9. Recommendations

**Lab, now:**
1. **Upgrade LiteLLM v1.77.3 → latest stable (v1.98.0)** — this is security-motivated, not feature greed: v1.77.3 sits behind the entire April 2026 fix wave including a 9.9 RCE chain. Test the Prisma DB migration against a copy of the lab Postgres first; verify the mint script, virtual-key auth, budget enforcement, and Prometheus names survive. Pin by image digest.
2. **Hold at that pin through the Rust cutover window** (server replacement scheduled 2026-12-01); re-evaluate one stable release *after* the replacement ships and the first regression wave clears.
3. **Prototype the per-team credential design:** create a second Anthropic Console workspace, store its key as a LiteLLM credential, and validate per-team credential routing end-to-end (feature flag `enable_model_config_credential_overrides`) — this settles the version/tier open question empirically. If it turns out gated, fall back to per-team model deployments.
4. **Wire OTel after the upgrade, using the v2 integration** (`LITELLM_OTEL_V2=true`, `OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT=no_content`) and confirm the emitted `gen_ai.input.messages`/`gen_ai.output.messages` attribute names against a live trace, so the observability pillar builds redaction against reality. Do not build redaction against v1.77.3's `gen_ai.prompt.{n}.content` shape — it changes with the upgrade.
5. **Relabel Prometheus at Alloy**: drop per-virtual-key series, keep per-team/model, protecting the 15k series cap.

**DC prerequisites (defer, but decide now):**
6. Adopt the **workspace-per-team provider model** as policy: platform-custodied workspace keys, provider-side spend caps and rate limits per team, no personal keys accepted — write this into the platform onboarding contract.
7. DC deployment shape per §8: multi-replica + Valkey, partitioned SpendLogs with self-managed retention, GitOps-driven key/team mutations as the audit-log substitute.
8. **Budget line item:** if compliance requires true admin audit logs or >5 SSO users, price LiteLLM Enterprise against the cost of the Envoy-AI-Gateway-plus-own-ledger exit before renewing the architecture for the DC.

**Do not:** expose the proxy beyond the cluster; enable client key pass-through (`forward_llm_provider_auth_headers`) as the tenant-facing pattern; store prompts in SpendLogs; track weekly releases.

---

## 10. Open questions (need hands-on validation)

1. **Credential-routing version and tier** — the [docs page](https://docs.litellm.ai/docs/proxy/credential_routing) states neither; recommendation 3 resolves it empirically.
2. **Organizations in OSS** — enterprise docs list org admins as paid, but how much of the org object (creation, org-scoped budgets) functions in the free tier is ambiguous.
3. **Valkey compatibility** — LiteLLM docs say "Redis 7.0+"; Valkey is protocol-compatible and expected to work with redis-py, but untested here. Also verify the failure mode when the shared cache is down (per-replica limits vs fail-closed).
4. **Spend-tracking accuracy under streaming + concurrency** — budget reservation reconciliation and streamed-response token counting should be spot-checked against Anthropic's Usage & Cost API for one team over a week.
5. **SpendLogs schema stability across the 1.77→1.98 migration** and whatever the Rust server replacement does to it — the showback dashboards depend on this schema.
6. **Prometheus tier stability** — free today; it moved before. Check at every upgrade.
7. **1.77.3→1.98.0 migration path itself** — 21 minors of Prisma migrations in one jump is the riskiest single step; rehearse on a DB copy (no documented breaking changes found, but absence of documentation is not absence of breakage).
8. **OTel v2 span/attribute shape on the upgraded version** — the GenAI semconv is itself unstable (moved to a dedicated semantic-conventions repo June 2026, no tagged release), and v2's vocabulary mappers can emit either `gen_ai.*` or `llm.*` message keys; capture a live trace and fix the contract with the LGTM pillar before building redaction.
9. **Bedrock per-team IAM plumbing** — deployment-level AWS credentials per team is supported on paper; validate with a second set of scoped IAM keys.
