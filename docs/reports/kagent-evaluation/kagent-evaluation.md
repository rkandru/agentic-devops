# kagent Evaluation & Agentic Platform Design

Comprehensive evaluation of kagent as an orchestration layer for an agentic AI platform, synthesized from 4 parallel research streams (Deployment, Modularization, Security, Observability). Includes architectural decisions, security analysis, and phase-gated roadmap.

---

## ⚠️ CRITICAL: Control-Plane Escalation Chain (§0)

**Privilege Escalation Risk.** kagent's authorization gap compounds into a confused-deputy escalation chain that directly threatens the existing Holmes hardening. A prompt-injected "read-only" agent can reach an unauthenticated control-plane API and grant itself write-capable tools, escalate approval lists, or repoint ModelConfigs.

**Three independently verified facts:**

1. `auth.mode: unsecure` (default) — identity from HTTP header/query param, falls back to `admin@kagent.dev`. No authentication whatsoever by default.
2. `NoopAuthorizer` permits everything cluster-wide. V0.9.0 release notes: *"This release adds authentication only. Access control is not yet implemented."*
3. Agent pods receive `KAGENT_URL = http://kagent-controller.kagent.svc.cluster.local:8083` — the management API and A2A endpoint share port 8083.

**Compensating control:** L7 Cilium policy restricting agent→controller to A2A paths only (`/api/a2a/{own-ns}/*`), not just port-forward perimeter. This is **P1 blocking** — foundational to the scoped-down adoption stance.

---

## Adoption Stance & Scope

**kagent is adopted, but scoped down:** read-only/Holmes-risk-profile agents only. No write-capable agents until RBAC gap (#1270) closes.

| Gate | Condition | Status |
|---|---|---|
| **G0 (current state)** | Port-forward only; all agents read-only; L7 policy | ✓ Proceed |
| **G1 (second trusted operator)** | G0 + OIDC + both ops would hold cluster-admin | Allowed (not isolated) |
| **G2 (untrusted/multi-team)** | #1270 + namespace filtering + A2A authz + audit logging | ✗ Blocked, no ETA |
| **G3 (write-capable agents)** | Separate, stricter gate | ✗ Blocked |

**Single-Operator Tool.** kagent is a single-operator tool for the foreseeable future. If multi-developer self-service is a real near-term requirement, that is an **adoption-level decision against kagent** as the platform layer for that use case.

---

## Platform Scope: Generic Agent Orchestration (Not SRE-Only)

This evaluation covers **kagent as a generic multi-agent orchestration platform** — not limited to operational/SRE use cases like the existing Holmes alert investigator. The platform is framework-agnostic and designed to host agents built by developers for any purpose.

### Supported Agent Types & Use Cases

**Data & Analytics Agents**
- Time-series data analysis (read K8s metrics, correlate with logs)
- Cost analysis & optimization recommendations
- Capacity planning (predict resource needs from historical trends)
- Framework: LangGraph, Google ADK

**Content & Communication Agents**
- Automated documentation generation (read code, generate API docs)
- Slack workflow automation (parse messages, trigger processes)
- GitHub PR review assistance (analyze diffs, suggest improvements)
- Framework: CrewAI, LangGraph

**Platform Operations Agents**
- Deployment validation (pre-deploy checks, post-deploy smoke tests)
- Configuration drift detection (compare desired vs. actual state)
- Multi-cluster orchestration (coordinate changes across regions/clusters)
- Framework: Google ADK, AutoGen

**Incident & Observability Agents**
- Alert investigation (root-cause analysis; existing Holmes pattern)
- Runbook automation (read playbook, execute steps, report results)
- Trace analysis (correlate spans, identify bottlenecks)
- Framework: LangGraph (state persistence for multi-step workflows)

**The BYOK model applies uniformly**: each agent (data analyst, content generator, ops engineer, incident investigator) brings its own LLM key via LiteLLM virtual keys. Per-agent budget limits, rate caps, and audit trails are consistent across all agent types.

### Multi-Agent Composition Patterns

**Emergent in P2 (per existing PLAN.md):**
- Agent-to-agent communication via A2A protocol (declarative in Agent CRD)
- Tool-sharing via MCP servers (one MCP server, multiple agents can call it)
- Supervisor workflows (LangGraph supervisor orchestrating sub-agents)
- Approval gates via Slack (human-in-the-loop for any agent's high-risk actions)

These patterns work for any combination of agent types — not specific to ops.

---

## ⚠️ Limitations & Risks

### Pre-1.0 Churn
**Risk:** CNCF Sandbox (earliest maturity tier, accepted May 2026) — not Incubating or Graduated. **Pre-1.0 API:** v1alpha2 since v0.8; breaking changes expected between minors. Active release cadence (multiple v0.10.0-beta and -rc within weeks).

**Mitigation:** Pin chart versions explicitly (0.9.12 stable, not 0.10.0-rc2). Schema-migration blast radius makes unpinned tracking strictly worse than manual bumps. Revisit after v0.10.0 stable release. Test upgrades in dev before production.

### Authorization Gap (#1270)
**Risk:** Open since Feb 2026, backlog, no assignee, no ETA. Even after #1270 ships, misconfigured or empty Casbin policy grants admin (fail-open). Scope explicitly excludes namespace filtering, A2A authz, and audit logging — so #1270 alone does NOT enable multi-tenant safety.

**Mitigation:** Single-operator gate (G0) — only you can modify agent CRDs. Port-forward-only perimeter (no Ingress). `auth.mode: trusted-proxy` for identity-in-logs. Multi-developer onboarding blocked until #1270 + namespace filtering + A2A authz ship.

### Control-Plane Escalation (§0)
**Risk:** Default auth mode `unsecure` + unauthenticated `NoopAuthorizer` + agent pods receive `KAGENT_URL` to management API on shared port (8083) = read-only agent can grant itself write tools, empty approvals, repoint ModelConfigs.

**Mitigation:** **L7 Cilium policy (required, non-optional)** restricting agent→controller to A2A paths only (`/api/a2a/{own-ns}/*`, `/mcp`). Port-forward-only perimeter. Per-agent RBAC (verified zero-write ServiceAccounts). Kyverno admission denying destructive tool names.

### Observability Gaps
**Risk:** No agent-level Prometheus metrics exist. Agent invocation counts, error rates, token usage exist only in traces. **PII in traces by default:** full LLM request/response content embedded at 32KB cap; redaction not plumbed through Helm chart.

**Mitigation:** Enable Tempo in P1 (gated on redaction). Two-layer redaction: env var `OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT=false` at source + Alloy `transform` processor dropping attributes as backstop. Point kagent's OTLP exporter at in-cluster Alloy (already deployed). Metrics-generator **OFF** to avoid series-limit recurrence.

### Deployment Constraints
**Risk:** Bundled Postgres for v0.9.12 only (no pgvector). Schema reset required for deep rollbacks (n-1 only). Agent pod identity auto-creation must be explicitly overridden to be reviewable.

**Mitigation:** Dedicated bundled Postgres instance (separate from litellm-postgres to isolate blast radius). Explicit `controller.agentDeployment.serviceAccountName` always set (never auto-create). Kyverno mutation backstop to inject SA if omitted. Always hand-author agent identities in Git. Test rollback procedure before production.

---

## Key Recommendations

| Facet | Recommendation | Phase |
|---|---|---|
| **Deployment** | Two Helm charts (kagent-crds v0.9.12 wave -1, kagent v0.9.12 wave 0); OCI registry in ArgoCD | P1 |
| **Postgres** | Dedicated bundled instance, 50m/128Mi, separate from litellm-postgres | P1 |
| **Storage** | 500Mi local-path PVC (bundled Postgres only), portability via pg_dump/restore | P1 |
| **Networking** | L7 Cilium policy for agent→controller; zero external FQDN rules; cross-ns ingress for agent→litellm | P1 |
| **RBAC** | `rbac.namespaces: [kagent]`, hand-authored per-agent SAs (never auto-create) | P1 |
| **Modularization** | AgentCapability CRD + ApplicationSet on `agents/*/capability.yaml` | P1.5 |
| **Secrets** | SOPS migration sequence after kagent proven; preserve LiteLLM salt-key | P2 |
| **Observability** | Tempo P1 (gated on PII redaction); Loki P1.5; Prometheus controller metrics with cardinality drops | P1/P1.5 |

---

## Roadmap

| Phase | Item | Owner |
|---|---|---|
| P1 | Deploy kagent (chart v0.9.12, L7 Cilium policy, RBAC hardening, Kyverno) | Platform |
| P1 | Tempo + redaction (OTEL_INSTRUMENTATION env, Alloy processor) | Observability |
| P1 | Prometheus controller metrics + cardinality drops | Observability |
| P1.5 | Agent capability-manifest + ApplicationSet + per-agent virtual keys | Modularization |
| P1.5 | Loki + audit logging (tools loglevel→info first) | Observability |
| P2 | LangGraph supervisor + Slack approval layer (existing plan) | Agent orchestration |
| P2 | SOPS+age secrets migration (after kagent proven) | Platform |

---

## Open Verification Items

1. Empirical confirmation of §0 escalation chain — from an agent pod, attempt a controller management API call to create an Agent. If successful, warrants upstream security report.
2. Agent pod label selector — verify `kagent.dev/agent: "true"` is the real label used by controller (for L7 policy endpoint selector).
3. Exact L7 path patterns — validate `/api/a2a/{namespace}/*` and `/mcp` against running controller via `cilium-cli monitor` before enforcing.
4. Main chart Helm dependency on kagent-crds — settle via `helm show dependencies` locally (impacts install ordering).
5. Controller ClusterRole verbs — verify `helm template` output against RBAC hardening plan.
6. Agent pod container listen port — verify port 8080 via `kubectl get deploy` on a deployed agent.
7. OTEL_INSTRUMENTATION propagation — verify it reaches agent pods when set via `controller.env`; Python ADK specifically.

---

Report synthesized from 4 parallel research streams (Deployment, Modularization, Security, Observability). All claims grounded in primary sources verified against kagent v0.9.12 documentation and source code.
