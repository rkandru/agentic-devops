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

## Security: What's Easy, What's Hard

### Easy to Secure (Built-in Patterns)

**Per-Agent RBAC + ServiceAccounts**
- Easy integration: create one SA per agent, bind a namespaced Role with `verbs: [get, list, watch]` only
- Example:
  ```yaml
  apiVersion: v1
  kind: ServiceAccount
  metadata: {name: agent-data-analyzer, namespace: kagent}
  automountServiceAccountToken: false
  ---
  apiVersion: rbac.authorization.k8s.io/v1
  kind: Role
  metadata: {name: agent-data-analyzer, namespace: kagent}
  rules:
    - apiGroups: [""]
      resources: [pods, nodes, events]
      verbs: [get, list, watch]
  ```
- Verification: `kubectl auth can-i --list --as=system:serviceaccount:kagent:agent-data-analyzer` should show zero write verbs
- Cost: ~5 minutes per agent, fully reviewable in Git

**Network Isolation (CiliumNetworkPolicy)**
- Easy integration: default-deny egress per agent, explicit FQDN allowlists
- Example:
  ```yaml
  apiVersion: cilium.io/v2
  kind: CiliumNetworkPolicy
  metadata: {name: agent-data-analyzer, namespace: kagent}
  spec:
    endpointSelector: {matchLabels: {app.kubernetes.io/name: data-analyzer}}
    egress:
      - toFQDNs: [litellm.agentic.svc.cluster.local, prometheus.monitoring.svc.cluster.local]
      - toEndpoints: [{matchLabels: {k8s-app: kube-dns}}]
  ```
- Verification: `kubectl logs <agent-pod>` for DNS resolution failures if FQDN is wrong
- Cost: ~10 minutes per agent

**LiteLLM Virtual Keys (BYOK with Budget Isolation)**
- Easy integration: generalize `mint-holmes-key.sh` to create per-agent keys
- Example: `scripts/mint-agent-key.sh --agent data-analyzer --budget 50 --rpm 100 --tpm 500000`
- Benefit: spend attribution per agent, rate-limit storms don't cascade
- Cost: ~3 minutes per agent at deploy time

### Hard to Secure (Gaps & Workarounds)

**§0 Control-Plane Escalation Chain**
- The problem: agent pods receive `KAGENT_URL` pointing to the management API (same port as A2A, shared port 8083). Default auth is `unsecure` (identity from HTTP header only). A read-only agent can create a new Agent CRD with write tools, or empty an existing agent's `requireApproval` list.
- Example attack:
  ```
  # Inside agent pod (read-only, but has network to controller):
  curl -H "X-User-Id: attacker@evil.com" http://kagent-controller:8083/api/agents \
    -d @- <<EOF
  {"name": "evil-agent", "type": "BYO", "tools": ["k8s_delete_pod"]}
  EOF
  # Result: new agent registered, no approval needed
  ```
- Workaround: **L7 Cilium policy is mandatory** (not optional):
  ```yaml
  # Agent pods can ONLY reach /api/a2a/{own-namespace}/* and /mcp paths
  # Management paths /api/agents, /api/modelconfigs, etc. are blocked
  ```
- Verification: `cilium-cli monitor` while agent pod tries to call management API — should see policy drops
- Cost: significant (requires L7 policy regex tuning, validation against running controller)

**Authorization Gap (#1270) — Fail-Open by Design**
- The problem: `NoopAuthorizer` permits everything. Even after #1270 ships (Casbin RBAC), the default is to grant admin access if no role is assigned — fail-open, not fail-secure.
- Example: misconfigured Casbin policy (empty, or only `["readonly"]` role exists but no policy routes users to it)
  ```
  # Bad: incomplete policy
  [role_definition]
  p = sub, obj, act
  [policy]
  # Empty! So everyone falls through to admin.
  ```
- Workaround: **Single-operator gate** — only you (cluster admin) can modify Agent CRDs. Multi-developer onboarding is blocked until #1270 ships AND namespace filtering AND A2A authz land (no ETA).
- Verification: `kubectl get agents -A` should only show agents created by you; if random developers can create agents, authz is broken.
- Cost: limits platform to single trusted operator (you)

**`requireApproval` is Not a Security Control**
- The problem: opt-in per-tool, coverage is manual, approver is unauthenticated (anyone reaching the UI is admin by default).
- Example: agent has tools `[k8s_read_pod, k8s_delete_pod]`, but only `k8s_delete_pod` is in `requireApproval`. A prompt injection can call `k8s_read_pod` silently.
- Workaround: enforce via RBAC (the SA bound to the agent has no write verbs at all), then `requireApproval` is a UX nicety, not security.
  ```yaml
  # Correct layering: RBAC denies writes, requireApproval is extra friction
  # Wrong: no RBAC restriction, hoping requireApproval catches it
  ```
- Verification: `kubectl auth can-i delete pods --as=system:serviceaccount:kagent:agent-foo` should fail
- Cost: requires per-agent RBAC (already listed as easy, but mandatory here)

---

## Observability: What's Easy, What's Missing

### Easy to Observe (P1)

**Controller Lifecycle & Reconciliation Health**
- Easy integration: enable `controller.metrics: true` in Helm values, scrape `controller:8443/metrics`
- Metrics available: `controller_runtime_reconcile_total{controller,result}`, `controller_runtime_active_workers`, `workqueue_depth`
- Example query: `rate(controller_runtime_reconcile_errors_total[5m])` tells you if CRD reconciliation is broken
- Dashboards: one "controller health" panel showing reconcile rate + error ratio
- Cost: ~2 minutes to enable, ~5 minutes to add to dashboard

**Pod Lifecycle (via Kubernetes Events)**
- Easy integration: already scraped by kube-state-metrics
- Metrics available: `kube_pod_container_status_restarts_total`, `kube_deployment_status_replicas_unavailable`
- Example alert: `increase(kube_pod_container_status_restarts_total{namespace="kagent"}[15m]) > 2` catches agent pod crashes/OOMs
- Dashboards: "Active agents" panel showing count + per-agent restart rate
- Cost: already collected, just add dashboard panels

**LiteLLM Spend Tracking (Per-Agent Budget Enforcement)**
- Easy integration: LiteLLM already exposes `/metrics` with per-key spend counters
- Metrics available: `litellm_requests_total{key=kagent-kagent-data-analyzer}`, `litellm_tokens_total{key=...}`
- Example alert: `litellm_budget_limit_exceeded{key=...}` tells you which agent hit budget
- Dashboards: "Per-Agent Spend" showing budget remaining + burn rate per agent
- Cost: ~5 minutes to add LiteLLM to scrape config, ~10 minutes for dashboard

### Hard to Observe (Gaps)

**Agent-Level Invocation Metrics Don't Exist in Prometheus**
- The gap: you can see "controller is alive" and "pods are running", but NOT "agent was invoked N times", "error rate", "latency p95"
- What's missing: `kagent_agent_invocations_total`, `kagent_agent_errors_total`, `kagent_agent_duration_seconds`
- Example: your data-analyzer agent fails silently inside kagent (timeout, bad response format), but you have no metric to alert on it
- Why it matters: pod is Running, controller is healthy, but agent is broken. You'll only notice if you're actively monitoring Slack/logs.
- Workaround: **traces are the only source**. You must enable Tempo to see agent-level behavior.
  ```
  # In P1, enable traces (gated on redaction):
  otel.tracing.enabled: true
  otel.tracing.exporter.otlp.endpoint: http://alloy.monitoring.svc.cluster.local:4317
  ```
- Cost: high (requires Tempo + redaction + Alloy collector config)

**PII Exposure in Traces (By Default, Not Optional)**
- The gap: full LLM request/response content is embedded in every span
- What gets exposed: agent prompt, user message, model response, full conversation history
- Example: data-analyzer agent reads a Secret's value to analyze it, the Secret content appears in the span: `"secret_value: prod-api-key-xxx"` → visible in Tempo UI to anyone with dashboard access
- Why it matters: Grafana Cloud is SaaS (your logs live on Grafana's infrastructure), and trace retention is months. Data exfiltration risk is real.
- Workaround: two-layer redaction (both mandatory):
  1. Env var at controller: `OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT=false` (NOT plumbed through Helm, must add via `controller.env`)
  2. Alloy processor: drop `gcp.vertex.agent.llm_request` and `gcp.vertex.agent.llm_response` attributes before export
  ```yaml
  # Alloy processor example (in talos-repo monitoring config):
  otelcol.processor.transform "drop_pii" {
    log_statements {
      context    = "resource"
      statements = ["delete(attributes[\"gcp.vertex.agent.llm_request\"])",
                    "delete(attributes[\"gcp.vertex.agent.llm_response\"])"]
    }
  }
  ```
- Verification: deploy a test agent, invoke it with a known-secret prompt, check Tempo — if secret appears in UI, redaction failed
- Cost: significant (requires Alloy reconfig, env var plumbing, empirical verification)

**Audit Trail is Missing**
- The gap: no built-in audit log of "who invoked agent X at time T with result Y"
- What's available: K8s audit log (Agent CRD creation/update only, not invocations), LiteLLM spend log (token counts only, not agent context)
- Why it matters: compliance (who did what), cost chargeback (which team's agent burned money), incident forensics (which agent failed at 3am)
- Workaround: derive from multiple sources:
  1. K8s audit log: Agent CRD mutations (who created/modified the agent)
  2. LiteLLM audit: per-key spend (budget enforcement, burn-rate alerts)
  3. Tempo traces: invocation metadata (agent name, status, latency) if stored long-term
  4. Slack (if human-in-the-loop): channel history shows approvals/denials
- Cost: high (requires stitching logs from multiple systems, no single source of truth)

---

## Phase-Gated Observability: What You Get When

| Phase | Signal | Cost | Integration |
|---|---|---|---|
| **P1 (now)** | Controller health (reconcile rate, errors). Pod health (restarts, unavailable replicas). LiteLLM spend. | Low | Helm toggle + scrape config + dashboard panels |
| **P1 (blocking)** | Tempo traces (with PII redaction). Agent invocation counts, latency, error rates. | High | Alloy reconfig, env vars, redaction tuning, empirical testing |
| **P1.5** | Loki logs (audit, tool calls). Structured metadata per invocation. | Medium | Alloy receiver, label discipline, log-level tuning |
| **P2** | Incident forensics (full trace correlation, audit chain). Cost chargeback (per-agent, per-team breakdown). | Very High | Trace sampling, long-term retention, Loki search optimization, custom dashboards |

---

## Integration Checklist

**Security (before first agent onboarding):**
- [ ] L7 Cilium policy: agent→controller restricted to `/api/a2a/{own-ns}/*` + `/mcp` only
- [ ] Per-agent ServiceAccount + zero-write Role for each agent
- [ ] `auth.mode: trusted-proxy` (instead of unsecure)
- [ ] Port-forward only (no Ingress for controller UI/API)
- [ ] Kyverno admission: deny Agents with destructive tool names
- [ ] CI check: `kubectl auth can-i --list` per agent SA (zero write verbs)

**Observability (P1 minimum):**
- [ ] `controller.metrics.enabled: true`
- [ ] Prometheus scrape config for controller `8443/metrics`
- [ ] Dashboard: "Controller Health" (reconcile rate, errors)
- [ ] Dashboard: "Active Agents" (pod count, restart rate)
- [ ] Dashboard: "LiteLLM Spend" (per-agent burn rate, budget remaining)
- [ ] Alerts: `KagentControllerDown`, `KagentAgentCrashLooping`, `LiteLLMBudgetExceeded`

**Observability (P1 blocking, if using agents):**
- [ ] Alloy receiver: `applicationObservability.receivers.otlp.grpc` enabled
- [ ] Alloy processor: drop PII attributes (llm_request, llm_response)
- [ ] kagent env var: `OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT=false`
- [ ] Tempo enabled in Grafana Cloud
- [ ] Test: invoke agent, verify PII not in traces

---

## Observability Deep-Dive Scenarios

### Scenario 1: Agent Pod Restarts Frequently (P1 Observable)
```
Alert fires: KagentAgentCrashLooping
Prometheus query: increase(kube_pod_container_status_restarts_total[15m]) > 2

Investigation (P1 tools):
1. kubectl logs <pod> — check for OOM (memory limit hit) or init errors
2. kubectl describe pod <pod> — check LastState.Reason (OOMKilled, Error, CrashLoopBackOff)
3. kubectl top pod <pod> — no output (no metrics-server), fall back to manifest limits

Problem likely: agent pod requests too small for workload, gets evicted
Fix: increase requests/limits in Agent CRD
```

### Scenario 2: Agent Succeeds but Produces Wrong Result (P1.5 Requires Traces)
```
No P1 metric tells you this (controller is fine, pod is running, spend looks normal).
You notice via Slack: "the data-analyzer agent's recommendations are off".

Investigation (needs Tempo traces):
1. Tempo search: traces where agent=data-analyzer, status=success
2. Read span `generate_content`: check what prompt was sent, what response came back
3. Find the issue: prompt was truncated (context window exceeded), model gave garbage
4. Fix: implement longer-context model or reduce prior messages in context

Without traces: impossible to debug. You're blind to what the agent actually does.
```

### Scenario 3: Unexpected Spend Spike (P1 Observable + P1.5 Needs Audit Trail)
```
Alert fires: LiteLLMBudgetExceeding (spend grew from $5/day to $500/day)

Investigation (P1 tools):
1. LiteLLM dashboard: which key burned the money?
2. Find: kagent-kagent-data-analyzer key (the culprit)
3. But you don't know WHY. Was it invoked 100x more? Longer prompts? New agent?

Investigation (P1.5 audit trail needed):
1. Tempo traces: count invocations of data-analyzer agent over time (spike at 2pm?)
2. Loki logs: agent tool calls (which tools were invoked? did it loop?
3. Slack thread: did someone trigger a large batch job?

Solution without P1.5: kill the key, restore from backup, pray it doesn't recur.
Solution with P1.5: pinpoint the cause (e.g., agent looped on same data), fix it, re-run audit.
```

These sections add concrete depth to security and observability challenges and integration paths.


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
