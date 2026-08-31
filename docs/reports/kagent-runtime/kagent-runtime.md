# kagent as a BYOA Agent Runtime — Enterprise Evaluation

**Scope:** kagent (<https://kagent.dev>, <https://github.com/kagent-dev/kagent>) as the Kubernetes agent runtime for a bring-your-own-agent (BYOA) platform where internal teams package and deploy their own agents via kagent CRDs.
**Date of evaluation:** 2026-08-29.
**Versions examined:** latest stable **v0.9.12** (tagged 2026-07-20); pre-release **v0.10.0-rc4** (tagged 2026-08-28); source at `main` as of 2026-08-28 (`pushed_at` 2026-08-28T20:45:45Z). CRD API group `kagent.dev/v1alpha2` (with `v1alpha3` substrate types emerging in `main`).
**Companion notes:** [do-you-need-kagent.md](./do-you-need-kagent.md) — asks the prior question this report assumes away: *is kagent needed at all, or is a container plus agentgateway enough?* Read it first if the platform is mostly BYOA. · [sre-agent-production-example.md](./sre-agent-production-example.md) — one SRE agent deployed twice, default vs hardened, with the manifests, an attack-outcome comparison, and a verification checklist.
**Method:** Primary sources only — repo source (`go/api/v1alpha2/*`, `go/core/*`, `helm/kagent/values.yaml`), release tags, CNCF listing, the project's own CNCF security self-assessment, and Solo.io's enterprise docs. Every load-bearing claim is version-pinned and tagged *verified from source* / *inferred* / *unverified vendor claim*.

---

## 1. Executive summary

**Verdict: kagent is a strong fit for a single-operator or small-trusted-team agent runtime, but it is NOT ready to be a self-service multi-team BYOA platform on the open-source distribution alone. The authorization gap that blocked the July 2026 internal evaluation is still open and unassigned.**

The three findings from the prior internal evaluation (July 2026, v0.9.x) **all reproduce against current `main` (2026-08-28)**:

1. **`auth.mode: unsecure` is still the default** (`helm/kagent/values.yaml`), and `UnsecureAuthenticator` still derives identity from a `user_id` query param / `X-User-Id` header and **falls back to `admin@kagent.dev`** — verbatim in `go/core/internal/httpserver/auth/authn.go` on `main`.
2. **`NoopAuthorizer` (permit-everything) is still the wired-in authorizer** in the controller entrypoint (`go/core/cmd/controller-v2/main.go` → `authorizer := &authimpl.NoopAuthorizer{}`; its `Check()` unconditionally `return nil`).
3. **Issue [#1270](https://github.com/kagent-dev/kagent/issues/1270) (user RBAC authorization) is still OPEN**, in the backlog, **no assignee, no milestone, no linked PR**. Its scope **explicitly excludes** authentication, agent-to-agent authorization, audit logging, and namespace-based resource filtering — so #1270 landing would *not* by itself make kagent multi-tenant-safe.

The real RBAC / OIDC / on-behalf-of story exists — but it is **commercial**: **Solo Enterprise for kagent** carries OIDC IdP integration, `AccessPolicy` resources, RFC-8693 STS token exchange, per-user Kubernetes RBAC, and prompt audit. The open-source project is effectively the **data plane + operator**; the enterprise product is the **control-plane security layer**. This is a textbook open-core seam, and it lands squarely on the feature your platform needs most (multi-team isolation).

Compounding this, kagent is **CNCF Sandbox** (accepted 2025-05-22 — the earliest maturity tier), **pre-1.0 with a fast-moving `v1alpha2`→`v1alpha3` schema**, and **maintainer-concentrated**: 7 of 8 active maintainers are Solo.io employees.

**Important qualifier added after cross-checking the gateway pillar (see §5.1):** pairing kagent with **agentgateway** closes more of this gap than the OSS kagent distribution suggests on its own. agentgateway's CEL authorization applies to plain HTTP routes — not just MCP — so it can enforce method/path authorization against Keycloak claims on kagent's management API, exactly the surface `NoopAuthorizer` leaves open, plus per-tool authz on MCP calls. What it cannot reach is the **east-west** agent→controller escalation chain, which Solo answers with an Istio ambient waypoint (Enterprise); the OSS answers are the L7 Cilium policy, or a promising untested trick — routing `KAGENT_URL` through the gateway itself (§5.1, open question 9). This changes the practical posture from "network-perimeter hope" to "enforced boundary" for curated teams, without changing the verdict on untrusted self-service.

**Recommendation in one line:** Adopt kagent in the lab now, but **gate it exactly as the July evaluation did** — single trusted operator, port-forward-only, per-agent zero-write RBAC, L7 network policy on agent→controller — and treat "self-service BYOA for untrusted internal teams" as **BLOCKED** on the OSS distribution. Before committing the DC build to kagent, seriously price-compare against **Solo Enterprise for kagent** (if you're willing to pay for the security layer) and **Rosso/Rossoctl** (IBM's SPIRE-native, identity-first alternative, though itself only at v0.7.0). For a pure "teams ship their own Deployment behind a thin platform contract" model, a **plain operator/Helm pattern** avoids the lock-in entirely and may be the honest answer if you don't need kagent's ADK conveniences.

---

## 2. Architecture overview

*(Verified from `docs/architecture/README.md` @ `main`, `go/api/v1alpha2/agent_types.go`, `helm/kagent/values.yaml`, and `go/core/cmd/controller-v2/main.go`.)*

### Components

- **Controller** (single Go binary, `kagent-controller` pod). Runs a controller-manager (reconcilers for `Agent`/`SandboxAgent`, `ModelConfig`, `RemoteMCPServer`, and `MCPServer` via the external KMCP controller) **plus an in-process HTTP server on port 8083 and a gRPC server on port 8084**. Leader election is supported (`LEADER_ELECT`, `LeaderElectionID: 0e9f6799.kagent.dev`) but `controller.replicas` defaults to 1.
- **HTTP server (port 8083)** serves, from the *same* listener: the REST/CRUD API for the UI (`/api/agents`, `/api/modelconfigs`, `/api/toolservers`, `/api/sessions`, `/api/tasks`, `/api/runs`, `/api/memories`, `/api/feedback`), the **A2A proxy/server** (`/api/a2a/{ns}/{name}`, and in `main` the substrate variant `/api/a2a-sandboxes/{ns}/{name}`), the **`/mcp`** MCP proxy, and the UI backend. **This co-location of the management API and the A2A endpoint on one port is the root of the escalation concern in §4.2.**
- **Database** — SQLite by default, or PostgreSQL (a bundled demo Postgres ships in the chart with hardcoded `kagent`/`kagent` creds, explicitly marked dev-only). The DB is a **read-cache** for the UI/API; the CRDs remain the source of truth.
- **Agent pods** — one Deployment per agent, created by the controller. Two runtimes:
  - **Declarative agents** run on kagent's built-in ADK image. `runtime: go` (default in `main`, ~2 s startup) or `runtime: python` (full feature set, ~15 s startup). Under the hood this is Google's ADK, with adapters for CrewAI / LangGraph / OpenAI.
  - **BYO agents** (`type: BYO`) run a **user-supplied container image**. The image **must serve the agent over the A2A protocol on port 8080** (verbatim contract in `agent_types.go`: *"Kagent deploys the image and expects it to serve the agent over the A2A protocol on port 8080"*).
- **UI** — Next.js app, separate Deployment, port-forwarded (`8001` default), talks to the controller HTTP API.
- **MCP tool servers** — `ToolServer`/`RemoteMCPServer` CRDs; the bundled `kagent-tools` MCP server exposes Kubernetes/Istio/Helm/Argo/Prometheus/Grafana/Cilium tools. **agentgateway** is the recommended MCP/A2A gateway (see §5), Apache-2.0, separate project.

### CRDs (`kagent.dev/v1alpha2`, with `v1alpha3` substrate types on `main`)

| CRD | Purpose |
|---|---|
| `Agent` | The core resource. `spec.type` = `Declarative` \| `BYO`. Declarative carries model/instructions/tools; BYO carries `byo.deployment.image`. |
| `ModelConfig` | LLM provider config (OpenAI-compatible, Anthropic, Bedrock, Gemini/Vertex…). Points at a Secret for the key — this is where LiteLLM BYOK plugs in. |
| `RemoteMCPServer` / `MCPServer` | Tool servers. `MCPServer` is managed via the sibling KMCP controller. |
| `SandboxAgent` + `AgentTemplate`/`Harness` (v1alpha3, `main`) | Emerging "Substrate" actor model in `controller-v2` — a more general actor-workload runtime. **This is active churn; do not build on it yet.** |

### Request flow (declarative agent)
User/UI → HTTP 8083 (JSON-RPC/A2A) → controller A2A proxy → agent pod A2A server (8080) → ADK runner runs the LLM loop → MCP clients call tool servers → LLM calls go out to the model endpoint (your LiteLLM proxy). Traces/logs optionally exported via OTLP (§4, §5).

---

## 3. Enterprise-readiness assessment

| Dimension | Finding | Source |
|---|---|---|
| **Maturity** | **CNCF Sandbox**, accepted **2025-05-22**. Sandbox is the *earliest* CNCF tier — no production-readiness signal from CNCF. Project started Jan 2025. | [CNCF listing](https://www.cncf.io/projects/kagent/) |
| **API stability** | Pre-1.0. `v1alpha2` current; `v1alpha3` substrate types already landing on `main`. Alpha API = breaking changes expected between minors. | `go/api/v1alpha2`, `go/api/v1alpha3` |
| **Release cadence** | Very fast. v0.9.0→v0.9.12 over ~weeks; v0.10.0 has run **beta1→beta11→rc1→rc4** (rc4 = 2026-08-28). Frequent CVE-patch backports noted in release notes. | [releases](https://github.com/kagent-dev/kagent/releases) |
| **Governance** | Formal CNCF-style governance exists (`kagent-dev/community`: CHARTER, GOVERNANCE, MAINTAINERS, CONTRIBUTOR_LADDER, SECURITY.md). | `kagent-dev/community` |
| **Maintainer diversity** | **Weak. 8 active maintainers; 7 are Solo.io, 1 is Amdocs.** Effectively a single-vendor project with CNCF governance dressing. | `community/MAINTAINERS.md` |
| **Security process** | Trivy image scanning in CI (high/critical block releases); published security self-assessment; A2A authenticator for agent-to-agent. Honest about the auth gap in its own self-assessment: *"Secure Multi-Tenancy … is not yet implemented, but is on the project roadmap."* | `contrib/cncf/security-self-assessment.md` |
| **Production track record** | No credible independent large-scale production references found for the OSS distribution. Solo markets an enterprise distribution; adopters at scale are effectively the enterprise customers. | — |
| **License** | **Apache-2.0** (permissive) for the OSS project; commercial features are in a separate enterprise product (§7). | `LICENSE` |
| **Popularity** | ~3,612 stars, ~158 open issues (2026-08-28). Active Discord. | GitHub API |

**Bottom line:** governance and licensing are healthy; **maturity and vendor concentration are the enterprise risks.** A single-vendor Sandbox project with an alpha API should be pinned hard and treated as replaceable, not as a foundation you couple tightly to.

---

## 4. Limitations & blockers

### 4.1 Scaling — MAJOR (manageable)

- **Controller HA:** leader election exists (`LEADER_ELECT`), so N replicas is safe (active/passive). **Default is 1 replica** — you must opt into HA. *Verified: `go/core/cmd/controller-v2/main.go`, `helm/kagent/values.yaml`.*
- **Agent pod model:** one Deployment per `Agent`; `replicas` is settable per agent (`SharedDeploymentSpec.Replicas`, default 1). Agents scale horizontally like any Deployment. No built-in HPA wiring — you add it.
- **Controller as a bottleneck:** the controller proxies A2A traffic and serves the UI/API from one process. **No published agents-per-cluster guidance or scale-test numbers were found.** The separate read-DB (SQLite/Postgres) exists precisely because the K8s API is poor at high-frequency list/read — a sign they've hit read-scaling limits, but no quantified ceiling is documented. **Rank: MAJOR — unquantified; validate empirically before DC.**
- **Startup latency:** Go ADK ~2 s vs Python ADK ~15 s (vendor claim in architecture docs). Prefer `runtime: go` for declarative agents where the feature set suffices.

### 4.2 Authentication / authorization — BLOCKER (for multi-team), MAJOR (single-operator)

This is the decisive section. **All three July-2026 findings reproduce on `main` (2026-08-28).**

**Authentication.** Two modes, `controller.auth.mode`:
- **`unsecure` (DEFAULT).** `UnsecureAuthenticator` reads identity from `user_id` query param → `X-User-Id` header → **falls back to `admin@kagent.dev`**. *Verified verbatim: `go/core/internal/httpserver/auth/authn.go` @ `main`.* Any caller that reaches the API is admin.
- **`trusted-proxy`.** Trusts a JWT in the `Authorization` header injected by an **oauth2-proxy sidecar** (Cognito/Okta/Dex/Keycloak). The controller extracts identity from a configurable claim (`userIdClaim`, default `sub`). The UI's nginx strips spoofable identity headers unless explicitly allow-listed (`ui.additionalForwardedHeaders`) — a real, correct hardening. **This gives you authenticated identity-in-logs, but not authorization.** *Verified: `helm/kagent/values.yaml`, `docs/OIDC_PROXY_AUTH_ARCHITECTURE.md`.*

**Authorization — the blocker.**
- The wired-in authorizer is **`NoopAuthorizer`**, whose `Check()` **unconditionally returns `nil`** (permit everything). *Verified: `go/core/internal/httpserver/auth/authz.go` + `controller-v2/main.go` @ `main`.* This is true **regardless of auth mode** — even in `trusted-proxy`, an authenticated non-admin user passes every authorization check.
- **[#1270](https://github.com/kagent-dev/kagent/issues/1270) is OPEN, backlog, unassigned, no milestone, no PR.** Its own scope statement **excludes** authn, agent-to-agent authz, audit logging, and namespace-based resource filtering. **Even when it ships, it is not multi-tenant isolation.** Its proposed default (fall through to admin when no role matches) is **fail-open**.
- The v0.10 betas *did* add narrow **task/share ownership scoping** ("scope task get, create, and delete to the owner"; read-only share tokens). This protects A2A *task* objects, not the management CRUD surface. It is a welcome hardening but not general RBAC.

**Control-plane escalation chain — still live.** BYO/declarative agent pods are given `KAGENT_URL` pointing at the controller (samples use `http://…:8083`, and the controller HTTP server serves the management REST API, the A2A endpoint, and `/mcp` **on that same 8083 listener**). In the v2 gRPC path, only `/mcp` is wrapped in `AuthnMiddleware` in `main.go`; the gRPC API applies an authenticator + method policies but authorization is still `NoopAuthorizer`. **Net effect unchanged from July:** a prompt-injected "read-only" agent with network reach to the controller can call management endpoints as `admin@kagent.dev` (unsecure mode) — e.g. register a new Agent with write tools, or repoint a ModelConfig. **This remains a confessed-deputy escalation and the mandatory compensating control is an L7 network policy** restricting agent→controller to A2A/MCP paths only, **plus** per-agent zero-write RBAC so the agent's ServiceAccount can't perform destructive K8s actions even if it reaches the API.

**Rank:**
- **Multi-team self-service BYOA: BLOCKER.** No per-user/per-namespace authorization in OSS. Do not onboard mutually-untrusted teams.
- **Single trusted operator: MAJOR**, fully mitigable with the July gate (port-forward-only, `trusted-proxy` for identity, L7 policy, per-agent RBAC, Kyverno admission denying destructive tool names).

### 4.3 Multi-tenancy / BYOA

**Namespace scoping (verified, `helm/kagent/values.yaml`):**
- `rbac.namespaces: []` (default) → chart creates **cluster-scoped** ClusterRole/ClusterRoleBinding and the controller **watches all namespaces**.
- Setting `rbac.namespaces: [team-a, team-b]` → chart creates per-namespace Role/RoleBinding and derives `WATCH_NAMESPACES`. `controller.watchNamespaces` can override the watch set explicitly.
- **Cross-namespace secret referencing is blocked** by the API — an Agent cannot reference a Secret (or a resource referencing a Secret) in another namespace. *Verified: security self-assessment.* This is a genuine tenancy guardrail.

**What namespace scoping does NOT give you:** it's a *controller-reach* control, not a *user-authz* control. Two teams in two namespaces are isolated at the K8s-RBAC layer (who can `kubectl apply` an Agent where), but **anyone who reaches the shared controller API/UI is still `admin` over every watched namespace** because authorization is Noop. So the isolation story is: *K8s RBAC on the CRDs (good) + a wide-open management API behind it (bad)*. You must keep the management API off the network for untrusted users. **Name collisions** are resolved by namespace (Agents are namespaced); no cluster-global agent registry to collide in.

**Per-team quotas:** none built in. Use standard K8s `ResourceQuota`/`LimitRange` per namespace, and LiteLLM virtual-key budgets per agent for spend.

**BYOA — what a team provides (verified, `agent_types.go` + `examples/langchain-byo`):**
- Minimum: an `Agent` CRD with `type: BYO`, `byo.deployment.image: <their image>`, and `env` for credentials. Optional `cmd`/`args`/`workingDir`, `replicas`, `imagePullSecrets`, `volumes`, `resources`, `serviceAccountName`.
- **Contract on the image:** serve A2A on **port 8080**. For LangGraph/CrewAI, kagent ships SDK toolkits (`kagent-langgraph`, `kagent-crewai`, `kagent-openai`) and a `kagentCheckpointer` that persists agent state into kagent (enables session recovery / distributed execution). Frameworks explicitly supported for BYO: **LangGraph, CrewAI, Google ADK, OpenAI, or fully custom** (any image that speaks A2A on 8080).
- Declarative agents need **no image** — model + instructions + tools in the CRD, run on kagent's ADK image.

**Rank: BLOCKER for untrusted multi-team self-service; MINOR/none for a curated set of trusted teams whose CRDs you review in GitOps.**

---

## 5. Integration with this stack

*(Touchpoints with the other pillars. Anything I could not verify from source is flagged.)*

- **LiteLLM (BYOK model gateway):** clean. Point a `ModelConfig` at an OpenAI-compatible base URL = your LiteLLM proxy, with the API key in a Secret = a LiteLLM virtual key. Per-agent virtual keys give budget/rate isolation and spend attribution. *Inferred from ModelConfig's OpenAI-compatible provider support; the exact ModelConfig field for a custom base URL should be confirmed against `modelconfig_types.go` when you wire it.*
- **agentgateway (A2A/MCP gateway):** first-class — agentgateway's docs carry a kagent integration page, both are Solo-led and Apache-2.0. Use it to federate MCP tool servers and to add OAuth (Auth0/Keycloak) in front of MCP. This is the natural place to enforce tool-level authz that kagent's core lacks. *Vendor-documented; validate the specific version pairing.*
- **Keycloak (identity):** integrates via `auth.mode: trusted-proxy` + an **oauth2-proxy sidecar** pointed at Keycloak (OIDC). This gives authenticated identity into the UI/API and logs. **It does NOT give authorization** — that's the enterprise `AccessPolicy` layer or #1270. So Keycloak gets you *authN* today, not *authZ*.
- **Grafana LGTM / Alloy (observability):** kagent's Helm chart exposes `otel.tracing` and `otel.logging` with OTLP exporters (**both disabled by default**). Point them at your in-cluster Alloy (OTLP :4317). Controller Prometheus metrics available via `controller.metrics` (`:8443`, secure-serving, **disabled by default**; bind your Prometheus SA to `<fullname>-metrics-reader`). **Gap: no agent-level invocation metrics in Prometheus** (invocation counts/latency/error-rate live only in traces) — this matches the July finding. **PII-in-traces risk stands:** LLM request/response content is captured in spans by default; you need source-side suppression (`OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT=false` via `controller.env`) **and** an Alloy processor dropping the attributes as backstop. *Verified: `helm/kagent/values.yaml` otel block; agent-metrics gap confirmed by absence in metrics wiring.*
- **Cilium (network policy):** the mandatory L7 policy on agent→controller (§4.2) is your primary compensating control. Endpoint-selector label and exact A2A path patterns must be validated against a running controller (`/api/a2a/{ns}/*`, `/api/a2a-sandboxes/{ns}/*`, `/mcp`).

---

## 5.1 Can agentgateway compensate for kagent's authorization gap?

This deserves its own treatment, because it is the difference between "kagent is blocked" and "kagent is usable with a partner component." **Answer: substantially yes on three of four paths, and the fourth — the control-plane escalation chain — is exactly the one it cannot reach without a service mesh.**

The enabling fact, verified from the [authorization docs](https://agentgateway.dev/docs/kubernetes/main/security/authorization/): agentgateway's CEL authorization is **not MCP-only**. *"Policies apply across all traffic types — HTTP routes, LLM providers, MCP servers, and agents"*, matching on `request.path`, `request.method`, `request.headers`, `source.address`, and `jwt.*` claims. That means a plain REST API can be authorized at the gateway — which is precisely what kagent's `NoopAuthorizer` fails to do.

### What agentgateway DOES close (all OSS)

| # | Path | Compensation | Confidence |
|---|---|---|---|
| C1 | **Human/API → kagent management API + UI (:8083)** | Front kagent with agentgateway; validate Keycloak JWTs at the listener; CEL policy on method+path — e.g. `POST/PUT/DELETE /api/agents` requires `jwt.groups.exists(g, g == "kagent-admin")`, everyone else read-only. **This is a direct substitute for the missing `NoopAuthorizer` on the surface that matters most for human misuse.** Pairs with kagent `auth.mode: trusted-proxy` so the identity the gateway asserts also lands in kagent's logs. | High — mechanism documented, this exact composition unverified |
| C2 | **Agent → MCP tools** | Per-tool CEL authz (`mcp.tool.name`) at the gateway gives tool-level authorization kagent has no concept of. A read-only agent cannot reach a write tool even if its prompt is hijacked. | High — documented, first-class |
| C3 | **Agent → LLM (egress)** | The officially documented pairing ([kagent integration](https://agentgateway.dev/docs/kubernetes/main/integrations/web-uis/kagent/)): kagent's model provider base URL points at agentgateway, which adds prompt guards, rate limits, and audit. Note this doc covers *only* the egress path — C1/C2 are architectures you design, not ones Solo documents for OSS. | High — vendor-documented |
| C4 | **On-behalf-of to the Kubernetes API** | Solo's documented answer is [Enterprise STS](https://docs.solo.io/kagent/main/security/kube-authz/) ("exchange the user's token for one that the Kubernetes API server accepts"). **The OSS equivalent exists**: agentgateway's RFC 8693 token exchange (v1.4.0+) against Keycloak, plus K8s 1.36 structured authentication config trusting Keycloak as an OIDC issuer — so the API server accepts the exchanged token and normal Kubernetes RBAC applies per user. Standards-based, no Solo licence. | Medium — every component verified individually; the chain is unproven |

### What it does NOT close

- **[BLOCKER — unchanged] The control-plane escalation chain.** A prompt-injected agent pod calls the controller Service *directly* on :8083 (via `KAGENT_URL`). This is **east-west traffic that a north-south ingress gateway never sees.** Solo's own answer is an **Istio ambient waypoint** — AccessPolicies compile to `AgentgatewayEnterprisePolicy` enforced at a waypoint, and their docs are explicit that *"Access Policies work at L7 of the OSI Model, which means a Waypoint is needed"* — i.e. **Solo Enterprise + the ambient mesh**. The OSS answers remain: (a) the **L7 Cilium policy** of §4.2, restricting agent→controller to A2A/MCP paths — still mandatory; or (b) an untested but attractive idea: **repoint `KAGENT_URL` at agentgateway and have Cilium deny direct controller access**, making the gateway a mandatory chokepoint east-west without adopting a mesh. If (b) validates, agentgateway covers all four paths on OSS. **Add this to the lab plan (§10).**
- **CRD-level access.** Anyone who can `kubectl apply` an `Agent` bypasses every gateway. That is Kubernetes RBAC + admission control (Kyverno), not a gateway problem — and it is why "teams self-serve via GitOps PR review" stays the tenancy model.
- **Authorization *inside* kagent.** The gateway can gate the front door and the tool calls; it cannot make kagent's own object model tenant-aware. Namespace-filtered authz and A2A authz (explicitly out of scope for #1270) remain absent.

### Net effect on the verdict

The pairing **materially improves the single-operator and curated-teams postures** — C1 in particular turns "anyone reaching the API is admin" into "authorization enforced at a hardened Rust proxy against Keycloak claims", which is a real security boundary rather than a network-perimeter hope. It does **not** unblock *untrusted-team self-service*, because CRD-level access and the east-west escalation chain both survive it. So §4.2's ranking stands, with one softening: with agentgateway in front, the gate on **curated internal teams** (GitOps-reviewed CRDs, per-team namespaces) becomes defensible on OSS, where before it rested on port-forward-only isolation.

---

## 6. Open-source alternatives

Surveyed honestly on the same enterprise criteria. **None is a clear drop-in that solves the multi-team authz gap in OSS today**, but two change the calculus.

| Project | What it is | Maturity (2026-08-28) | Identity/authz | BYOA model | Verdict for this platform |
|---|---|---|---|---|---|
| **Solo Enterprise for kagent** | Commercial kagent distribution | GA product | **OIDC (Keycloak/Okta/Entra), `AccessPolicy` L7/L4, RFC-8693 STS token exchange, per-user K8s RBAC, prompt audit** | Same kagent CRDs | **The realistic path to multi-team on kagent — but it's paid and pulls in Istio ambient + agentgateway + ClickHouse.** Price it before committing. |
| **Rosso / Rossoctl** (formerly Kagenti; IBM Research) | Framework-neutral agent platform + "RossoCortex" data-plane intercept | **v0.7.0** (2026-08-17), Apache-2.0, ~295★ | **SPIRE-native agent identity ("Ready"), authorization ("Ready"), zero-trust access control, OAuth token exchange** — identity is the *core thesis*, in OSS | Import any A2A/MCP agent (LangGraph/CrewAI/AG2) via `Component` CRD; identity/registration sidecars injected | **The strongest OSS alternative on the exact axis kagent is weakest.** But early (0.7), heavier (wants SPIRE + agent-sandbox + ambient), single-vendor (IBM). Aligns with your SPIFFE/SPIRE future direction. **Evaluate hands-on.** |
| **agent-sandbox** (kubernetes-sigs, SIG Apps) | `Sandbox` CRD for isolated, stateful, singleton workloads (gVisor/Kata) | **v1.0.0** (2026-08-28), Apache-2.0, ~3,674★ | Isolation primitive, not an authz layer | Not an agent platform — a *runtime primitive* | **A building block, not a competitor.** Rosso already builds on it. Consider it as the isolation substrate under *whatever* runtime you pick — including a plain operator pattern. |
| **Dapr Agents** | Python agent framework on Dapr runtime (durable workflows, state, pub/sub) | **v1.0 GA** (2026-03-23, CNCF), v1.0.5 (2026-06), ~744★ | Dapr's mTLS/SPIFFE + access-control building blocks | **Different model** — a code framework, not a CRD-driven BYOA runtime; teams write Dapr apps | **Production-grade for resilience, but a different shape.** If teams write Python and you want durable execution over declarative CRDs, it's compelling — but it's not "drop a BYO image behind an A2A contract." |
| **ARK — agents-at-scale** (McKinsey) | K8s CRDs (Agent/Model/Query/Team/Tool/Memory) for agentic workloads | **v0.1.68**, MIT, ~419★ | References multi-tenant dashboards; not verified as enforced authz | CRD-driven, BYO images plausible | **Too early (0.1.x, extremely rapid releases), not CNCF, single-vendor.** Watch, don't build on. |
| **Plain Helm/operator contract** | Teams ship their own Deployment + Service; platform defines a thin contract (A2A/OTel/LiteLLM endpoints, network policy, RBAC) | N/A (you own it) | **You use native K8s RBAC + Keycloak + your gateway** — no gap to work around | Maximum: any image, any framework | **The zero-lock-in baseline.** If you don't need kagent's ADK loop, tool-server CRDs, and UI, this gives full authz control and portability. More glue to build; nothing to un-adopt later. |

**Honest read:** if the requirement is genuinely *self-service BYOA for multiple internal teams with isolation*, the OSS-kagent answer is "not yet, no ETA." The credible ways to actually meet that requirement are **(a) pay for Solo Enterprise for kagent**, **(b) evaluate Rosso**, whose entire premise is the identity/authz kagent defers, or **(c) build a plain operator contract** and own the authz with your existing Keycloak + gateway + Cilium. kagent-OSS is the right choice **only** if you accept the single-trusted-operator scope for the foreseeable future.

---

## 7. Licensing

- **kagent (OSS):** **Apache-2.0** — permissive, no concerns under your policy. ~3,612★, single-vendor (Solo.io).
- **Open-core seam:** the security/multi-tenancy features you most need — **OIDC IdP integration, `AccessPolicy` authorization (L7 waypoint / L4 ztunnel), RFC-8693 STS on-behalf-of token exchange, per-user Kubernetes RBAC, prompt audit, multi-cluster health, ClickHouse-backed observability** — are in **Solo Enterprise for kagent**, a commercial product. **No public pricing.** This is exactly the "open-core with the enterprise gate on the feature you need" pattern your licensing policy flags for scrutiny. The seams *are* open standards (OIDC, OTel, A2A, MCP, RFC-8693), so a later exit to a different authz layer is technically feasible — but you'd be exiting the whole product, not toggling a feature.
- **agentgateway:** Apache-2.0.
- **Alternatives:** Rosso/Rossoctl Apache-2.0; agent-sandbox Apache-2.0; Dapr Agents Apache-2.0; ARK **MIT**. All permissive; none AGPL. No licensing blockers among the alternatives.

**Policy takeaway:** kagent-OSS passes on license. The concern is not the license text — it's that the **production-grade authz is behind a paywall**, which under your "open-core acceptable only when seams allow exit" rule means: fine to *start* on kagent-OSS, but budget for either the enterprise license or a migration if multi-team lands.

---

## 8. Resource footprint

**Lab (Talos-in-Docker on a MacBook, 1 CP + 1 worker, no ingress, no CSI):** kagent fits. *Verified defaults from `helm/kagent/values.yaml`:*

| Component | requests | limits |
|---|---|---|
| Controller | 100m CPU / 128Mi | 2 CPU / 512Mi |
| UI | 100m / 256Mi | 1 CPU / 1Gi |
| Bundled Postgres (dev only) | 250m / 256Mi | 500m / 512Mi |
| kagent-tools MCP | 50m / 128Mi | – / 256Mi |
| Per agent pod | (unset by default; you must set `resources`) | – |

- **Storage:** works with your vendored local-path-provisioner — a small PVC for the bundled Postgres (or use the already-deployed Postgres 17.5 and skip the bundled one; note the chart's bundled Postgres has **no pgvector**, so agent *memory* / vector search needs an external pgvector-capable Postgres).
- **No ingress needed:** port-forward the UI (8001) and controller (8083), consistent with the lab's port-forward-only posture.
- **Observability caps:** keep OTel tracing off or sampled and Prometheus metrics scoped — the Grafana Cloud 15k active-series cap (~7.5k used) has little headroom; do **not** enable a metrics-generator on traces.

**DC-scale multi-team:** controller HA = 2–3 replicas (leader election, active/passive) at ~2 CPU / 512Mi each; external HA Postgres (with pgvector if using memory); per-team namespaces with `ResourceQuota`; agent pods sized per workload (set requests/limits explicitly — the chart doesn't). Real sizing depends on agents-per-cluster, which is **unquantified upstream** — validate in the lab first. If you go Solo Enterprise, add Istio ambient (ztunnel per node + waypoints), agentgateway, oauth2-proxy, and ClickHouse — a materially larger footprint.

---

## 9. Recommendations

**Lab now (P1):**
1. Deploy **kagent v0.9.12** (stable, pinned) — **not** v0.10.0-rc. Pin `kagent-crds` and `kagent` chart versions explicitly in ArgoCD; schema churn makes unpinned tracking dangerous.
2. Set **`controller.auth.mode: trusted-proxy`** with oauth2-proxy → Keycloak for authenticated identity-in-logs (even though authz stays Noop — you want the audit trail).
3. **Single trusted operator only.** Port-forward-only; no ingress on controller/UI.
4. **Mandatory L7 Cilium policy** on agent→controller restricted to A2A/MCP paths; validate exact paths/labels against the running controller before enforcing.
4b. **Front kagent's management API/UI with agentgateway** once Keycloak and the gateway are up (§5.1 C1): Keycloak JWT validation at the listener plus a CEL policy gating mutating methods on `/api/*` by group claim. This is the closest thing to the authorization kagent lacks, and it is OSS. Route agent MCP tool calls through the gateway too (C2).
5. **Per-agent ServiceAccounts with zero write verbs**; hand-author identities in Git (never auto-create). Kyverno admission to deny Agents carrying destructive tool names.
6. Use the **already-deployed Postgres 17.5** (external DB) rather than the bundled dev Postgres; add pgvector only if you enable agent memory.
7. Wire **LiteLLM** as the model endpoint with per-agent virtual keys (budgets/rate limits).
8. Observability: enable controller Prometheus metrics (scoped) + OTLP traces to Alloy **with two-layer PII redaction on**; keep metrics-generator off.

**Defer to DC:**
- Controller HA (2–3 replicas), external HA Postgres.
- **The multi-team decision.** Do NOT promise self-service BYOA for untrusted teams on OSS kagent. Before the DC build, run a **bake-off**: Solo Enterprise for kagent (priced) vs. Rosso hands-on vs. plain operator contract.

**Prerequisites before trusting kagent beyond single-operator:**
- #1270 shipped **and** namespace-filtered authorization **and** A2A authorization **and** audit logging — currently none have an ETA.
- Or: adopt the enterprise/Rosso/operator path instead.

---

## 10. Open questions (need hands-on validation)

1. **Empirical escalation test:** from a BYO agent pod, attempt a controller management call (`POST /api/agents`) as `admin@kagent.dev`. Confirm it succeeds in `unsecure` and is blocked by the L7 policy. If it succeeds through the policy, file an upstream security report.
2. **Exact L7 paths & agent pod label** for the Cilium endpoint selector — validate `/api/a2a/{ns}/*`, `/api/a2a-sandboxes/{ns}/*`, `/mcp` against a live v0.9.12 and v0.10 controller (the substrate `a2a-sandboxes` path is new).
3. **Does `trusted-proxy` + method policies actually deny a non-admin's management mutations,** or does `NoopAuthorizer` still permit them? Read the gRPC `MethodPolicies` wiring on the deployed version — the v0.10 task-ownership scoping may cover more than the CRUD API does.
4. **Agents-per-controller ceiling** — no upstream number exists. Load-test in the lab.
5. **ModelConfig custom base-URL field** for pointing at LiteLLM — confirm the exact field in `modelconfig_types.go` on the pinned version.
6. **OTLP genai-capture suppression** — verify `OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT=false` reaches agent pods when set via `controller.env`, specifically on the Python ADK runtime.
7. **v0.9.12 vs v0.10 CRD migration** — confirm whether adopting v0.10 later forces a `v1alpha2`→`v1alpha3` migration and what the blast radius is (the substrate `SandboxAgent`/`AgentTemplate` types suggest a non-trivial model shift).
8. **Rosso hands-on** — does its SPIRE-native identity + "Ready" authorization actually deliver enforced per-agent/per-user isolation at v0.7.0, and how heavy is the SPIRE + agent-sandbox + ambient dependency in your Talos lab?
9. **The east-west chokepoint hypothesis (§5.1)** — set `KAGENT_URL` to an agentgateway address, deny direct agent→controller traffic in Cilium, and confirm agent A2A/MCP still works while management calls are refused by gateway CEL policy. If this holds, agentgateway covers all four enforcement paths on OSS and the Istio-ambient/Enterprise waypoint is avoidable. **Highest-value single experiment in this report.**
10. **CEL policy on kagent's REST surface (§5.1 C1)** — confirm `request.method` + `request.path` matching behaves against kagent's actual routes, and that `auth.mode: trusted-proxy` consumes the identity header agentgateway asserts (header name/claim alignment).

---

*Prepared for the platform-engineer build/no-build decision. Load-bearing claims verified against kagent source at `main` (2026-08-28), release tags through v0.10.0-rc4, and the project's CNCF self-assessment; commercial-feature claims are from Solo.io docs and marked as vendor-sourced.*
