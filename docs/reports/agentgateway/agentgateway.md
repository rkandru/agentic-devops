# agentgateway as the A2A/MCP Gateway — Evaluation Report

**Date:** 2026-08-29 · **Evaluated version:** agentgateway v1.5.0 (released 2026-08-27) · **Author context:** gateway seam for a multi-team BYOA platform on Talos/K8s (see shared research brief)

---

## 1. Executive summary

**Verdict: adopt agentgateway (OSS, Apache-2.0) as the MCP/A2A gateway seam, and keep LiteLLM behind it as the system of record for BYOK virtual keys and budgets.** The prior internal conclusion ("layer both") **holds up under current evidence**, with one nuance: agentgateway v1.5.0 added real per-API-key token *and dollar* budgets — but only in **standalone mode** (SQLite/Postgres-persisted), not in the Kubernetes distribution, where "virtual keys" are a composition of API-key auth + an external Redis-backed rate-limit server + Prometheus, with **no spend ledger**. Dollar budgets as a Kubernetes CRD exist only in paid Solo Enterprise (`EnterpriseAgentgatewayBudget`). So for a K8s GitOps platform, LiteLLM remains the key/budget system of record.

What makes agentgateway the right control point:

- **Governance is now genuinely neutral**: donated to the Linux Foundation on 2025-08-25 and subsequently accepted into the LF's Agentic AI Foundation (AAIF) with a TSC charter. Apache-2.0, OpenSSF best-practices badge, a serious published CVE policy that explicitly treats cross-tenant/namespace crossings as vulnerabilities.
- **The MCP feature set is real and shipped in OSS**: stdio→streamable-HTTP conversion, virtual-MCP federation of many servers behind one endpoint, MCP spec 2026-07-28 support (since v1.4.x), JWT validation against any OIDC JWKS (Keycloak has first-party docs), CEL authorization down to individual tool names, and RFC 8693 / RFC 7523 token exchange for backend auth — verified in docs and release notes, not marketing.
- **It became standalone**: as of kgateway 2.3.0, the Kubernetes control plane migrated into the agentgateway repo. It is now a self-contained Gateway API implementation (own GatewayClass, xDS, CRDs) — no kgateway dependency.

Honest caveats: v1.0.0 GA was only 2026-03-16, so the K8s control plane has ~5 months of GA history; A2A support is real but far thinner (and thinner-documented) than MCP; the famous 36k-QPS number is a **vendor-run benchmark against a mock backend**; and Cilium coexistence has **no documented evidence either way** — it must be validated hands-on in the lab. The strongest alternative is Envoy AI Gateway v1.0 (CNCF, June 2026), which is credible but equally young in its MCP layer and has no A2A-first story and no budget primitives at all.

---

## 2. Architecture overview

### Data plane

agentgateway is a single Rust binary (Tokio, Hyper, Tonic, cel-rust) acting as a proxy for HTTP, gRPC, **MCP**, **A2A**, and **LLM** traffic ([design blog, 2026-06-04](https://agentgateway.dev/blog/2026-06-04-designing-agentgateway-unified-gateway/)). Release assets ship `linux-amd64`, `linux-arm64`, `darwin-arm64`, and Windows binaries (verified on the [v1.5.0 release](https://github.com/agentgateway/agentgateway/releases/tag/v1.5.0)) — Apple Silicon lab compatible.

### Two deployment modes

1. **Standalone** ([docs](https://agentgateway.dev/docs/standalone/latest/)): binary/Docker with a local config file and a built-in UI. v1.5.0 adds "hybrid storage" (SQLite or Postgres) persisting API keys and budget state.
2. **Kubernetes** ([docs](https://agentgateway.dev/docs/kubernetes/latest/)): a built-in Go control plane — this is the mode that matters for this platform. Per the [architecture docs](https://agentgateway.dev/docs/kubernetes/main/about/architecture/):
   - A controller (krt reactive collections) watches Gateway API resources (Gateway, HTTPRoute, GRPCRoute, TCPRoute, TLSRoute, ListenerSet) plus agentgateway CRDs: **`AgentgatewayBackend`**, **`AgentgatewayPolicy`**, **`AgentgatewayParameters`**.
   - An **xDS server** (delta ADS over gRPC) streams agentgateway-native resource types (Binds, Listeners, Routes, Backends, Policies) — not Envoy types — to proxies.
   - A **deployer** provisions one proxy Deployment per `Gateway` using the `agentgateway` GatewayClass; workload/service overridable via `AgentgatewayParameters` (replicas, service type, etc.).

**kgateway history (important for stale docs):** kgateway acted as agentgateway's control plane through kgateway 2.2. Starting with **kgateway 2.3.0 the control plane moved into the agentgateway repo**, and kgateway refocused on Envoy; kgateway APIs are no longer supported for agentgateway ([kgateway integration docs](https://kgateway.dev/docs/integrations/agentgateway/)). The K8s docs are now versioned in lockstep with the data plane (currently [1.5.x](https://agentgateway.dev/docs/kubernetes/latest/)); older `kubernetes/2.2.x` doc URLs refer to the kgateway-era distribution.

### MCP proxying

Verified in [MCP docs](https://agentgateway.dev/docs/standalone/latest/mcp/) and [connect docs](https://agentgateway.dev/docs/standalone/latest/mcp/connect/):

- **Transports:** stdio (runs a local MCP server as a subprocess and exposes it over the network — the stdio→streamable-HTTP conversion), and streamable HTTP with automatic session management.
- **Federation ("Virtual MCP"):** federates multiple MCP servers into one unified virtual MCP backend; alternatively expose servers on separate paths of one gateway.
- **OpenAPI→MCP:** exposes OpenAPI endpoints as MCP tools.
- **Spec currency:** full MCP protocol **2026-07-28** support landed in [v1.4.0 (2026-07-27)](https://github.com/agentgateway/agentgateway/releases), with compat fixes in v1.4.1.
- MCP-aware guardrails/ext-authz can filter and mutate MCP method calls.

### A2A proxying

agentgateway routes to A2A servers and "securely exposes their skills," applying the same policy machinery ([agent connectivity docs](https://agentgateway.dev/docs/standalone/latest/agent/)). **Caveat:** the A2A documentation is markedly thinner than MCP's — several A2A doc URLs 404 as of 2026-08-29, the supported A2A spec version is not stated anywhere I could verify, and an A2A policy-resolution regression ([#1486](https://github.com/agentgateway/agentgateway/issues/1486), since closed) suggests A2A gets less test coverage than MCP. Treat A2A support as functional-but-second-class; validate in the lab.

### LLM routing

Per the [LLM provider docs](https://agentgateway.dev/docs/standalone/latest/llm/about/): **20+ native providers** (OpenAI, Anthropic, Bedrock, Azure, Gemini, Vertex AI, Copilot, Cohere, Ollama, Groq, Mistral, OpenRouter, Together AI, xAI, Fireworks, DeepSeek, …), a generic OpenAI-compatible "custom provider" (covers vLLM, LM Studio, Perplexity), unified ingress in both OpenAI Chat Completions and Anthropic Messages formats with cross-format conversion (v1.5.0 added Anthropic Messages→OpenAI Responses, native Gemini `generateContent`, prompt-cache marker translation). Virtual models support weighted/failover/conditional routing; regex prompt guards and OpenAI inline moderation are in OSS (v1.5.0); OTel logs/traces capture bodies and token usage.

### Request flow (K8s mode, this platform's shape)

Client/agent → Gateway listener (JWT validated against Keycloak JWKS) → route match (HTTPRoute in team namespace) → `AgentgatewayPolicy` (CEL authz, e.g. tool-level MCP RBAC; optional token exchange for backend credential) → `AgentgatewayBackend` (MCP server / A2A agent / LLM provider — or LiteLLM as an OpenAI-compatible backend) → OTel metrics/traces/logs out.

---

## 3. Enterprise-readiness assessment

**Maturity.** Pre-1.0 until 2026-02; **v1.0.0 GA 2026-03-16**; steady monthly minor cadence since (v1.1.0 Apr, v1.2.0 May, v1.3.0 Jun, v1.4.0 Jul, v1.5.0 Aug 2026), with prompt patch releases (verified from the [releases API](https://github.com/agentgateway/agentgateway/releases)). That is fast, healthy movement — but also means every claim in this report is ~6 months old at best, and v1.5.0 contained six breaking changes (JWT claim strictness, ReferenceGrant enforcement, policy merge semantics, token-count normalization). Expect churn; pin versions in GitOps.

**Governance.** Created by Solo.io; **donated to the Linux Foundation 2025-08-25** ([LF press release](https://www.linuxfoundation.org/press/linux-foundation-welcomes-agentgateway-project-to-accelerate-ai-agent-adoption-while-maintaining-security-observability-and-governance)); subsequently accepted into the LF's **Agentic AI Foundation** ([approved proposal](https://github.com/aaif/project-proposals/issues/11)). TSC-based charter. Maintainer diversity is real but Solo-weighted: 3 of the core maintainers are Solo.io, plus one from a large financial institution, with two Microsoft contributors on a maintainer track; the proposal claims 250+ contributors across 50+ orgs (AWS, Cisco, Huawei, IBM, Microsoft, Red Hat, Apple, Alibaba, Salesforce). **Solo.io still steers the roadmap in practice** — mitigated by the LF charter and Apache-2.0.

**CVE handling.** A published, unusually thoughtful [SECURITY.md](https://github.com/agentgateway/agentgateway/blob/main/SECURITY.md): private advisory reporting, explicit vulnerability-vs-bug classification principles, and — directly relevant here — the statement that *"crossing a boundary between tenants, namespaces, or operator personas may still be a vulnerability when the attacker lacks authority on the affected side."* Multi-tenancy is a promised security boundary, not an afterthought.

**Production track record.** Claimed adopters: Microsoft, Adobe, T-Mobile, Expedia, Swissquote, Zalando, UBS (quotes in LF press release and AAIF proposal); 5M image pulls. These are **vendor/foundation claims** — I found no independent, detailed production case study. Treat as directional.

---

## 4. Limitations & blockers

### Scaling

| Issue | Rank | Detail |
|---|---|---|
| Benchmark numbers are vendor-run | MINOR | The circulating **36,933 QPS** figure comes from agentgateway's own [June 2026 benchmark vs LiteLLM](https://agentgateway.dev/blog/2026-06-26-benchmarking-agentgateway-vs-litellm/) (agentgateway 1.3, Fortio, 32 connections, 1 KB payloads, **mock LLM backend**, hardware unspecified): 36,933 QPS / P99 1.97 ms / 22 MB RAM vs LiteLLM's 3,198 QPS / P99 32 ms / 11.8 GB. The [design blog](https://agentgateway.dev/blog/2026-06-04-designing-agentgateway-unified-gateway/) further claims ~500k QPS at 512 connections. Direction is credible (Rust vs Python); absolute numbers are **unverified vendor claims**, and the post itself concedes inference-dominated workloads won't see the difference. |
| Token-budget rate limiting needs external state | MAJOR (compensating control: deploy Valkey) | In K8s mode, per-key token budgets require an external rate-limit server (Redis-backed per [virtual-keys docs](https://agentgateway.dev/docs/kubernetes/main/llm/cost-controls/virtual-keys/)) — extra infrastructure, and per the repo's substitution policy that means Valkey. Global/distributed rate limiting is enterprise-only. |
| HA story is standard but young | MINOR | Control plane supports multi-replica with leader election (default on); proxy replicas/HPA via `AgentgatewayParameters` and Helm ([advanced settings](https://agentgateway.dev/docs/kubernetes/main/install/advanced/)). No published large-scale HA war stories yet. |

### Authentication / authorization

| Issue | Rank | Detail |
|---|---|---|
| Keycloak JWT validation | none — works | First-party docs for Keycloak in both [standalone](https://agentgateway.dev/docs/standalone/main/integrations/auth/keycloak/) and [Kubernetes](https://agentgateway.dev/docs/kubernetes/main/mcp/auth/keycloak/) modes: remote JWKS (`/realms/<realm>/protocol/openid-connect/certs`), issuer/audience checks via `AgentgatewayPolicy`, plus OIDC browser auth and MCP resource-metadata flows. *Verified from docs, not hands-on.* |
| RFC 8693 token exchange | none — shipped in OSS | `backendAuth.oauthTokenExchange` covers **RFC 8693 token exchange, RFC 7523 JWT bearer, and Entra on-behalf-of**. **First shipped in [v1.4.0 (2026-07-27)](https://github.com/agentgateway/agentgateway/releases/tag/v1.4.0)** — release notes name "RFC 8693 OAuth 2.0 token exchange and the RFC 7523 JWT bearer grant" plus **Kubernetes controller support**, custom token types, and OAuth 2.1 exchange defaults; also ID-JAG / Cross App Access and native Entra ID MCP auth. **v1.5.0 (2026-08-27) refined it**: `requested_token_type` is now optional (matching the RFC 8693 default) and Cross App Access takes a configurable `subjectToken.tokenType`. Announced as "upcoming" in the [2026-07-12 blog](https://agentgateway.dev/blog/2026-07-12-agentgateway-token-exchange-jwt-assertion-entra-obo/); the blog predates the tag. This is real, not marketing. **Keycloak-side constraints to design around** (from the Keycloak evaluation): Standard Token Exchange is GA since Keycloak 26.2 but is **same-realm only, confidential clients only, and has no `actor_token`** — so the gateway-executed exchange assumes a **single-realm** design, and true "agent acting for user" delegation is not GA on the Keycloak side. Whether the two interoperate end-to-end is **unverified** — top lab item. |
| Enterprise-gated auth extras | MINOR | Built-in STS, SAML subject assertions, gateway-hosted MCP consent screens, and enterprise OAuth scope-restriction policies are Solo Enterprise only ([Solo docs](https://docs.solo.io/agentgateway/latest/about/overview/)). None are required when Keycloak is the IdP (Keycloak *is* the STS). |
| CEL authz granularity | MINOR | CEL policies reach individual MCP tools (`jwt.sub == "alice" && mcp.tool.name == "get_me"`) via `AgentgatewayPolicy → backend.mcp.authorization` ([tool-access docs](https://agentgateway.dev/docs/kubernetes/latest/mcp/tool-access/)). Group/role claims from Keycloak work since arbitrary JWT claims are addressable. Limitation: policy is CEL-in-YAML — no policy testing framework, no OPA-style unit tests. Compensate with CI validation of rendered policies. |

### Multi-tenancy / BYOA

| Issue | Rank | Detail |
|---|---|---|
| Namespace-scoped tenancy model exists | none — works (on paper) | Standard Gateway API sharing: one platform-owned `Gateway`, team `HTTPRoute`s in their own namespaces attach to listeners; **ListenerSets** supported; cross-namespace backend references require `ReferenceGrant` (enforcement tightened in v1.5.0 — previously laxer, which was effectively a tenancy hole). Policies and backends are namespaced CRDs targeting local resources, so each team owns its routes, `AgentgatewayBackend`s, CEL policies, and credential Secrets. The security policy explicitly names tenant/namespace crossings as a vulnerability class. |
| **No per-tenant spend/budget accounting in OSS K8s mode** | MAJOR (compensating control: LiteLLM) | The K8s OSS "virtual keys" pattern = API-key auth (SHA-256-hashed keys in ConfigMap/Secret) + external rate-limit server for **token** budgets + Prometheus counters. **No dollar budgets, no spend ledger, no key-management UI** — the docs themselves note LiteLLM/Portkey offer this as a single abstraction ([virtual-keys docs](https://agentgateway.dev/docs/kubernetes/main/llm/cost-controls/virtual-keys/)). Standalone-mode v1.5.0 budgets (rolling token *or dollar*, Postgres-persisted, block-or-audit) don't apply to the K8s distribution; the K8s equivalent is the paid `EnterpriseAgentgatewayBudget` CRD. **This is the load-bearing fact for the LiteLLM layering decision.** |
| UI in K8s OSS mode | MINOR | The rich UI (playgrounds, dashboards, tracing views) is standalone-mode and/or enterprise; OSS K8s operation is CRD/GitOps-first with Grafana for observability. For this platform that's arguably a feature. |
| A2A maturity | MAJOR (for the A2A half of the mandate) | See §2 — A2A works but is under-documented, spec version unpinned, and less exercised than MCP. If A2A traffic becomes central before this matures, revisit. |
| External SaaS multi-tenancy later | MINOR | Nothing in the model (namespaced CRDs, per-listener isolation, hashed keys) obviously blocks a later move to external tenants, but OSS has no org/tenant object; that would be built in Keycloak realms + namespaces. |

---

## 5. Integration with this stack

- **LiteLLM (deployed, v1.77.3):** Layer as previously concluded — agentgateway in front as the protocol/auth/authz control point; LiteLLM behind as an OpenAI-compatible `AgentgatewayBackend`, remaining the **system of record for BYOK virtual keys, dollar budgets, and spend attribution**. Evidence basis: §4 multi-tenancy row. Do **not** give teams agentgateway-native LLM provider backends for BYOK, or spend tracking bifurcates. Note the double-hop adds one proxy traversal; per the (vendor) benchmarks agentgateway's overhead is ~2 ms P99 — negligible against inference. *Unverified: end-to-end latency of the chain in the lab.*
- **Keycloak (planned):** agentgateway is ready for it — JWT/JWKS validation docs exist for Keycloak specifically (both modes), and MCP authn supports OAuth resource-server flows. Token exchange against Keycloak's RFC 8693 endpoint is documented generically but **not Keycloak-specifically verified**.
- **kagent (under evaluation):** kagent and agentgateway are siblings (both Solo-originated, both in CNCF/LF orbits); kagent's docs use agentgateway as the recommended MCP egress. Natural pairing: kagent agents' MCP tool calls and A2A endpoints routed through agentgateway. *Not independently verified in this research; the kagent report owns that seam.*
- **Grafana observability (Alloy → Grafana Cloud today):** agentgateway emits OTel traces (with outbound spans since v1.5.0), Prometheus metrics (protobuf negotiation + native histograms in v1.5.0), and rich LLM logs. Ship via Alloy. **Watch the 15k active-series cap**: per-key/per-tool metric labels can explode cardinality — start with relabel drops and no per-key descriptors in Grafana Cloud.
- **Cilium 1.19.5 (eBPF kube-proxy replacement):** **No documented compatibility issues found** — a GitHub issue search for "cilium" in the agentgateway repo (2026-08-29) returns only 4 unrelated closed issues, and no docs mention it. Reasoning (inferred, not verified): agentgateway runs as an ordinary Deployment behind a Service — no sidecar injection, no host networking — the same pattern as any gateway Cilium fronts daily. The one interaction to check: Cilium also implements Gateway API; ensure Cilium's GatewayClass and the `agentgateway` GatewayClass don't fight over the same Gateway resources (they shouldn't — class-scoped controllers), and that default-deny egress policies get holes for the proxy→MCP-server/LLM egress and controller→proxy xDS. **Lab validation required.**
- **ArgoCD/GitOps + lab constraints:** All configuration is CRDs — fully GitOps-portable to the DC. In the lab (no LoadBalancer), override the deployer's Service via `AgentgatewayParameters` to ClusterIP and port-forward. arm64 images/binaries exist (verified for binaries; container image multi-arch is *assumed, unverified*).

---

## 6. Open-source alternatives

| | License / governance | MCP gateway | A2A | LLM routing | Budgets/keys | Multi-tenant K8s story | Assessment |
|---|---|---|---|---|---|---|---|
| **agentgateway v1.5.0** | Apache-2.0, LF/AAIF | Deep (federation, stdio→HTTP, tool-level CEL, 2026-07-28 spec) | Yes, thin docs | 20+ native providers | Token budgets K8s OSS; $ budgets standalone/enterprise | Gateway API + namespaced CRDs | Recommended |
| **Envoy AI Gateway v1.0** (2026-06) | Apache-2.0, CNCF (on Envoy Gateway); proposed to AAIF as "Agent Router" ([proposal](https://github.com/aaif/project-proposals/issues/18)) | Yes since v1.0: multiplexing, tool filtering, CEL authz, token exchange ([release](https://aigateway.envoyproxy.io/blog/v1.0-release-announcement/)) | Auth patterns only, not A2A-first | 16 providers | Token-based rate limiting; **no budgets/virtual keys/spend** | AIGatewayRoute/MCPRoute CRDs, quota-aware routing | **Strongest alternative.** Broader maintainer base (Tetrate, Bloomberg, Tencent, Netflix, Nutanix), battle-tested Envoy data plane. But its MCP layer is the same age as agentgateway's, it's heavier (Envoy + ext-proc), and has no A2A focus. Keep as the named fallback. |
| **IBM ContextForge** (mcp-context-forge) | Apache-2.0, IBM-driven; 4.4k stars, active (pushed 2026-08-28) | Federation + registry of MCP/A2A/REST behind one endpoint | Yes | Not its focus | Registry-centric governance | App-level (Python), Redis-backed federation; not Gateway API | Registry/catalog strength, not a data-plane. Python latency; could *complement* later as a tool registry, not replace the gateway. |
| **Microsoft MCP Gateway** | MIT; 804 stars | Session-aware stateful MCP routing in K8s | No | No | No | Narrow scope | Too narrow and small; solves one sub-problem agentgateway already covers. |
| **Lasso MCP Gateway** | Security-plugin gateway (Python) | Security filtering focus | No | No | No | Minimal | A guardrail component, not a platform gateway. |
| **Kong AI Gateway** | Kong OSS Apache-2.0, but semantic routing/cache, token/cost limits, guardrails, MCP management + SSO/RBAC are **Enterprise-gated** | Paid | No | OSS thin | Paid | Kong-centric | **Fails the licensing policy** — the seams we need are behind the paywall. |
| **Traefik AI Gateway** | Part of commercial Traefik Hub | — | — | — | — | — | Not OSS; out of scope. |
| **LiteLLM's own MCP + A2A gateway** | MIT (OSS) | MCP gateway with OAuth incl. OBO | **Yes — A2A 0.3 and 1.0**, agent registration, per-team/key access, spend attribution ([docs](https://docs.litellm.ai/docs/a2a)) | 100+ providers (already the plan) | **Best-in-class OSS** | Python proxy, not Gateway API; vendor bench (biased) showed 3.2k QPS / 11.8 GB | **The honest minimal option**: if the platform's scale stays modest and Gateway API-native ingress isn't required, LiteLLM alone could be the MCP/A2A control point with zero new components. Weaknesses: no CEL tool-level authz depth, no stdio→HTTP conversion story comparable to agentgateway, Python data plane, single project concentration risk. |
| **Plain Envoy/Gateway API + OPA** | Apache-2.0 | DIY — MCP authz requires parsing JSON-RPC bodies in ext-proc/ext-authz | DIY | DIY | DIY | Gateway API native | High engineering cost to rebuild what agentgateway/Envoy AI Gateway already ship. Not recommended. |

**Bottom line:** nothing displaces agentgateway for the *combined* A2A+MCP mandate. If agentgateway stumbles, Envoy AI Gateway is the fallback for MCP+LLM (accepting weaker A2A), and "LiteLLM does everything" is the fallback for a small-scale platform.

---

## 7. Licensing

- **agentgateway:** Apache-2.0 (verified via GitHub API), Linux Foundation / AAIF neutral ownership. Fully compliant with the repo licensing policy.
- **Open-core split — exactly what is paid** ([Solo Enterprise docs](https://docs.solo.io/agentgateway/latest/about/overview/), [Solo blog](https://www.solo.io/blog/introducing-solo-enterprise-for-agentgateway); custom per-node/cluster pricing, unpublished):
  - **Paid:** `EnterpriseAgentgatewayBudget` CRD (K8s spend budgets), **global/distributed** rate limiting, Cost Management UI (spend dashboards, model cost catalog, budgets, virtual-keys UI), advanced UI (tracing, dashboards, playgrounds), MCP tool search / progressive disclosure / "code mode", composable MCP servers, built-in STS, SAML assertions, gateway-hosted consent screens, Microsoft Purview DLP, ambient waypoint (east-west), FIPS/LTS builds, 24×7 support.
  - **OSS keeps:** all protocols (MCP/A2A/LLM/HTTP/gRPC), JWT/OIDC/JWKS auth, CEL authz to tool level, RFC 8693/7523 token exchange, MCP federation + stdio conversion, LLM failover routing, regex prompt guards + OpenAI moderation, per-key **token** budgets (K8s, via rate-limit server) and token/dollar budgets (standalone), full OTel.
  - Note: third-party claims that guardrails/PII are wholly enterprise-gated (e.g. TrueFoundry's pricing blog) are **stale** post-v1.5.0 — but *semantic* guardrails and DLP integrations are indeed paid.
- **Exit seams are good:** Gateway API resources, OpenAI/Anthropic-compatible endpoints, and OTel mean migration to Envoy AI Gateway or plain Envoy is a config rewrite, not an application rewrite. Open-core acceptable under policy.
- Alternatives: Envoy AI Gateway Apache-2.0/CNCF (no paid tier at all — pure OSS, arguably the cleanest license story); ContextForge Apache-2.0; Microsoft MCP Gateway MIT; LiteLLM MIT (enterprise tier gates SSO/audit); Kong open-core with **bad** seams (fails policy); Traefik AI Gateway commercial (fails policy).

---

## 8. Resource footprint

**Lab (2-node Talos-in-Docker on Apple Silicon): fits comfortably.**
- Proxy: Rust binary, ~22–30 MB RSS idle-to-moderate load (vendor benchmark figure; treat as order-of-magnitude). One proxy Deployment for one shared Gateway.
- Control plane: single Go controller pod; no published sizing — budget ~100m CPU / 128–256 Mi (*inferred, unverified*).
- arm64: release binaries verified; container images *assumed* multi-arch (verify `ghcr.io` manifest before ArgoCD pinning).
- Extra infra only if enabling K8s token budgets: a Valkey instance + rate-limit server. **Defer in lab** — LiteLLM already enforces budgets.
- No CSI/LB requirements; ClusterIP + port-forward works via `AgentgatewayParameters` override. Watch Grafana Cloud series cap when scraping (drop per-key/per-tool labels initially).

**DC (multi-team):**
- Control plane: 2–3 replicas (leader election is default-on), ~250m/512Mi each (*inferred*).
- Proxies: 2+ replicas per shared Gateway + HPA ([Helm support](https://agentgateway.dev/docs/kubernetes/main/install/advanced/)); the data plane is stateless, so HA is horizontal. Even at thousands of RPS, single-digit cores total by the vendor numbers — validate with your own Fortio run.
- Valkey (HA) + rate-limit server if/when gateway-side token budgets are wanted; Postgres only for standalone-mode budget storage (not applicable in K8s mode).

---

## 9. Recommendations

**Lab, now:**
1. Deploy the agentgateway K8s distribution (pin v1.5.0) via ArgoCD: GatewayClass, one shared platform Gateway, `AgentgatewayParameters` → ClusterIP.
2. Wire LiteLLM as an OpenAI-compatible `AgentgatewayBackend`; leave all BYOK keys/budgets in LiteLLM. Measure the double-hop overhead.
3. Stand up one stdio MCP server behind the gateway (stdio→streamable-HTTP) and one streamable-HTTP server; test virtual-MCP federation.
4. **Cilium validation (highest-priority unknown):** confirm no GatewayClass contention with Cilium, xDS controller→proxy traffic under default-deny, and egress policy holes for proxy→LiteLLM/MCP.
5. Once Keycloak lands (it must come first — it's a prerequisite): JWT validation against a realm JWKS, then CEL tool-level authz keyed on realm roles, then RFC 8693 token exchange against Keycloak's token-exchange endpoint.
6. Model two "teams" as namespaces with their own HTTPRoutes/policies/Secrets + ReferenceGrants to rehearse the tenancy pattern.

**Defer to DC:** multi-replica HA + HPA sizing with a real load test; Valkey-backed token budgets (only if LiteLLM enforcement proves insufficient at the gateway seam); any Solo Enterprise conversation (nothing paid is required for the current scope); A2A rollout beyond a pilot until its docs/spec-pinning mature.

**Decision triggers to revisit:** if A2A becomes the dominant traffic type and agentgateway's A2A layer still lags by ~Q1 2027, re-evaluate against Envoy AI Gateway and LiteLLM's A2A gateway; if Solo's OSS/enterprise line moves core auth features behind the paywall (no sign of that today, and LF governance makes it harder), exit via the Gateway API seam.

---

## 10. Open questions (need hands-on validation)

1. **Cilium coexistence** — zero documented evidence either way; the compatibility argument above is inference.
2. **Keycloak token exchange interop** — RFC 8693 docs are IdP-generic; Entra is the worked example, Keycloak is not.
3. **A2A specifics** — supported A2A spec version (0.3? 1.0?), agent-card handling, streaming; docs 404 or are silent.
4. **Container image multi-arch (arm64)** — binaries verified, images not.
5. **Control-plane resource usage and xDS behavior** at even modest scale — no published sizing.
6. **OSS K8s UI** — whether any read-only UI ships in the K8s distribution or it is standalone/enterprise-only.
7. **Metric cardinality** of LLM/MCP metrics against the 15k Grafana Cloud series cap.
8. **v1.5.0 breaking-change blast radius** (JWT strictness, ReferenceGrant enforcement, policy merge semantics) on configs written against older tutorials.

---

### Key sources

[agentgateway repo](https://github.com/agentgateway/agentgateway) (Apache-2.0, 4.6k stars) · [releases](https://github.com/agentgateway/agentgateway/releases) (v1.5.0, 2026-08-27) · [SECURITY.md](https://github.com/agentgateway/agentgateway/blob/main/SECURITY.md) · [K8s architecture](https://agentgateway.dev/docs/kubernetes/main/about/architecture/) · [kgateway split](https://kgateway.dev/docs/integrations/agentgateway/) · [MCP tool-access/CEL](https://agentgateway.dev/docs/kubernetes/latest/mcp/tool-access/) · [Keycloak (standalone)](https://agentgateway.dev/docs/standalone/main/integrations/auth/keycloak/) / [Keycloak (K8s)](https://agentgateway.dev/docs/kubernetes/main/mcp/auth/keycloak/) · [token exchange blog 2026-07-12](https://agentgateway.dev/blog/2026-07-12-agentgateway-token-exchange-jwt-assertion-entra-obo/) · [virtual keys (OSS K8s)](https://agentgateway.dev/docs/kubernetes/main/llm/cost-controls/virtual-keys/) · [LLM providers](https://agentgateway.dev/docs/standalone/latest/llm/about/) · [benchmark vs LiteLLM](https://agentgateway.dev/blog/2026-06-26-benchmarking-agentgateway-vs-litellm/) · [design blog](https://agentgateway.dev/blog/2026-06-04-designing-agentgateway-unified-gateway/) · [LF press release 2025-08-25](https://www.linuxfoundation.org/press/linux-foundation-welcomes-agentgateway-project-to-accelerate-ai-agent-adoption-while-maintaining-security-observability-and-governance) · [AAIF proposal #11](https://github.com/aaif/project-proposals/issues/11) · [Solo Enterprise overview](https://docs.solo.io/agentgateway/latest/about/overview/) · [Envoy AI Gateway v1.0](https://aigateway.envoyproxy.io/blog/v1.0-release-announcement/) · [AAIF proposal #18 (Agent Router)](https://github.com/aaif/project-proposals/issues/18) · [LiteLLM A2A gateway](https://docs.litellm.ai/docs/a2a) · [IBM ContextForge](https://github.com/IBM/mcp-context-forge) · [Microsoft MCP Gateway](https://github.com/microsoft/mcp-gateway)
