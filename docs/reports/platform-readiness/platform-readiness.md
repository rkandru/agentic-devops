# Platform Readiness — Consolidated Blockers Matrix

**Date:** 2026-08-29
**Synthesizes:** [kagent-runtime](../kagent-runtime/kagent-runtime.md) · [agentgateway](../agentgateway/agentgateway.md) · [grafana-lgtm](../grafana-lgtm/grafana-lgtm.md) · [keycloak](../keycloak/keycloak.md) · [spiffe-spire](../spiffe-spire/spiffe-spire.md) · [byok-inference](../byok-inference/byok-inference.md)
**Scope:** blockers ranked by severity for (a) the lab build, (b) the DC deployment, (c) offering the platform to internal teams as a product — with the dependency order between areas. Every blocker links back to a section of its source report.

---

## 1. The one-paragraph verdict

The stack composes: **Keycloak (adopt) → agentgateway OSS (adopt) → LiteLLM (keep, upgrade urgently) → kagent v0.9.12 (adopt, scoped to single-operator) → observability hybrid (Grafana Cloud + self-hosted Tempo/Grafana OSS for LLM traces) → SPIFFE/SPIRE (defer on triggers)**. Nothing forces an alternative tool anywhere — every "too many limitations, recommend the alternative" check came back in favor of the proposed stack, with named fallbacks recorded. The single structural blocker for the *product* vision is **self-service multi-team BYOA on OSS kagent**: authorization is permit-everything, the fix has no ETA, and the real multi-tenancy layer is Solo Enterprise. That blocker does not stop the lab build or a curated-teams DC deployment (GitOps-reviewed CRDs, single trusted operator); it stops *untrusted-team self-service*, and the DC decision on it is an explicit bake-off (§5).

## 2. Per-pillar verdicts

| Pillar | Verdict | Fallback if it fails | Report |
|---|---|---|---|
| Identity | **Keycloak 26.7.2** — adopt; single realm, teams as groups; no blockers | Dex (lean, loses token exchange + user mgmt) | [keycloak §1](../keycloak/keycloak.md) |
| Gateway | **agentgateway v1.5.0** — adopt OSS; MCP strong, A2A second-class | Envoy AI Gateway v1.0 (MCP+LLM); LiteLLM's own A2A gateway (small scale) | [agentgateway §1, §6](../agentgateway/agentgateway.md) |
| BYOK model access | **LiteLLM** — keep as budget/spend system of record; upgrade v1.77.3 → v1.98.0 **now** | Envoy AI Gateway + thin custom spend ledger | [byok-inference §1, §6](../byok-inference/byok-inference.md) |
| Agent runtime | **kagent v0.9.12** — adopt under single-operator gate; multi-team self-service BLOCKED on OSS. **But first ask whether it is needed at all** — for pure BYOA a plain platform contract is defensible ([do-you-need-kagent](../kagent-runtime/do-you-need-kagent.md)) | Solo Enterprise / Rosso v0.7 / plain operator contract (bake-off) | [kagent-runtime §1, §6](../kagent-runtime/kagent-runtime.md) |
| Observability | **Hybrid** — Grafana Cloud (metrics/logs) + self-hosted Tempo + Grafana OSS (LLM traces); full LGTM at DC with AGPL justification | VictoriaMetrics+VictoriaLogs if AGPL vetoed (loses trace store) | [grafana-lgtm §1, §9](../grafana-lgtm/grafana-lgtm.md) |
| Workload identity | **SPIFFE/SPIRE** — do not deploy; adopt on triggers T1–T5; cheap prep now (pin trust-domain names, one SA per agent) | cert-manager csi-driver-spiffe (single-cluster mTLS only) | [spiffe-spire §11–12](../spiffe-spire/spiffe-spire.md) |

## 3. Blockers ranked by severity

### 3.1 Immediate — act before or at the start of the lab build

| # | Blocker | Severity | Source | Action |
|---|---|---|---|---|
| B1 | **Deployed LiteLLM v1.77.3 is vulnerable to a CVSS 9.9 priv-esc→RCE chain** (CVE-2026-47101/47102/40217; complete fix v1.83.14). Also predates the weak-password-hash and `/config/update` fixes. Lab perimeter (no ingress, default-deny) limits exposure, but this is the platform's spend system of record. | **BLOCKER (security)** | [byok §3, §4.2](../byok-inference/byok-inference.md) | Upgrade to v1.98.0; rehearse the 21-minor Prisma migration on a DB copy; pin image by digest (Mar 2026 PyPI compromise); hold the pin through the Rust-core cutover (2026-12-01). |
| B2 | **kagent OSS authorization is permit-everything** (`NoopAuthorizer` in every auth mode; `auth.mode: unsecure` default falls back to `admin@kagent.dev`; #1270 open, unassigned, scope excludes namespace filtering/A2A authz/audit). Port-8083 control-plane escalation chain from agent pods is intact. | **BLOCKER (untrusted self-service)** / MAJOR (curated teams & single-operator, mitigable) | [kagent §4.2, §5.1](../kagent-runtime/kagent-runtime.md) | **Partly compensated by agentgateway** — see §7. Front kagent's API with gateway CEL authz on method+path against Keycloak claims; per-tool MCP authz; `trusted-proxy` for identity. Still required: L7 Cilium policy on agent→controller, per-agent zero-write RBAC, GitOps review of CRDs. Never onboard untrusted teams on OSS kagent. |
| B3 | **"Teams bring personal API keys" violates provider ToS** — the naive BYOK reading is off the table. | **BLOCKER (design)** — resolved by redesign | [byok §2.3](../byok-inference/byok-inference.md) | Adopt platform policy: one org Anthropic account → Console workspace per team (provider-side spend caps + rate limits) → workspace key encrypted in LiteLLM → teams see only virtual keys. |

### 3.2 Major — need a compensating control that is ours to build/operate

| # | Blocker | Severity | Source | Compensating control |
|---|---|---|---|---|
| M1 | LiteLLM JWT/OIDC auth is Enterprise-gated — Keycloak tokens can't reach the LLM hop in OSS (confirmed independently by four reports). | MAJOR | [keycloak §4](../keycloak/keycloak.md), [byok §4.2](../byok-inference/byok-inference.md) | Keycloak JWTs validated at agentgateway; virtual keys stay internal platform plumbing. |
| M2 | Keycloak Standard Token Exchange is same-realm only, confidential clients, no actor_token. | MAJOR (design constraint) | [keycloak §2, §4](../keycloak/keycloak.md) | Single-realm design (one realm, teams as groups, one confidential client per agent). Right shape for one org anyway. |
| M3 | Loki/Mimir/Tempo do no authentication — `X-Scope-OrgID` is trusted blindly; Grafana OSS lacks data-source permissions/LBAC. | MAJOR | [lgtm §4](../grafana-lgtm/grafana-lgtm.md) | Build the Keycloak-fronted auth proxy → tenant-header layer once; Alloy sets tenants server-side; Cilium blocks direct backend access; per-team Grafana orgs/instances. |
| M4 | agentgateway OSS K8s mode has no dollar budgets/spend ledger (token limits only; budget CRD + spend UI = Solo Enterprise); A2A support is second-class (thin docs, spec version unpinned). | MAJOR | [agentgateway §4](../agentgateway/agentgateway.md) | LiteLLM stays system of record for spend (validated from both directions); pilot A2A before relying on it; Envoy AI Gateway is the named fallback. |
| M5 | kagent emits no agent-level Prometheus metrics (traces only) and captures LLM content in traces by default; LiteLLM v1.77.3 emits **non-semconv** OTel attributes — redaction built against today's trace shape breaks at upgrade. | MAJOR | [kagent §5](../kagent-runtime/kagent-runtime.md), [byok §5](../byok-inference/byok-inference.md), [lgtm §5](../grafana-lgtm/grafana-lgtm.md) | Upgrade LiteLLM first, enable OTel v2 (≥1.86.0), capture a live trace, fix the redaction contract (`gen_ai.input/output.messages`), two-layer redaction (source suppression + Alloy OTTL strip on the Cloud export path). |
| M6 | Quarterly forced upgrades on two security-critical components: Keycloak (only latest minor patched; Aug 2026 CVSS 9.1 next-day fix) and LiteLLM (weekly cadence, 16 CVEs 2024–26). | MAJOR (operational) | [keycloak §3](../keycloak/keycloak.md), [byok §3](../byok-inference/byok-inference.md) | Standing upgrade routine: Renovate image tags, staged in lab, monthly LiteLLM / quarterly Keycloak. This is a headcount commitment, not a config. |
| M7 | Cilium coexistence with agentgateway has zero documented evidence either way (GatewayClass contention, xDS under default-deny, egress holes). | MAJOR (unknown) | [agentgateway §5, §10](../agentgateway/agentgateway.md) | Top lab-validation item — resolve empirically before anything depends on the gateway. |
| M8 | LGTM is mid-rearchitecture (Mimir/Tempo 3.0 scale-out modes moved onto Kafka; Loki 4.0 pending; SSD mode deprecated; MinIO archived). | MAJOR (DC timing) | [lgtm §3, §4](../grafana-lgtm/grafana-lgtm.md) | Monolithic Kafka-free modes in lab and early DC; adopt new architectures fresh at DC scale-out time; SeaweedFS/Ceph RGW, never MinIO. |

### 3.3 Minor / accepted

- kagent pre-1.0 schema churn (`v1alpha2`→`v1alpha3` substrate) — pin v0.9.12, don't touch v0.10-rc ([kagent §3](../kagent-runtime/kagent-runtime.md)).
- Vendor concentration: kagent 7/8 maintainers Solo.io; agentgateway Solo-weighted but LF/AAIF-governed; LiteLLM two-founder VC company; mitigated by open seams (Gateway API, OpenAI-compatible endpoints, OTel, Postgres we own).
- LiteLLM open-core tier drift (Prometheus metrics moved tiers before) — re-verify the free list at every upgrade; spend queries straight off Postgres as fallback ([byok §7](../byok-inference/byok-inference.md)).
- Grafana Cloud 15k-series cap — relabel/drop per-virtual-key series at Alloy; confirm what contract the cap is actually on ([lgtm §8, §10](../grafana-lgtm/grafana-lgtm.md)).
- AGPL for unmodified LGTM server components — justification drafted in [lgtm §7](../grafana-lgtm/grafana-lgtm.md); record the decision (supersedes the prior "prefer Cloud over self-hosted Tempo" ruling for traces).

## 4. Dependency order (what blocks what)

```
1. LiteLLM upgrade (B1)  ── unblocks ──▶ OTel v2 / redaction contract (M5), per-team credential routing (B3 design)
2. Keycloak (single realm) ── prerequisite for ──▶ agentgateway JWT validation + token exchange,
                                                   kagent trusted-proxy identity, LGTM auth proxy (M3), ArgoCD/kubectl SSO
3. agentgateway ── needs Keycloak; must clear Cilium validation (M7) ──▶ tool-level authz, exchange flow
4. Tempo + Grafana OSS (lab traces) ── needs M5 contract ──▶ observability before agents
5. kagent (scoped) ── needs 2,3,4 in place (identity, gateway, traces) ──▶ first BYOA pilots (curated teams)
6. SPIFFE/SPIRE ── deferred; triggers tracked ── consumer side (agentgateway) already shipped
```

Sequencing in words: **fix the security debt, then identity, then the gateway, then observability, then the runtime** — agents come last, which matches the prior "observability before agents" ruling.

## 5. Readiness by goal

| Goal | Status | What stands in the way |
|---|---|---|
| **(a) Lab build** | **GO** — everything fits the 2-node Docker-on-Mac cluster (Keycloak ~1.25Gi, gateway ~small, Tempo+Grafana ~0.8Gi, kagent ~1Gi, SPIRE not deployed) | Only B1 (upgrade first) and the validation list in §6 |
| **(b) DC deployment (curated internal teams, GitOps-reviewed)** | **GO with conditions** | M6 upgrade routines staffed; M3 auth proxy built; M8 monolithic-mode choices; HA shapes per pillar reports |
| **(c) Self-service product for internal teams** | **BLOCKED** on the runtime authz layer | The B2 bake-off: price Solo Enterprise for kagent vs hands-on Rosso evaluation vs plain operator contract. Decide at DC design time; do not promise self-service before it. |

## 6. Top lab-validation items (aggregated from the six reports' open questions)

1. **Cilium × agentgateway** — GatewayClass non-contention, xDS under default-deny, egress holes (M7).
2. **End-to-end token exchange** — user token (aud: gateway) → agentgateway `oauthTokenExchange` → Keycloak 26.7 → narrowed token → downstream; claims survival (groups, azp). Both sides claim it; nobody has proven it in this stack.
3. **kagent escalation test** — management call from a BYO agent pod as `admin@kagent.dev`; confirm the L7 policy blocks it; validate exact A2A paths for the policy. **Then the §7 chokepoint hypothesis**: point `KAGENT_URL` at agentgateway, deny direct controller access in Cilium, and check A2A/MCP still work while management calls are refused by CEL policy. If it holds, the last enforcement gap closes on OSS and the Enterprise/ambient waypoint is avoidable — the highest-value single experiment in this research.
4. **LiteLLM 1.77.3→1.98.0 migration rehearsal** on a DB copy; then per-team credential routing tier/behavior; then OTel v2 live-trace capture to fix the redaction contract with the LGTM pillar.
5. **Talos wiring** — K8s 1.36 structured authentication config machine patch for kubectl OIDC; (later) SPIFFE CSI behavior on Talos.
6. **agoda llm-traces plugin vs LiteLLM v2 spans on Grafana 13.2** — decides plugin vs OpenLIT for LLM-trace UX.

## 7. The composition that carries the platform: agentgateway in front of kagent

The pillar reports were written independently, and the most consequential finding only appears when two of them are read together. kagent's authorization gap (B2) and agentgateway's capabilities are **complementary in a way that changes the practical risk posture** — detailed in [kagent §5.1](../kagent-runtime/kagent-runtime.md).

The enabling fact: agentgateway's CEL authorization applies to **plain HTTP routes**, not only MCP — matching on `request.method`, `request.path`, and `jwt.*` claims. So the management API that kagent leaves wide open can be authorized at the gateway against Keycloak claims.

| Enforcement path | Covered by | Status |
|---|---|---|
| Human/API → kagent management API + UI | agentgateway CEL on method+path + Keycloak JWT | **OSS ✓** — the direct `NoopAuthorizer` substitute |
| Agent → MCP tools | agentgateway per-tool CEL (`mcp.tool.name`) | **OSS ✓** — documented, first-class |
| Agent → LLM egress | agentgateway fronting the model provider (→ LiteLLM here) | **OSS ✓** — the officially documented kagent pairing |
| On-behalf-of → Kubernetes API | agentgateway RFC 8693 exchange (v1.4.0+) → Keycloak → K8s 1.36 structured auth | **OSS path exists** (Solo's documented answer is Enterprise STS); chain unproven |
| **Agent → controller :8083 (escalation chain)** | **Not reachable by a north-south gateway** | **Gap** — Solo's answer is an Istio ambient waypoint (Enterprise). OSS: L7 Cilium policy (mandatory today), or the untested `KAGENT_URL`-through-the-gateway chokepoint |

**Why this matters for the product goal:** it moves curated multi-team use from "safe because nothing is exposed" to "safe because a hardened Rust proxy enforces Keycloak-claim authorization" — a real boundary. It does **not** unblock untrusted self-service, because `kubectl apply` on an `Agent` CRD bypasses every gateway and the east-west chain survives. The bake-off in §5 still stands.

**Consequence for sequencing:** this raises the priority of Keycloak and agentgateway relative to kagent — they are not merely adjacent pillars, they are kagent's missing security layer. §4's order already reflects this; §7 is the reason it is not negotiable.

---

*Every severity and claim above traces to a section of the six pillar reports; nothing new is asserted here except §7, which is a composition of the kagent and agentgateway findings verified against agentgateway's authorization and kagent-integration docs. The pillar reports carry the version pins and primary-source citations.*
