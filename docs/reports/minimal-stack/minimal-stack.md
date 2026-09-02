# Default Tools, and the Bare-Minimum Stack

**Date:** 2026-09-02
**Method:** measured against the running cluster, not read from docs. Tool
inventory pulled live from the kagent tool server over MCP; resource figures
from the running pods' declared requests.
**Question:** what ships with kagent by default, and what is the smallest stack
that still gives kagent + agentgateway + Keycloak + observability?

---

## 1. Executive summary

**Two findings, one of which is a security matter rather than a sizing one.**

1. **kagent ships 124 tools, enabled by default, and one of them is `shell` —
   "Execute shell commands".** 40 of the 124 mutate state. The set includes
   `k8s_execute_command`, `k8s_apply_manifest`, `cilium_delete_policy_rules` and
   `cilium_uninstall_cilium`. The research's threat model says a *declarative*
   agent can only escalate a prompt injection if it also holds a shell, an
   arbitrary-HTTP, or an internet-style tool. **The default install ships
   exactly that capability**, so the precondition the model treats as the
   mitigating factor is satisfied out of the box.
2. **The minimum stack is roughly half of what is deployed** — about
   **1.8 Gi of requests versus 3.7 Gi today** — and almost all of the reducible
   weight is optional kagent subcomponents. Keycloak alone is 1,280 Mi, or 72%
   of that minimum, and it is the only component whose size is worth arguing
   about.

Recommendation in one line: **disable `kagent-tools` regardless of sizing**, and
treat the UI (plus the oauth2-proxy that exists only to front it) as the next
thing to drop if the platform is driven by API rather than by humans.

---

## 2. What ships by default

Pulled live from `kagent-tools` over MCP (`tools/list`, server version 0.2.1):

| prefix | count | what it covers |
|---|---:|---|
| `cilium_` | 58 | endpoints, policy, BPF, KV store, service mesh, pcap |
| `k8s_` | 22 | full CRUD on cluster resources, plus exec |
| `istio_` | 13 | install, waypoints, manifests, proxy status |
| `kubescape_` | 10 | posture scanning |
| `argo_` | 8 | rollouts |
| `helm_` | 6 | repo, install, uninstall |
| `prometheus_` | 5 | query, labels, targets |
| `datetime_` | 1 | current time |
| **`shell`** | **1** | **"Execute shell commands"** |
| | **124** | |

**40 of 124 are mutating.** The ones worth naming:

| tool | why it matters |
|---|---|
| `shell` | Arbitrary command execution. This is the escalation precondition, shipped enabled. |
| `k8s_execute_command` | `kubectl exec` into any pod the ServiceAccount can reach. |
| `k8s_apply_manifest` / `k8s_create_resource` / `k8s_delete_resource` / `k8s_patch_resource` | Full write path to the API server. |
| `k8s_create_resource_from_url` | Fetches a **remote URL** and applies it. Both an egress channel and a supply-chain one. |
| `cilium_delete_policy_rules` | Deletes network policies — including the L7 policy that is this platform's control on the east-west escalation path. |
| `cilium_uninstall_cilium` | Removes the CNI. |
| `helm_uninstall` / `istio_install_istio` | Cluster-wide software changes. |

### 2.1 What this does and does not mean

Being in the catalogue is **not** the same as being callable. An agent gets only
the tools its `Agent` CRD grants, so a correctly-written declarative agent holds
three read tools and none of the above.

Three things stop that from being reassuring on its own:

- **The tool server is reachable independently of any CRD.** It listens on
  `kagent-tools:8084`, and the controller re-exposes MCP at `/mcp` on `:8083` —
  a path this platform's L7 policy deliberately allows, because legitimate tool
  calls need it. Whether an agent can enumerate tools it was never granted
  through that proxy is **untested here** and is the single most useful
  follow-up experiment (§6).
- **A BYO agent ignores the CRD tool list entirely.** It is arbitrary code; the
  tool grant is a declarative-agent concept.
- **`cilium_delete_policy_rules` is a tool that can remove the control that
  contains the tools.** Any layered defence with that property deserves to be
  removed rather than reasoned about.

`kagent-tools.enabled: false` removes all of it, costs 128 Mi, and — for a
platform whose agents use their own MCP servers — costs nothing else.

---

## 3. What is actually running, and what each part is for

Measured requests from the live pods:

| component | requests | required for the minimum? |
|---|---:|---|
| Keycloak | 1,280 Mi | **Yes** — the identity the whole authz story reads from |
| Holmes (×2, rollout stalled) | 1,536 Mi | No — a workload, not platform |
| kagent controller | 128 Mi | **Yes** — the runtime itself |
| kagent-tools | 128 Mi | **No** — §2 |
| kagent UI | 128 Mi | **No** — if the platform is API-driven |
| kagent kmcp | 64 Mi | **No** — only for `MCPServer` CRDs; `RemoteMCPServer` is core |
| kagent oauth2-proxy | 64 Mi | **No** — exists only to front the UI |
| agentgateway control plane | 128 Mi | **Yes** — fetches JWKS, serves xDS |
| agentgateway proxy | 64 Mi | **Yes** — the enforcement point |
| Postgres | 128 Mi | **Yes** — Keycloak sessions + kagent state |
| Grafana MCP | 64 Mi | No — a tool surface, not platform |
| Alloy | 50 Mi | **Yes** — the observability path |
| **total deployed** | **3,762 Mi** | |

---

## 4. The bare minimum

### 4.1 Absolute minimum — API-driven, no human UI

| component | requests |
|---|---:|
| Keycloak | 1,280 Mi |
| agentgateway (control plane + proxy) | 192 Mi |
| kagent controller | 128 Mi |
| Postgres | 128 Mi |
| Alloy → Grafana Cloud | 50 Mi |
| **total** | **1,778 Mi** |

Values to get there:

```yaml
# kagent
kagent-tools: {enabled: false}     # −128Mi, and removes shell + 39 other mutating tools
kmcp:         {enabled: false}     # −64Mi, unless you use MCPServer CRDs
querydoc:     {enabled: false}     # −64Mi
oauth2-proxy: {enabled: false}     # −64Mi, only fronts the UI
ui:           {replicas: 0}        # −128Mi  ← note: there is NO ui.enabled flag
# plus the ten bundled sample agents, each its own Deployment:
k8s-agent: {enabled: false}
kgateway-agent: {enabled: false}
istio-agent: {enabled: false}
promql-agent: {enabled: false}
observability-agent: {enabled: false}
argo-rollouts-agent: {enabled: false}
helm-agent: {enabled: false}
cilium-policy-agent: {enabled: false}
cilium-manager-agent: {enabled: false}
cilium-debug-agent: {enabled: false}
grafana-mcp: {enabled: false}
```

**The UI has no `enabled` toggle** — verified against the chart templates; it is
always rendered. `replicas: 0` is the available lever, which leaves a Deployment
object behind but no pod.

### 4.2 Practical minimum — keep the UI

Add back UI (128 Mi) + oauth2-proxy (64 Mi) = **1,970 Mi**. Worth it the moment
a non-engineer needs to interact with an agent; pointless otherwise, and note
that neither adds a single authorization capability — the UI is unauthorized by
kagent and the proxy only authenticates.

### 4.3 What cannot be reduced, and the one thing worth arguing about

- **agentgateway needs both halves.** The control plane fetches JWKS and serves
  xDS; the proxy enforces. Neither is optional, and 192 Mi is already small.
- **Postgres is shared**, so it is one instance for both Keycloak and kagent
  rather than two.
- **Keycloak at 1,280 Mi is 72% of the minimum.** That is the official baseline
  including 10k cached sessions, and it is the only line worth challenging. The
  named lighter alternative is **Dex** (~50 Mi, stateless Go). What Dex costs
  you: no user store, no admin UI, no local groups — and no RFC 8693 token
  exchange in the form this platform's design assumes. For a lab whose users are
  two test accounts, Dex federating to an upstream IdP is genuinely viable and
  would take the minimum to roughly **550 Mi**. For anything that later needs
  service-account clients with per-agent identities, Keycloak earns its size.

---

## 5. Observability — the minimum that is honest

Currently Alloy (50 Mi) ships metrics and logs to Grafana Cloud. That is the
cheapest arrangement that works and it needs no change to stay minimal.

The thing to know before calling it done: **agent traces carry prompt and
completion content**. Shipping those to a SaaS is a data-egress decision, not a
sizing one. The two honest options:

- **Metrics + logs to Cloud, no agent traces.** Free, and what is deployed. You
  lose per-invocation visibility into what agents actually did.
- **Add self-hosted Tempo** (~512 Mi with a small PVC) and keep prompt content
  in-cluster, exporting only redacted spans. This is what the observability
  research recommends and is deferred here purely to keep the build finishable.

There is no minimal option that gives you agent-level trace content *and* keeps
prompts off a SaaS. Pick which of the two you are giving up.

---

## 6. Recommendations

**Do now, regardless of sizing:**

1. `kagent-tools.enabled: false`. The security argument stands on its own: it
   ships `shell`, and it ships a tool that deletes the network policies this
   platform depends on. Agents here use their own MCP servers.
2. `kmcp.enabled: false` and `querydoc.enabled: false` — unused, 128 Mi.

**Decide deliberately:**

3. UI + oauth2-proxy (192 Mi) — keep only if humans need a console. Neither adds
   authorization.
4. Keycloak vs Dex — only worth revisiting if 1,280 Mi is actually the
   constraint. It is 72% of the minimum, so if the answer is ever "shrink the
   platform", this is the only line that moves the number materially.

**Validate before trusting §2.1:**

5. **Can an agent reach tools it was never granted, through the controller's
   `/mcp` proxy?** The L7 policy allows `POST /mcp` because legitimate tool
   calls need it. If tool enumeration and invocation are not scoped per-agent
   behind that proxy, then the CRD tool list is a UX convenience rather than a
   boundary — which would change how much the platform can rely on it. This is
   cheap to test and has not been tested.

---

## 7. One-line answer

Turn off `kagent-tools`, `kmcp`, `querydoc`, the ten sample agents and the
bundled grafana-mcp; run the UI only if humans need it. That leaves **Keycloak +
agentgateway + kagent controller + Postgres + Alloy at ~1.8 Gi**, of which
Keycloak is 72% — and it removes a default-enabled `shell` tool in the process,
which is the more important half of the change.
