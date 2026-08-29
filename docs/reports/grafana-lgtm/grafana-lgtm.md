# Observability for the Agent Platform: Self-Hosted Grafana LGTM vs Grafana Cloud

**Report date:** 2026-08-29
**Scope:** Metrics, logs, and traces for the BYOA agent platform (lab + DC), including LLM/GenAI trace observability. Current state: Grafana Alloy in-cluster shipping to Grafana Cloud (account cap 15k active series, ~7.5k used). No self-hosted LGTM exists today.

---

## 1. Executive summary

**Verdict: hybrid.** Keep Grafana Cloud as the metrics/logs backend for the lab (you are at 50% of the series cap and it costs nothing to operate), but **deploy a self-hosted Tempo + Grafana OSS in the lab now for LLM traces**, because agent traces will carry prompt/completion content and tool-call payloads that should not leave the org boundary to a SaaS. For the DC, plan a **self-hosted LGTM deployment** (Loki + Tempo + Mimir or — see below — a leaner metrics choice), with per-team isolation via `X-Scope-OrgID` tenancy. This requires an explicit AGPL justification under the repo licensing policy; this report makes the case that it is justifiable (Section 7) and revisits the prior "prefer Cloud over self-hosted AGPL Tempo" ruling: **the prior ruling should be reversed for traces specifically**, because GenAI traces now contain payload data (prompts, completions, tool arguments) with a fundamentally different sensitivity profile than infrastructure telemetry.

Blunt findings a decision-maker needs:

1. **Grafana's GenAI/AI Observability product is Cloud-only** (public preview since 2026-04-21, OpenLIT-SDK-based). There is no OSS equivalent from Grafana Labs. Self-hosted LLM-trace UX in Grafana OSS is thin: one unsigned community plugin (agoda-com/llm-traces, 21 stars) or generic Tempo trace views. If rich LLM-trace UX matters more than stack consolidation, the honest answer is to pair the LGTM stack with a self-hosted **OpenLIT** (Apache-2.0) or accept the Cloud preview with content redaction.
2. **The LGTM stack is mid-rearchitecture in 2026.** Mimir 3.0 (Nov 2025) and Tempo 3.0 (June 2026) moved their scale-out modes to Kafka-based ingest; Loki 4.0's Kafka architecture was announced at GrafanaCON 2026 but is not GA (stable line is 3.7.x). At DC scale, "run LGTM" increasingly means "also run Kafka." Monolithic single-binary modes remain Kafka-free and are what the lab should use.
3. **MinIO is dead** (maintenance mode 2025-12-03, repository archived 2026-04-25). Any LGTM object-storage plan must use SeaweedFS (Apache-2.0), Garage (AGPL-3.0), Ceph RGW, or real S3 in the DC. Do not deploy MinIO for anything new.
4. **OTel GenAI semantic conventions are still not stable** (moved to a dedicated repo `open-telemetry/semantic-conventions-genai` in June 2026 with no tagged release as of mid-July 2026). Whatever you build must tolerate attribute renames.
5. **Multi-tenancy is LGTM's strongest card versus alternatives.** Loki/Mimir/Tempo all enforce per-tenant isolation and per-tenant limits via `X-Scope-OrgID`, and Alloy can set the tenant per pipeline. None of them do authentication — you must front them with an auth proxy (Keycloak-integrated) yourself. No permissive-licensed alternative matches this today: the Victoria stack (Apache-2.0) is multi-tenant for metrics/logs but its traces product is explicitly not production-ready; SigNoz (MIT core) gates SSO/RBAC behind its enterprise edition and has no real tenant isolation.

---

## 2. Architecture overview

### Current versions (verified 2026-08-29)

| Component | Latest stable | Date | License | Notes |
|---|---|---|---|---|
| Grafana OSS | 13.2.0 | 2026-08-18 | AGPL-3.0 | Grafana 13 launched at GrafanaCON 2026-04-21; 12.4.x/13.0.x/13.1.x still patched ([releases](https://github.com/grafana/grafana/releases)) |
| Loki | 3.7.7 | 2026-08-27 | AGPL-3.0 | 3.6.16 also patched same day; Loki 4.0 (Kafka-backed) announced, **not GA** ([releases](https://github.com/grafana/loki/releases)) |
| Mimir | 3.x (helm `mimir-distributed` 6.2.0, 2026-08-20) | 3.0 released ~2025-11 | AGPL-3.0 | Kafka "ingest storage" architecture now stable & preferred; classic architecture still supported, deprecation announced for a future release ([Mimir 3.0 blog](https://grafana.com/blog/grafana-mimir-3-0-release-all-the-latest-updates/), [classic architecture](https://grafana.com/docs/mimir/latest/get-started/about-grafana-mimir-architecture/about-classic-architecture/)) |
| Tempo | 3.0.x (3.0 released 2026-06-01; 2.10.x still patched) | 2026-06/08 | AGPL-3.0 | Ingester removed in 3.0; Kafka required **only in microservices mode** ([Tempo 3.0 blog](https://grafana.com/blog/tempo-3-0-release-all-the-latest-features/)) |
| Alloy | 1.19.2 | 2026-08-26 | **Apache-2.0** | The collector stays permissively licensed ([repo](https://github.com/grafana/alloy), [releases](https://github.com/grafana/alloy/releases)) |

### How the pieces fit

All three backends share the same design: stateless write path → (optionally Kafka) → object storage as the only durable store; horizontally scalable read path; a shared "overrides" mechanism for per-tenant limits. Grafana OSS is the query/dashboard layer via native data sources (Prometheus/Mimir, Loki, Tempo). Alloy is the collection agent: it already runs in your cluster and speaks OTLP in, and Loki-push / Prometheus-remote-write / OTLP out — pointing it at self-hosted backends instead of (or in addition to) Grafana Cloud is a config change, not an architecture change.

Deployment modes per component:

- **Monolithic / single binary**: all components in one process. Loki (`deploymentMode: Monolithic`, the Helm chart default), Mimir (monolithic mode, classic architecture, no Kafka), Tempo 3.0 monolithic ("no Kafka required. Everything runs in a single binary" — [Tempo 3.0 blog](https://grafana.com/blog/tempo-3-0-release-all-the-latest-features/)). All can use filesystem storage for lab use; object storage for anything real.
- **Simple Scalable (Loki)**: read/write/backend targets. **Being deprecated** — the Loki Helm docs state SSD mode will be removed before Loki 4.0 ([Helm concepts](https://grafana.com/docs/loki/latest/setup/install/helm/concepts/)). Do not build new automation on it.
- **Microservices / distributed**: per-component scaling. This is where the 2026 rearchitecture bites: Mimir 3.0 ingest-storage and Tempo 3.0 microservices put Kafka between distributors and the storage/read path (Tempo replaces ingesters with block-builders + live-stores and drops the RF3 requirement, cutting object-storage volume ~3x; Mimir claims up to 92% lower peak query memory with the new streaming query engine). Loki 4.0 will follow the same pattern (announced at GrafanaCON 2026: RF1 durability via Kafka, columnar storage, "20x less data scanned / 10x faster" — vendor claims, unverified).
- **`grafana/otel-lgtm` Docker image**: the whole stack in one container, explicitly for dev/demo ([repo](https://github.com/grafana/docker-otel-lgtm)). Useful for laptop experiments; not a GitOps artifact for the platform.

### Multi-tenancy mechanics (the part that matters for BYOA)

Verified from official docs ([Loki](https://grafana.com/docs/loki/latest/operations/multi-tenancy/), [Mimir](https://grafana.com/docs/mimir/latest/manage/secure/authentication-and-authorization/), [Tempo](https://grafana.com/docs/tempo/latest/operations/manage-advanced-systems/multitenancy/)):

- All three isolate tenants by the **`X-Scope-OrgID` HTTP header** on every write and read. Data is stored under per-tenant prefixes in object storage; queries only return the requesting tenant's data. Tempo multi-tenancy additionally requires running with a gRPC-capable frontend config and is enabled via `multitenancy_enabled: true`.
- **None of them authenticate.** The header is trusted as-is (`auth_enabled: true` merely *requires* the header). Enforcement must happen upstream: either (a) Alloy sets the tenant server-side — `loki.write { endpoint { tenant_id = "team-a" } }`, per-tenant `prometheus.remote_write` with an `X-Scope-OrgID` header, `otelcol.exporter.*` headers for Tempo — so workloads never choose their own tenant; or (b) a gateway/auth proxy in front of the backends maps identity → tenant header (the standard pattern; the Loki/Mimir Helm charts ship an optional nginx "gateway" that does basic-auth → header injection). For Keycloak integration this means an OIDC-aware proxy (e.g., oauth2-proxy or Envoy/agentgateway route) that validates the JWT and injects the tenant from a claim — **there is no off-the-shelf Grafana Labs OSS component that does OIDC→tenant mapping; you assemble it**. Note dynamic per-label tenant routing inside one Alloy pipeline is a long-standing gap ([alloy#521](https://github.com/grafana/alloy/issues/521)); the clean pattern is one pipeline (or one Alloy) per tenant, or tenant derived at the namespace level via `loki.process` stage.
- **Per-tenant limits/quotas**: all three support runtime "overrides" — per-tenant ingestion rate, active-series limits, query limits, retention. This is exactly the quota lever a multi-team platform needs (e.g., team A gets 50k series and 30-day retention; team B gets 10k and 7 days).
- **Grafana-side federation**: in Grafana OSS, the workable pattern is one data source per team with the tenant header hardcoded, plus folder/dashboard permissions. **But OSS has no data-source permissions** — any user in a Grafana org can query any data source in that org (Enterprise/Cloud feature; [docs](https://grafana.com/docs/grafana/latest/administration/data-source-management/), [OSS feature request grafana#110078](https://github.com/grafana/grafana/issues/110078)). The OSS workarounds are per-team Grafana **organizations** (hard walls, but orgs don't share dashboards/alerting and are an operational nuisance) or per-team Grafana instances (clean, cheap, GitOps-able — Grafana is stateless enough that one Deployment per team is realistic). **LBAC (label-based access control) for data sources is Cloud/Enterprise only** ([docs](https://grafana.com/docs/grafana/latest/administration/data-source-management/teamlbac/)). Rank this MAJOR, not BLOCKER: per-team instances or orgs are viable compensating controls at "internal teams of one org" scale.

---

## 3. Enterprise-readiness assessment

- **Maturity & track record**: LGTM components run Grafana Cloud itself at multi-tenant petabyte scale; they are among the most battle-tested OSS observability backends in existence. Loki/Mimir/Tempo descend from Cortex lineage (~2016 onward).
- **Governance**: single-vendor (Grafana Labs) open source — not CNCF. Release cadence is fast and security patching is demonstrably active (Loki 3.7.7 and 3.6.16 shipped security updates on 2026-08-27; Alloy 1.18.1 was a dependency-security release). Grafana Labs maintains overlapping support for multiple minor versions (Grafana minor releases supported ~9 months).
- **The 2026 caveat — architectural churn**: this is the wrong year to blindly adopt LGTM microservices modes. Mimir 3.0's classic architecture is on a deprecation path; Mimir 2→3 migration with ingest storage requires running parallel clusters and dual-writing ([community report](https://community.grafana.com/t/mimir-migrating-old-telemetry-data-to-new-kafka-based-ingest-storage-architecture/163888)); Tempo 2→3 removes whole config sections (`ingester`, `compactor`, `metrics_generator_client`) with a `tempo-cli migrate config` helper; Loki 4.0 will deprecate SSD mode. **Deploying monolithic modes now is safe; committing to a specific microservices topology now means redoing it within 12–18 months.** Starting fresh has one silver lining: you can adopt the new architectures directly at DC time and skip the migrations entirely.
- **Open-core seams**: the OSS/paid line is clean and stable — OSS gets the full storage/query engines; Enterprise/Cloud adds authn gateway (GEM/GEL tenant auth), data-source permissions, LBAC, fine-grained RBAC, reporting, and the AI Observability app. Nothing about the data path is gated, and the exit seam (OTLP in, PromQL/LogQL/TraceQL out) is open.

---

## 4. Limitations & blockers

### Scaling

- **[MAJOR] Kafka dependency at scale (2026 architectures).** Mimir 3.0 ingest-storage and Tempo 3.0 microservices require a Kafka-compatible broker; Loki 4.0 will too. For the DC this adds a stateful distributed system to operate (Strimzi-managed Kafka is Apache-2.0; Redpanda core is BSL — pick Strimzi if this lands). Compensating control: classic/monolithic modes avoid Kafka but are on borrowed time for the largest scale tiers. At "internal teams of one org" scale (likely < 1M series, < 100 GB/day logs), monolithic/small-distributed **without** Kafka remains adequate and supported today.
- **[MINOR] Object storage required for production.** Not a blocker, but MinIO's death (archived 2026-04-25, [issue #21714](https://github.com/minio/minio/issues/21714)) means the previously default answer is gone. SeaweedFS (Apache-2.0) is the recommended in-cluster substitute; in the DC, prefer whatever real S3-compatible storage the org already has (Ceph RGW if a Ceph estate exists).
- **[MINOR] Lab scale is a non-issue.** All three run single-binary with filesystem storage on a 2-node Docker-on-Mac cluster (see Section 8).

### Authentication / authorization

- **[MAJOR] No authn anywhere in Loki/Mimir/Tempo OSS.** `X-Scope-OrgID` is trusted blindly. You must build the OIDC→tenant enforcement layer (auth proxy + Alloy server-side tenanting + Cilium network policy so workloads cannot reach backend ports directly). This is well-trodden but it is *your* code/config to own and audit.
- **[MAJOR] Grafana OSS authz gaps**: no data-source permissions, no LBAC, fine-grained RBAC is Enterprise. Compensating controls: per-team Grafana orgs or instances; folder/dashboard permissions do exist in OSS. Grafana OSS *does* support OIDC login (generic OAuth) against Keycloak, including role mapping from claims — the SSO story itself is fine (verify `org_mapping` behavior for the multi-org pattern hands-on).

### Multi-tenancy / BYOA

- **[MINOR] Tenant isolation model itself is strong** (header-scoped storage + per-tenant overrides + cross-tenant query federation available in Mimir/Tempo if you ever want shared platform views). A future external-SaaS pivot would need the Enterprise gateway or a hardened custom proxy, but nothing about tenant-per-team today paints you into a corner — tenants are just strings.
- **[MAJOR] LLM-trace UX in OSS is weak.** Grafana's AI Observability (GenAI dashboards, evaluations, MCP dashboards) is **Grafana Cloud only, public preview** ([press release 2026-04-21](https://grafana.com/press/2026/04/21/grafana-labs-targets-the-ai-blind-spot-with-new-observability-tools-announced-at-grafanacon-2026/), [docs](https://grafana.com/docs/grafana-cloud/monitor-applications/ai-observability/introduction/)). In OSS you get raw TraceQL over `gen_ai.*` spans, plus the **agoda-com/llm-traces** plugin ([repo](https://github.com/agoda-com/llm-traces)): Apache-2.0, supports OpenInference/OTel-GenAI/Vertex conventions, requires Grafana ≥ 11.1 — but it is **unsigned** (needs `allow_loading_unsigned_plugins`), has ~21 stars and minimal activity. It is the only Tempo-native LLM-trace viewer found; treat it as a convenience, not a foundation. Compensating control: self-hosted OpenLIT (Apache-2.0, [repo](https://github.com/openlit/openlit)) as the LLM-specific UI, receiving the same OTLP stream tee'd from Alloy — it is literally the same SDK/conventions Grafana Cloud's product is built on.
- **[MINOR→MAJOR, external] GenAI semconv instability.** All GenAI conventions were deprecated in the main OTel semconv repo at v1.42.0 (2026-06-12) and moved to [`open-telemetry/semantic-conventions-genai`](https://github.com/open-telemetry/semantic-conventions-genai), which had **no tagged release** as of mid-July 2026. Dashboards/TraceQL queries keyed on `gen_ai.*` attributes will need maintenance as names shift. This hits Cloud and self-hosted equally.

---

## 5. Integration with this stack

- **Alloy (already deployed)**: the pivot point. Add `otelcol.receiver.otlp` → per-signal processors → fan out to Grafana Cloud and/or in-cluster backends. Tenanting: `loki.write.endpoint.tenant_id`, `X-Scope-OrgID` headers on `prometheus.remote_write` and `otelcol.exporter.otlphttp`. Watch [alloy#1164](https://github.com/grafana/alloy/issues/1164) (tenant_id vs basic-auth username interaction) if you combine tenancy with the nginx gateway.
- **PII/prompt redaction in Alloy**: two layers. (1) At the SDK/instrumentation layer, prompt/completion content is **off by default**; `OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT=true|span_only|event_only|span_and_event` opts in ([opentelemetry-instrumentation-openai-v2](https://pypi.org/project/opentelemetry-instrumentation-openai-v2/)). (2) In-pipeline, `otelcol.processor.transform` (OTTL: `delete_key`, `replace_pattern`, hashing) or `otelcol.processor.attributes` (delete/hash actions) can strip or mask `gen_ai.input.messages` / `gen_ai.output.messages` / tool arguments before export ([transform docs](https://grafana.com/docs/alloy/latest/reference/components/otelcol/otelcol.processor.transform/)). **Recommended platform policy: content capture on, Alloy strips content on the Grafana Cloud export path, keeps it on the in-cluster Tempo path.** This is precisely the hybrid's justification.
- **LiteLLM v1.77.3 (deployed)**: LiteLLM has a first-class OTel integration; its newer "OpenTelemetry v2" mode (`LITELLM_OTEL_V2=true`) emits GenAI-semconv spans with model, tokens, cost, and per-request proxy traces ([docs](https://docs.litellm.ai/docs/observability/opentelemetry_v2)). **Unverified whether OTel v2 exists in v1.77.3-stable** — it likely postdates that pin; plan a LiteLLM upgrade or use the v1 OTel callback initially. LiteLLM also exports Prometheus metrics (spend, tokens, budget per virtual key) — those go straight into the existing metrics path and are the cheapest first win.
- **kagent / HolmesGPT / agentgateway**: kagent agents (ADK-based) and agentgateway both emit OTLP traces/metrics — same Alloy funnel (details belong to the other pillar reports). HolmesGPT ships toolsets for Prometheus/Loki/Tempo/Grafana, so a self-hosted LGTM becomes *queryable by the SRE agent* — a genuine synergy: investigations can pull the same tenant-scoped telemetry the humans see. Toolset compatibility with tenant headers needs hands-on validation (unverified).
- **Keycloak (planned)**: Grafana OSS generic OAuth for humans; oauth2-proxy (or an agentgateway route, if that pillar lands) validating Keycloak-issued JWTs in front of Loki/Mimir/Tempo query APIs for programmatic access, mapping a team claim → `X-Scope-OrgID`.
- **Cilium default-deny (deployed)**: enforce that only Alloy and the auth proxy can reach backend ingest/query ports. This is what makes "Alloy sets the tenant" a security boundary instead of a convention.
- **No ingress in lab**: Grafana OSS via port-forward is fine. Note Grafana Cloud *can* query private data sources through Private Data source Connect (PDC, outbound SOCKS tunnel — no ingress needed), which would let Cloud dashboards read an in-cluster Tempo; PDC agent behavior on this lab topology is **unverified**.

## 6. Open-source alternatives

Honest comparison against the same criteria (license / multi-tenancy / footprint / LLM-trace UX / maturity):

| Stack | License | Multi-tenancy | Footprint | LLM-trace UX | Maturity |
|---|---|---|---|---|---|
| **LGTM** (self-hosted) | AGPL-3.0 (Alloy Apache-2.0) | Best-in-class (per-tenant isolation + quotas, all 3 signals) | Moderate; heavy at scale (Kafka trend) | Weak in OSS (unsigned plugin / raw TraceQL) | Very high |
| **VictoriaMetrics** 1.150.0 (2026-08-14) + **VictoriaLogs** 1.52.0 (2026-07-16) + **VictoriaTraces** 0.10.0 (2026-07-22) | Apache-2.0 (community); enterprise gates downsampling, etc. | Yes for VM cluster & VL & VT (`AccountID:ProjectID`) but **no per-tenant quota richness of Mimir**; single-node VM is single-tenant | Lightest of all candidates; no object storage needed | None (Jaeger-API into Grafana) | VM/VL: high. **VT: README says "work in progress," breaking changes expected — not production-ready** ([repo](https://github.com/VictoriaMetrics/VictoriaTraces)) |
| **SigNoz** (ClickHouse-based) | MIT core; **SSO(SAML/OIDC), fine-grained RBAC, Ingest Guard = paid Enterprise** ([pricing](https://signoz.io/pricing/)) | Effectively single-tenant per install; multi-team = multiple stacks or DIY routing | ClickHouse + collector + UI; moderate | **Good** — built-in LLM observability dashboards | Medium-high |
| **ClickStack / HyperDX** (ClickHouse Apache-2.0 + HyperDX MIT; acquired by ClickHouse 2025-03) | Permissive | Weak (org model, not telemetry-tenant isolation) | Moderate | Session-replay strength, not LLM-specific | Medium |
| **OpenObserve** | **AGPL-3.0** (since 2023-11) — no licensing advantage over LGTM | Basic orgs | Light (Rust, S3-backed) | Advertises LLM observability; traces/metrics still maturing | Medium |
| **Uptrace** | **AGPL-3.0** | Projects, not hard isolation | Light (ClickHouse) | Basic | Medium-low |
| **OpenLIT** (LLM-specific, not a general backend) | Apache-2.0 | Minimal | Light (ClickHouse + UI) | **Best self-hosted LLM UX** (traces, costs, evals, MCP) | Medium; young |

**Assessment.** Nothing beats LGTM *as the general observability platform* for this use case: the only permissive-licensed full-stack contender with real strength (Victoria) has no production trace store, and the license-motivated candidates (OpenObserve, Uptrace) are themselves AGPL, so they solve nothing on that axis while being far less proven. SigNoz's MIT core is attractive until you hit the SSO/RBAC paywall — for a Keycloak-centric platform that gate is disqualifying. Two honest carve-outs: (a) if the DC decision were *metrics+logs only* and AGPL were vetoed by counsel, **VictoriaMetrics+VictoriaLogs is a genuinely better operational choice than Mimir+Loki** (simpler, lighter, no Kafka, no object storage, Apache-2.0) and Grafana OSS/Alloy still front it — the loss is Mimir-grade per-tenant quota controls and Loki ecosystem parity; (b) for LLM-specific UX, **OpenLIT as a sidecar platform** beats anything Grafana OSS offers, at the cost of a second UI and its own ClickHouse. Jaeger v2 (Apache-2.0, CNCF) exists as a Tempo alternative but brings its own storage backend (no object-storage-native design) and an inferior LLM-trace story; it does not improve on Tempo except by license.

## 7. Licensing

Verified: **Grafana, Loki, Tempo relicensed Apache-2.0 → AGPL-3.0 on 2021-04-20** ([announcement](https://grafana.com/blog/grafana-loki-tempo-relicensing-to-agplv3/)); Mimir was born AGPL-3.0 (2022); **Alloy is Apache-2.0** ([repo](https://github.com/grafana/alloy)). Agoda's llm-traces plugin: Apache-2.0. OpenLIT: Apache-2.0. SeaweedFS: Apache-2.0. Garage: AGPL-3.0. VM/VL/VT community: Apache-2.0. SigNoz core: MIT (+proprietary EE). OpenObserve & Uptrace: AGPL-3.0.

**What AGPL actually implies here.** AGPL-3.0's §13 obligation triggers when users interact with a *modified* version over a network: you must offer those users the Corresponding Source of your modified version. For this platform:

- **Running unmodified upstream binaries** (Helm charts + config) as an internal service: configuration is not modification; the practical obligation is nil beyond preserving notices. This is the overwhelmingly common enterprise posture and carries low legal risk.
- **Offering it as a service to internal teams** of the same org does not change the analysis — and even under the most conservative reading ("internal users are 'users interacting remotely'"), the remedy is offering *them* source access to software you didn't modify, which is upstream's public repo.
- **The real constraints**: (1) never fork/patch LGTM components without being prepared to publish the patches; (2) AGPL does *not* reach across the network API — dashboards, agents, and apps querying Loki/Mimir/Tempo APIs are unaffected separate works; (3) if the platform ever serves *external* SaaS tenants, nothing changes so long as components stay unmodified.
- **Policy recommendation**: grant the explicit AGPL justification for **unmodified, GitOps-deployed LGTM server components**, recorded with a "no source patches without legal review" rule. The prior ruling preferring Grafana Cloud over self-hosted AGPL Tempo predates GenAI payloads living inside traces; the data-sovereignty argument now outweighs the license-caution argument, *specifically because the license risk is confined to unmodified server-side deployment*. If counsel maintains a blanket AGPL ban regardless, the fallback stack is VM+VL (Apache-2.0) for metrics/logs plus a compromise on traces (Jaeger v2, or content-redacted Grafana Cloud traces) — and that compromise should be named in the decision record as a cost of the ban.
- **Open-core gates to be aware of** (paid, not license issues): Grafana Enterprise/Cloud — data-source permissions, LBAC, fine-grained RBAC, team sync, reporting, AI Observability app, GEM/GEL authenticating gateways. VictoriaMetrics Enterprise — downsampling, automatic vmstorage rebalancing, etc. SigNoz EE — SSO/SAML/OIDC, RBAC, ingest guard.

## 8. Resource footprint

**Lab (2-node Talos-in-Docker on Apple Silicon) — realistic.** Everything ARM64. Monolithic, filesystem-backed, single-replica, via the official Helm charts under ArgoCD:

| Component | Requests (realistic) | Notes |
|---|---|---|
| Tempo (monolithic, 3.0 or 2.10) | 200m / 512Mi, 10Gi PVC | local-path PVC; no Kafka, no object store needed at lab volume |
| Grafana OSS 13.2 | 100m / 256Mi | port-forward; agoda plugin needs unsigned-allowlist |
| Loki (SingleBinary) — *only if* self-hosting logs in lab | 200m / 512Mi, 10Gi PVC | optional; Cloud logs are nowhere near the 50 GB cap |
| Mimir (monolithic, classic) — *defer* | 300m / 1Gi, 10Gi PVC | only needed when validating DC tenancy patterns |
| SeaweedFS — *defer* | 100m / 256Mi | only when object-storage paths need validating |

Minimal recommended lab addition (Tempo + Grafana OSS): **~0.3 CPU / ~0.8 Gi requests** — trivially fits. Full LGTM validation build: ~1–1.5 CPU / ~3 Gi requests, still fine on a MacBook but crowds the 2-node cluster alongside the agent stack; do it as a temporary ArgoCD app, not permanently.

**DC (multi-team).** Anchors from official sizing: the `mimir-distributed` Helm chart's `small.yaml` plan targets **1M active series** (replicated ingesters, multi-GiB per ingester; read the yaml headers — [production guidance](https://grafana.com/docs/helm-charts/mimir-distributed/latest/run-production-environment-with-helm/)); your platform is at 7.5k series today — 2–3 orders of magnitude below that. Realistic DC shape for "tens of internal teams, low-GB/day telemetry": Loki monolithic-HA or early-distributed (~3–6 pods, 2–4 CPU / 8–16 Gi total), Mimir classic small (~4–8 CPU / 16–32 Gi total) *or* VM cluster at roughly half that, Tempo 3.0 monolithic-HA (~1–2 CPU / 4–8 Gi), Grafana 2 replicas, plus S3-compatible storage (Ceph RGW or SeaweedFS; growth dominated by traces-with-content and logs — plan 100 GB–1 TB/yr initially with per-tenant retention overrides). Add Kafka (3 brokers, ~3 CPU / 12 Gi) **only** when adopting ingest-storage/Tempo-microservices at genuine scale. Total entry point: roughly **10–20 CPU / 40–80 Gi across replicas** — one decently sized VM triplet.

**Grafana Cloud cost curve (Pro, [pricing](https://grafana.com/pricing/), verified 2026-08)**: free tier is 10k series / 50 GB logs / 50 GB traces / 3 users / 14-day retention (your account shows a 15k cap — likely a legacy or promotional limit; **verify which contract you're actually on**). Pro: metrics from **$6.50/1k series/mo** beyond the included base ($19/mo minimum), logs and traces ≈ **$0.40/GB write + $0.05/GB process + $0.10/GB-mo retain** (~$0.55/GB effective at 30-day retention). Worked example, 5 teams: ~40k series, 150 GB logs/mo, 100 GB traces/mo (traces balloon fast once prompt content is captured — a 20 KB-attribute LLM call × 1M calls/mo is 20 GB on its own) → roughly **$220 metrics + $85 logs + $55 traces ≈ $350–400/mo**, plus per-user charges beyond 3 users, and 14-day free-tier retention won't survive audit requirements. Not scary money — the driver for self-hosting is prompt-content sovereignty and per-team isolation control, not cost, until the platform is much bigger.

## 9. Recommendations

**Now (lab):**
1. Keep Grafana Cloud for metrics + logs. Do not burn lab capacity replicating what works. Watch the series cap (7.5k/15k; LGTM self-monitoring and per-team agent metrics will eat it — set per-tenant `max_active_series`-style discipline early via Alloy relabeling/drops).
2. Deploy **Tempo monolithic + Grafana OSS 13.2** in-cluster (ArgoCD app, local-path PVC). Enable multi-tenancy from day one (`multitenancy_enabled: true`, per-team tenant IDs set by Alloy) even with one team — tenancy retrofits are painful; tenant strings are free.
3. Wire **LiteLLM → OTLP → Alloy → Tempo** with GenAI content capture ON, and an Alloy `otelcol.processor.transform` rule that strips `gen_ai.*` message content from anything exported to Grafana Cloud. Validate the agoda llm-traces plugin against real LiteLLM spans; if it disappoints, trial self-hosted OpenLIT fed from the same Alloy tee.
4. Record the **AGPL justification decision** (Section 7) in the repo licensing policy, superseding the prior Tempo ruling.

**DC (when it exists):**
5. Self-host the trace path unconditionally (prompt sovereignty). For metrics/logs, default to **Loki + Mimir-classic monolithic/small** for stack coherence — but make the VM+VL substitution a named, cheap fallback if AGPL is vetoed or Mimir's Kafka trajectory becomes mandatory before you're ready.
6. Object storage: the org's existing S3-compatible service, else SeaweedFS. **Never MinIO.**
7. Build the Keycloak → auth-proxy → `X-Scope-OrgID` layer once, in front of all three backends; per-team Grafana instances (or orgs) until/unless Enterprise LBAC is bought.
8. Adopt Kafka-based ingest-storage/Tempo-microservices only on demonstrated scale need; if adopting, use Strimzi.

## 10. Open questions (need hands-on validation)

- Is the 15k-series cap a legacy free tier, trial, or paid contract? Determines the real Cloud cost baseline.
- Does LiteLLM v1.77.3-stable include the OTel v2 (`LITELLM_OTEL_V2`) integration, or does it require an upgrade? What attribute cardinality does it emit (per-key labels could explode series)?
- Does the agoda llm-traces plugin render LiteLLM's span shape correctly on Grafana 13.2 (plugin tested against ≥11.1)?
- Grafana Cloud PDC tunnel from the no-ingress lab (outbound-only) — works under Cilium default-deny egress?
- Grafana OSS generic-OAuth `org_mapping` against Keycloak for the multi-org isolation pattern — exact OSS behavior on 13.x.
- HolmesGPT toolsets against tenant-scoped (header-required) Loki/Tempo endpoints.
- Tempo 3.0 monolithic on ARM64 local-path storage under sustained agent-trace load (live-store behavior without object storage) — the 3.0 monolithic path is young (June 2026).
- Grafana Cloud AI Observability preview: pricing at GA, and whether evaluations require shipping prompt content to Cloud (it almost certainly does — which is the whole objection).
