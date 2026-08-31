# SPIFFE & SPIRE: Workload Identity Explained, and When This Platform Actually Needs It

**Report date:** 2026-08-29
**Versions referenced:** SPIRE v1.15.3 (2026-08-21), spire Helm chart 0.30.1 (appVersion 1.15.3), Cilium 1.19.5 (lab), agentgateway v1.5.0 (2026-08-27), LiteLLM v1.77.3-stable (lab), Istio 1.30.4 docs
**Audience:** platform engineers fluent in Kubernetes, OIDC, and mTLS who are new to SPIFFE/SPIRE
**Character:** primarily an educational deep-dive, plus a decision framework for this specific platform

---

## Executive summary

SPIFFE is a standard for giving **software workloads** cryptographic identities the way OIDC gives **humans** identities; SPIRE is its CNCF-graduated reference implementation. It solves the "secret zero" problem — how does a workload prove who it is without first being handed a secret? — by *verifying observable properties* of the workload (which node, which namespace, which service account) instead of checking a password.

The verdict for this platform, up front:

- **Do not deploy SPIRE in the lab now.** Nothing in the current stack requires it, and the one integration that would have made it a near-term win — Cilium's SPIRE-backed mutual authentication — is **disabled by default since Cilium 1.19.0 and deprecated as of 1.20**, with Cilium steering users to a ztunnel integration that does *not* use SPIRE ([Cilium 1.19.0 release notes](https://github.com/cilium/cilium/releases/tag/v1.19.0), [Cilium upgrade guide, 1.20 notes](https://docs.cilium.io/en/latest/operations/upgrade/)).
- **The ecosystem is moving toward you anyway.** agentgateway v1.5.0 (2026-08-27) added native SPIFFE Workload API support — it can source its mTLS identity from SPIRE and expose the caller's SPIFFE ID to policy ([release notes](https://github.com/agentgateway/agentgateway/releases)). When agent-to-gateway mTLS becomes a requirement, the consumer side is already built.
- **Keycloak first is the right sequencing.** Keycloak answers "which human/team/OAuth client is this?"; SPIFFE answers "which running process is this?". They are complementary, not competing. Adopt SPIRE later, on explicit triggers (cross-cluster calls, audited mTLS requirements, non-Kubernetes workloads, external tenancy) — the framework in §12 maps each trigger to a platform phase.

Everything below is either verified from primary sources (linked inline), or explicitly marked *inferred* / *unverified*.

---

## 1. The problem: "who is this workload?"

### 1.1 Humans have identity infrastructure; workloads mostly don't

When a person logs into your platform, a mature machine answers the question "who is this?": Keycloak (or any OIDC IdP) authenticates them, issues a signed token with claims, and every downstream service validates that token against published keys. Nobody emails passwords around.

Workloads — an agent pod, a LiteLLM proxy, a cron job — usually get something much worse: an API key in a Secret, a password in an env var, a long-lived certificate someone generated three years ago. These are **bearer secrets**: whoever holds them *is* the identity. They leak into logs, git history, and backup snapshots; they rarely rotate; and revoking one is a fire drill.

### 1.2 Secret zero

Suppose you decide to fix this with a secrets manager (OpenBao, say). The agent pod authenticates to OpenBao and fetches its database password. But *how does it authenticate to OpenBao?* With… another secret. You've moved the problem, not solved it. The first credential in any chain — the one that bootstraps all the others — is called **secret zero**, and no amount of vaulting eliminates it. Something must vouch for the workload *without the workload presenting a pre-shared secret*.

The only way out is **attestation**: a trusted party *observes* properties of the workload — what node it runs on, what container image, what Kubernetes service account — and issues an identity based on those observations. An analogy that will carry through this whole document: a birth certificate isn't issued because the baby presented ID; it's issued because an authority *witnessed the birth*. Every later document (passport, driver's license) chains back to that witnessed fact.

### 1.3 "But a Kubernetes ServiceAccount token already IS a workload identity"

Correct — and this is the most important thing to internalize before evaluating SPIRE, because it defines the bar SPIRE must clear.

A modern **projected ServiceAccount token** (`serviceAccountToken` projected volume) is a short-lived, audience-bound JWT signed by the cluster, containing the namespace, service account, and (bound tokens) the pod's name and UID. The API server publishes its verification keys at an OIDC discovery endpoint, so external systems can validate these tokens — this is exactly how EKS/GKE/AKS "workload identity federation" works, and how SPIRE itself trusts nodes (§3.4). For a **single cluster** where everything speaks HTTP-with-bearer-tokens, SA tokens are a genuinely good workload identity, and this platform already relies on them (HolmesGPT's hardened RBAC is SA-token-based).

Where SA tokens fall short:

| Gap | Why it matters |
|---|---|
| **Cluster-scoped trust** | The token is signed by *this* cluster's keys. Cross-cluster (lab → DC) or cluster→VM calls need every verifier to trust every cluster's issuer, individually plumbed. It's an employee badge that only opens doors in one building. |
| **Not an mTLS credential** | An SA token is a bearer JWT. It cannot terminate or originate mutual TLS; anyone who captures it can replay it within its lifetime. If auditors ask for "mTLS between services," SA tokens don't answer. |
| **Kubernetes-only** | A bare-metal service, a VM, a CI runner have no ServiceAccount. |
| **Coarse attestation** | The token asserts "namespace + service account," full stop. It cannot assert "and it's running the approved image" or "and only on nodes with label X." |
| **One format, one issuer** | You can't get an X.509 certificate, or a token that a *differently rooted* trust domain will accept, out of the SA token machinery. |

SPIFFE/SPIRE exists to close exactly these gaps — and if none of them are open wounds for you, you don't need it yet. That sentence is the entire decision framework in miniature.

### 1.4 SPIFFE vs Keycloak: passports vs employee badges

Keycloak issues identities to **humans and OAuth clients**: interactive logins, refresh tokens, consent, roles, client-credentials grants for services that were *registered by a human with a client secret* (a pre-shared secret — secret zero again). SPIFFE issues identities to **running processes**, rooted in attestation rather than registration-with-a-secret.

Extending the analogy: **Keycloak is the HR badge office** — it knows who the employees are, what departments they belong to, what doors they may open. **SPIFFE is the passport system** — it certifies *what/who a bearer verifiably is*, in a format any border checkpoint (mTLS peer, JWT validator) in any cooperating country can verify. A platform generally wants both: badges for people and their apps, passports for the machines. They meet in the middle (a service can present a SPIFFE identity *to Keycloak or LiteLLM* in exchange for scoped tokens — §6).

---

## 2. SPIFFE from first principles

**SPIFFE** (Secure Production Identity Framework For Everyone) is a set of open specifications — not software — defining how workload identity is named, documented, and delivered. All definitions below are from the [SPIFFE concepts documentation](https://spiffe.io/docs/latest/spiffe-about/spiffe-concepts/).

### 2.1 SPIFFE ID — the name on the passport

A **SPIFFE ID** is a URI uniquely identifying a workload:

```
spiffe://<trust-domain>/<workload-identifier>
e.g. spiffe://prod.acme.internal/ns/agents/sa/billing-agent
```

The path is free-form by spec; in Kubernetes the near-universal convention is `/ns/<namespace>/sa/<serviceaccount>`.

### 2.2 Trust domain — the country

The **trust domain** (`prod.acme.internal` above) "corresponds to the trust root of a system": one independent identity infrastructure with its own signing keys. All passports of a country are verifiable against that country's root keys. Separate security environments (prod vs lab, or later: per-tenant) should be separate trust domains. It *looks* like a DNS name but need not resolve to anything.

### 2.3 SVID — the passport document itself

An **SVID** (SPIFFE Verifiable Identity Document) is "the document with which a workload proves its identity." Two formats:

- **X.509-SVID** (preferred): an ordinary X.509 certificate whose SAN carries the SPIFFE ID as a URI, plus its private key. This is a *full mTLS credential* — it can both prove identity and encrypt the channel. Like a passport, it's useless to a thief without the matching private key (the passport photo/biometrics).
- **JWT-SVID**: a signed JWT carrying the SPIFFE ID as `sub` and a mandatory **audience**. Needed when workloads talk through L7 middleboxes that terminate TLS. The spec itself flags it as "susceptible to replay attacks" — which is why it's audience-scoped and short-lived. Think of it as a **letter of introduction addressed to one specific recipient**, rather than a passport: if intercepted, it only works at that one address, briefly.

SPIRE's defaults make both aggressively short-lived: **X.509-SVIDs default to 1 h, JWT-SVIDs to 5 m, the in-cluster CA to 24 h** (`default_x509_svid_ttl`, `default_jwt_svid_ttl`, `ca_ttl` in the [server config reference](https://github.com/spiffe/spire/blob/main/doc/spire_server.md)). Rotation is automatic and continuous — this is the property that makes stolen credentials nearly worthless and revocation mostly unnecessary.

### 2.4 Workload API — how the passport is handed over (no secret zero)

The **Workload API** is the delivery mechanism, and it's the clever part: a local Unix domain socket (in Kubernetes: mounted into the pod) that a workload simply calls — **with no authentication token whatsoever**. Per the spec, "the Workload API does not require that a calling workload have any knowledge of its own identity, or possess any authentication token when calling the API." The agent on the other side of the socket figures out who's calling by *looking* (workload attestation, §3.5), then hands over the right SVID, private key, and trust bundle, and keeps streaming rotated versions.

This is the secret-zero fix: identity is *ambient*, derived from where and what you verifiably are — like being issued your birth certificate because the registrar witnessed the birth, not because you showed an earlier document.

### 2.5 Trust bundle and federation — recognizing foreign passports

A **trust bundle** is "a collection of one or more CA root certificates that the workload should consider trustworthy" — the border checkpoint's book of genuine signing keys. Verifying a peer = checking its SVID chains to a root in the bundle *and* (typically) authorizing its SPIFFE ID.

**Federation** is two trust domains exchanging trust bundles (over an authenticated `https_spiffe`/`https_web` bundle endpoint) so each can verify the other's SVIDs — two countries exchanging specimen signatures so border agents recognize each other's passports. Each country still decides *admission* (authorization) itself. This is the mechanism you'd use for lab↔DC or per-tenant trust domains.

---

## 3. SPIRE: the passport office

**SPIRE** (SPIFFE Runtime Environment) is the CNCF-graduated reference implementation. Latest release: **v1.15.3, 2026-08-21** ([releases](https://github.com/spiffe/spire/releases)); Apache-2.0. Two binaries, per the [SPIRE concepts documentation](https://spiffe.io/docs/latest/spire-about/spire-concepts/):

- **spire-server** — the *national passport office*: the CA for one trust domain. Holds signing keys (pluggable key manager, incl. HSM/KMS), stores **registration entries**, attests agents, signs SVIDs. State lives in a datastore: "only the built-in SQL plugin can be used" — SQLite (default), **PostgreSQL**, or MySQL.
- **spire-agent** — the *regional registry office*, one per node (a DaemonSet in Kubernetes). It proves its own legitimacy to the server (node attestation), then serves the Workload API socket locally, attests workloads that connect, and hands out SVIDs it has pre-fetched and cached from the server. Workload requests are served from local cache — no per-request round-trip to the server.

### 3.1 Registration entries — the rulebook

A **registration entry** maps a SPIFFE ID to a set of **selectors** — observable properties a workload must have to receive that identity — plus a parent (which agents may issue it). E.g.: *"`spiffe://lab.internal/ns/agents/sa/billing-agent` is issued to any process that the k8s workload attestor sees running in namespace `agents` under ServiceAccount `billing-agent`."* Entries are the office's rulebook: who qualifies for which passport. Managing them by hand doesn't scale; in Kubernetes the **spire-controller-manager** automates it (§4.2).

### 3.2 Node attestation — accrediting the regional office

Before an agent may issue anything, it must prove *the node it runs on* is legitimate. The agent's node-attestor plugin gathers platform-specific proof (cloud instance identity documents on AWS/GCP/Azure, TPM quotes, or — on Kubernetes — a **PSAT**, §4.1); the server independently validates it and issues the agent its own SVID. Multi-factor, platform-rooted accreditation of each regional office by the national office.

### 3.3 Workload attestation — checking the birth records

When a process calls the Workload API socket, the agent extracts the caller's PID from the socket connection, then interrogates local authorities — the kernel, the container runtime, **the kubelet** — about that PID. The k8s workload attestor discovers the pod's namespace, service account, labels, image, etc., expresses them as selectors, matches them against registration entries, and returns the matching cached SVID. The workload never asserted anything about itself; the registrar checked the records directly.

### 3.4 Issuance and rotation flow (end to end)

1. Server starts; generates/loads CA (optionally chained to an **upstream authority** — your existing PKI, cert-manager, or a parent SPIRE server); trust bundle goes in the datastore.
2. Agent boots, performs node attestation, gets its agent SVID.
3. Agent pulls the registration entries it's authorized for, sends CSRs, caches signed SVIDs.
4. Workload connects to the socket → workload attestation → SVID + key + trust bundle streamed back, with rotations pushed continuously thereafter.

### 3.5 High availability and scale

Verified from the [scaling guide](https://spiffe.io/docs/latest/planning/scaling_spire/): run **multiple spire-servers sharing one datastore** ("configure all servers in same trust domain to read and write to the same shared datastore"); the docs bluntly note "the datastore has shown in general to be the biggest performance bottleneck." For multi-region/multi-cloud, **nested topologies** (child servers holding intermediates from a parent) avoid a geo-distributed database. Order-of-magnitude sizing from the same guide: ~1,000 workloads across ~100 agents ≈ 2 server units with 16 CPU cores and 8 GB RAM — far beyond this platform's early needs.

### 3.6 OIDC Discovery Provider — making JWT-SVIDs legible to the outside world

The [spire-oidc-discovery-provider](https://github.com/spiffe/spire/blob/main/support/oidc-discovery-provider/README.md) is a small sidecar service that serves `/.well-known/openid-configuration` and a JWKS endpoint (`/keys`) for the trust domain, polling SPIRE for current keys (default every 10 s). Result: **any system that can validate an OIDC JWT can validate a JWT-SVID** — AWS IAM role federation, OpenBao/Vault JWT auth, or any API that does standard JWKS validation — without knowing SPIRE exists. This is the main bridge between the passport system and badge-reader infrastructure that only speaks OIDC.

---

## 4. SPIRE on Kubernetes, concretely

The recommended install is the **`spire` chart from [spiffe/helm-charts-hardened](https://github.com/spiffe/helm-charts-hardened)** — current chart **0.30.1, appVersion 1.15.3** (verified from [Chart.yaml](https://raw.githubusercontent.com/spiffe/helm-charts-hardened/main/charts/spire/Chart.yaml)). Note the repo self-labels the charts **beta** ("All the helm charts in this repo are beta"). One chart deploys the whole stack: spire-server (StatefulSet, with spire-controller-manager as a sidecar), spire-agent DaemonSet, the SPIFFE CSI driver, and the OIDC discovery provider (plus optional extras: the Tornjak management UI and the SPIKE secrets components).

### 4.1 Node attestation via `k8s_psat`

On Kubernetes, agents prove node legitimacy with a **Projected Service Account Token** (PSAT): a short-lived, audience-bound SA token projected into the agent pod. The server validates it via the **Kubernetes TokenReview API**, extracting namespace/SA/pod/node metadata, and derives the agent identity `spiffe://<td>/spire/agent/k8s_psat/<cluster>/<node-uid>`; an allowlist restricts which SAs may attest ([plugin doc](https://github.com/spiffe/spire/blob/main/doc/plugin_server_nodeattestor_k8s_psat.md)). Neat recursion worth noticing: SPIRE bootstraps its own trust *from* the Kubernetes SA-token machinery of §1.3 — the cluster is the notary that accredits each regional office.

### 4.2 Registration automation: spire-controller-manager

The [spire-controller-manager](https://github.com/spiffe/spire-controller-manager) (runs inside the server pod) reconciles CRDs into registration entries so nobody runs `spire-server entry create` by hand:

- **ClusterSPIFFEID** — templated identity + pod selectors; one default resource like the below covers every workload you opt in:

```yaml
apiVersion: spire.spiffe.io/v1alpha1
kind: ClusterSPIFFEID
metadata:
  name: agent-workloads
spec:
  spiffeIDTemplate: "spiffe://{{ .TrustDomain }}/ns/{{ .PodMeta.Namespace }}/sa/{{ .PodSpec.ServiceAccountName }}"
  podSelector:
    matchLabels:
      spiffe.io/spire-managed-identity: "true"
```

- **ClusterFederatedTrustDomain** — declares a federation relationship (lab↔DC later).
- **ClusterStaticEntry** — identities for things *outside* the cluster (VMs, nested servers).

This makes registration-entry lifecycle GitOps-able — entries follow pods declaratively, which matters for the ArgoCD app-of-apps model here.

### 4.3 Getting the socket into pods: the SPIFFE CSI driver

Pods reach the agent's Workload API socket via the [SPIFFE CSI driver](https://github.com/spiffe/spiffe-csi), which does "a read-only bind mount of the directory containing the Workload API Unix Domain Socket into the container" as an ephemeral inline CSI volume — avoiding `hostPath` volumes in *workload* pods (commonly forbidden by policy). Caveats, verified from the README: the driver itself still needs `hostPath` (only in its own DaemonSet), and **if the driver is unhealthy, affected pods can't fully terminate until it recovers**. Lab note: this CSI driver is self-contained (it's a bind-mounter, not a storage provisioner) — it does not depend on the cluster having a storage CSI, so the vendored local-path-provisioner situation is irrelevant to it. *Inferred from its design; validate in the lab.*

### 4.4 How workloads actually consume SVIDs — four patterns

1. **Native (best):** the app links [`go-spiffe`](https://github.com/spiffe/go-spiffe), `spiffe-helper`, or equivalents (Java/Python/Rust libraries exist) and speaks mTLS with auto-rotating identities directly.
2. **Envoy SDS:** the spire-agent socket implements Envoy's Secrets Discovery Service, so any Envoy in front of a workload gets certificates and rotation for free — the mechanism [Istio's SPIRE integration](https://istio.io/latest/docs/ops/integrations/spire/) uses (sidecar mode, via the CSI driver; docs at Istio 1.30.4). Istio **ambient** with SPIRE: not covered by Istio's integration docs — treat as unsupported/unverified today.
3. **spiffe-helper sidecar:** fetches SVIDs, writes them to files, signals the legacy process to reload — for apps that can only read cert files.
4. **Infrastructure consumes it for you:** e.g. agentgateway v1.5.0 (§6.2).

### 4.5 Cilium + SPIRE: verified current state (matters for this lab)

This deserves precision because the lab runs **Cilium 1.19.5** and "Cilium gives us SPIFFE mTLS" would otherwise be the obvious adoption path:

- Cilium's **Mutual Authentication (beta)** feature (introduced 1.14) deploys SPIRE and uses SPIFFE IDs for an *out-of-band* handshake between node agents. In the [1.19 docs](https://docs.cilium.io/en/v1.19/network/servicemesh/mutual-authentication/mutual-authentication/) it is still beta, with long-standing unimplemented items (no per-connection handshake, no encryption-key derivation from the handshake, no Cluster Mesh support, no pen test).
- The [1.19.0 release notes](https://github.com/cilium/cilium/releases/tag/v1.19.0): "The out-of-band Mutual Authentication feature is now **disabled by default**, pending community feedback."
- The [upgrade guide's 1.20 notes](https://docs.cilium.io/en/latest/operations/upgrade/): "Mutual Authentication (Beta) support is now **deprecated and will be removed in a future version**. Consider using Ztunnel Transparent Encryption (Beta) instead."
- The replacement, [Ztunnel Transparent Encryption](https://docs.cilium.io/en/stable/security/network/encryption-ztunnel/) (beta in 1.19/1.20, borrowed from Istio ambient's per-node proxy), **does not use SPIRE**: its CA material is operator-generated (OpenSSL scripts → Kubernetes secrets), issuing ephemeral in-memory certs; namespace-level enrollment; TCP-only; incompatible with Cluster Mesh; and it "interferes with Cilium network policy."

**Conclusion:** do not build any plan on Cilium-mutual-auth-with-SPIRE; it's a dead end. If transparent in-mesh mTLS becomes a requirement on this stack, the candidates are Cilium ztunnel (no SPIRE, still beta) or a mesh like Istio (optionally SPIRE-backed) — a separate evaluation.

### 4.6 A lighter cousin: cert-manager csi-driver-spiffe

[cert-manager csi-driver-spiffe](https://cert-manager.io/docs/usage/csi-driver-spiffe/) delivers X.509 SVIDs (`spiffe://<td>/ns/<ns>/sa/<sa>`) to pods using only cert-manager issuers — **no SPIRE at all**. Identity derives solely from the SA token; there's no multi-factor attestation, no JWT-SVIDs, no OIDC discovery, no federation. If the only requirement that ever materializes is "rotating mTLS certs with identity inside one cluster," this is a much smaller hammer, and cert-manager may be wanted for other reasons anyway. It is the "laminated employee badge with a photo" upgrade — real crypto identity, but still only for this one building.

---

## 5. Enterprise readiness

- **Maturity:** SPIFFE and SPIRE **graduated CNCF on 2022-09-20** (sandbox 2018 → incubating 2020) — the same tier as Kubernetes and Prometheus ([CNCF announcement](https://www.cncf.io/announcements/2022/09/20/spiffe-and-spire-projects-graduate-from-cloud-native-computing-foundation-incubator/)).
- **Production adopters** (per the CNCF graduation announcement): Uber, Netflix, Bloomberg, GitHub, Pinterest, Anthem, Niantic, ByteDance. This is battle-tested infrastructure at hostile scale.
- **Release cadence & security:** steady patch cadence with back-patching of the previous minor (v1.15.3 2026-08-21, v1.15.2 2026-07-09, v1.14.7 2026-05-28 alongside v1.15.1); vulnerabilities via security@spiffe.io; security assessments by **Cure53** and the **CNCF TAG-Security** ([repo](https://github.com/spiffe/spire), [TAG-Security assessment](https://tag-security.cncf.io/community/assessments/projects/spiffe-spire/)).
- **Governance:** vendor-neutral CNCF project; maintainers across HPE, Uber, and others — no single-vendor capture risk, no open-core split in the OSS project itself.
- **Caveat:** the *Helm charts* self-label beta (§4) even though the product is graduated — expect occasional chart-values churn across upgrades.

---

## 6. Relationship to the rest of this stack

### 6.1 Keycloak (identity pillar)

Complementary layers, per §1.4. Concretely on this platform: Keycloak issues tokens for **humans** (SSO into dashboards, kagent UI) and for **registered OAuth clients** (client-credentials for team-owned services — bootstrapped by a client secret). SPIFFE would issue identities for **the pods themselves**, with no bootstrap secret. A mature end-state chains them: workload proves itself with a JWT-SVID → exchanges it at Keycloak (token-exchange / client-assertion, RFC 7523-style, using the SPIRE OIDC provider as the trusted JWKS source) → receives a Keycloak-scoped access token carrying platform roles. *Pattern is standard OIDC federation; specific Keycloak-with-JWT-SVID configuration is unverified — lab validation item.*

### 6.2 agentgateway (A2A/MCP gateway pillar) — verified, and significant

**agentgateway v1.5.0 (2026-08-27)** added first-class SPIFFE support ([release notes](https://github.com/agentgateway/agentgateway/releases)): it "can source its mTLS identity and trust bundle directly from the SPIFFE Workload API. The same rotating SVID can terminate frontend mTLS and authenticate outbound backend connections, while `source.spiffeId` exposes the authenticated identity to CEL policies. Startup fails closed if SPIFFE is enabled but an identity cannot be obtained."

That means once SPIRE exists, **agent→gateway mTLS with per-workload identity and CEL authorization keyed on SPIFFE ID is configuration, not integration work** — the strongest concrete SPIRE consumer in this stack. Worth noting: Solo.io has publicly explored whether pod-granularity SPIFFE identity is *sufficient* for agents (arguing non-deterministic agent replicas may each deserve distinct instance-level identities — [blog, 2025-06-26](https://www.solo.io/blog/agent-identity-and-access-management---can-spiffe-work)); that's a forward-looking design debate, not a blocker.

### 6.3 kagent (agent runtime pillar)

**No SPIFFE/SPIRE integration found** in kagent docs or repos as of 2026-08-29 (searched; absence of evidence, stated as such). kagent-launched agent pods are ordinary pods, so the generic patterns apply: ClusterSPIFFEID matching agent namespaces + CSI-mounted socket + go-spiffe/spiffe-helper in agent images. That last step — teams' BYOA images consuming the Workload API — is the real adoption cost for BYOA (§8).

### 6.4 LiteLLM (BYOK model gateway pillar) — a licensing catch

The clean pattern — agent presents a JWT-SVID to LiteLLM; LiteLLM validates it against the SPIRE OIDC provider's JWKS and maps it to a virtual key's budgets/limits — is exactly what LiteLLM's [JWT/OIDC auth](https://docs.litellm.ai/docs/proxy/token_auth) and [JWT→virtual-key mapping](https://docs.litellm.ai/docs/proxy/jwt_key_mapping) do. **But both are LiteLLM Enterprise (paid) features.** On OSS LiteLLM v1.77.3, agents keep using virtual keys (a bootstrap secret per team — tolerable, budget-scoped, revocable). SPIRE cannot remove that particular secret zero without a LiteLLM license change; flag this to whichever teammate owns the LiteLLM pillar.

### 6.5 Grafana LGTM / Alloy (observability pillar)

SPIRE server and agent expose telemetry with a built-in Prometheus option; key metrics to watch are SVID issuance/rotation rates, attestation failures, and datastore latency. *Metric names unverified — confirm from the [telemetry config](https://github.com/spiffe/spire/blob/main/doc/telemetry_config.md) during lab validation.* Nothing in Alloy/Grafana Cloud conflicts; series volume is trivial next to the 15k cap.

### 6.6 OpenBao / Postgres (supporting cast)

- OpenBao inherits Vault's **cert** and **JWT** auth methods, so workloads could authenticate with X.509-SVIDs or JWT-SVIDs (via the OIDC provider) instead of static tokens — one of the highest-leverage SPIRE payoffs if OpenBao lands. *Pattern verified for Vault upstream; OpenBao parity assumed, unverified.*
- The lab's existing **Postgres 17.5** is a supported SPIRE datastore — no new stateful service needed for a serious deployment.

---

## 7. Operational cost, honestly

What adopting SPIRE actually adds to the on-call surface:

- **A new tier-0 dependency.** With 1 h X.509 TTLs, a server outage is invisible until ~TTL, then *everything* mTLS starts failing as certs expire and can't rotate. HA (≥2 servers + shared Postgres) is mandatory before anything production depends on it. Same math applies to the CA (`ca_ttl` 24 h default) and to clock skew — NTP discipline matters.
- **Agent/CSI failure modes.** Agent down on a node → workloads there stop rotating (grace period = remaining TTL). CSI driver unhealthy → pods on that node can't fully terminate (verified, §4.3) — an eviction/upgrade foot-gun on Talos upgrades.
- **Registration-entry lifecycle.** Mitigated by spire-controller-manager + GitOps, but stale ClusterStaticEntries and federation bundles still need owners.
- **Upgrade cadence.** Monthly-ish patches, ~2 minors/year, plus beta-labeled Helm charts; plan for regular, boring upgrades.
- **The real cost is sociotechnical:** for BYOA, every team's agent must *consume* the Workload API (library, helper sidecar, or rely purely on gateway-terminated mTLS). Platform-side SPIRE is perhaps days of work; fleet-wide consumption is the long tail.

---

## 8. Alternatives and adjacent products

| Option | What it is | License/model | Position vs SPIRE |
|---|---|---|---|
| **K8s SA tokens + OIDC federation** | What you have | free | Right answer *today*, single-cluster, no mTLS requirement (§1.3) |
| **cert-manager csi-driver-spiffe** | SVID certs from cert-manager, no SPIRE | Apache-2.0 | Single-cluster mTLS certs only; no attestation/federation/JWT (§4.6) |
| **Istio (mesh CA)** | Mesh issues SPIFFE-*formatted* identities itself | Apache-2.0 | If you adopt a mesh anyway, you get SPIFFE-shaped mTLS without SPIRE; SPIRE plugs in later for stronger attestation ([integration doc](https://istio.io/latest/docs/ops/integrations/spire/)) |
| **Athenz** | Yahoo's X.509 service identity + RBAC | Apache-2.0, **CNCF Sandbox** (since 2021-01-26, still sandbox — [CNCF](https://www.cncf.io/projects/athenz/)) | Older design (30-day certs, daily refresh), far smaller ecosystem; not recommended here |
| **Defakto (formerly SPIRL, rebranded 2025)** | Managed SPIFFE by SPIFFE co-creator Evan Gilman & Eli Nestorov; $30.75 M raised 2025-10 | Commercial | The "buy" option if SPIRE ops burden ever outweighs budget; standards-based, so a later switch is low-lock-in |
| **Teleport Machine & Workload Identity** | SPIFFE-compatible SVIDs from a Teleport cluster | Commercial (feature-gated; [feature matrix](https://goteleport.com/docs/feature-matrix/)) | Attractive only if Teleport were adopted platform-wide anyway |

There is no serious *open-source, self-hosted, full-scope* alternative to SPIRE for the SPIFFE role; the real alternatives are "don't need it yet" (SA tokens), "smaller hammer" (csi-driver-spiffe), or "buy it" (Defakto).

## 9. Licensing

All core components are permissive — fully compliant with the platform licensing policy: SPIRE, spiffe-csi, spire-controller-manager, helm-charts-hardened, go-spiffe: **Apache-2.0** (verified on repos); no open-core split within the SPIFFE project. The only licensing friction found anywhere in the integration story is on the *consumer* side: **LiteLLM JWT auth is enterprise-gated** (§6.4).

## 10. Resource footprint

- **Lab (2-node Talos-in-Docker on a MacBook): fits comfortably.** Single spire-server (SQLite or the existing Postgres), 2 agent pods, CSI DaemonSet, OIDC provider — order of 3–500 MB RAM and negligible CPU total at this scale. *Inferred from component counts and upstream requests; not load-tested — validate.* No LoadBalancer needed (everything is in-cluster sockets/gRPC; OIDC endpoint can be port-forwarded or cluster-internal). arm64 images published (verified for spire-server/agent on ghcr.io).
- **DC:** 2–3 server replicas sharing HA Postgres; per the [sizing guide](https://spiffe.io/docs/latest/planning/scaling_spire/), ~1,000 workloads/100 nodes ≈ 16 cores/8 GB across server units — i.e., this platform will be bottlenecked by *organizational* adoption long before SPIRE resources matter. Datastore latency is the known bottleneck; co-locate.

---

## 11. "When is the right time?" — the decision framework

The passport-office question is never "are passports good?" — it's "does anyone need to cross a border yet?" **Do not deploy while all of the following hold:** one cluster; agents reachable only in-cluster with Cilium default-deny netpols providing L3/L4 segmentation; SA tokens + Keycloak tokens covering all authN; no auditor demanding mTLS-with-workload-identity; no non-K8s workloads. That is exactly the lab today.

Introduce SPIRE when the **first** of these triggers fires:

| # | Trigger | Why it's the line | Platform phase where it plausibly fires |
|---|---|---|---|
| T1 | **Agents/services must call across clusters or trust boundaries** (lab↔DC, DC↔cloud, agent→partner API needing workload proof) | SA tokens stop at the cluster wall; SPIFFE federation is the purpose-built answer | DC rollout, if multi-cluster |
| T2 | **mTLS with per-workload identity becomes a stated requirement** (auditors, security review, zero-trust mandate) — *and* the Cilium-ztunnel path is rejected or insufficient | SA tokens can't do mTLS; SPIRE + agentgateway v1.5 SPIFFE support is the natural implementation | DC, internal-teams onboarding |
| T3 | **Non-Kubernetes workloads join** (VM/bare-metal services, external CI runners needing platform identity) | The only SA-token-free population; SPIRE attests VMs natively | DC (bare-metal components) |
| T4 | **External/multi-org tenancy** | Per-tenant trust domains + federation is the credible isolation story; also when per-agent-instance identity debates (§6.2) become real | Possible external tenancy phase |
| T5 | **Secret-zero elimination program** (OpenBao adopted and static bootstrap tokens declared unacceptable; or LiteLLM Enterprise unlocks JWT auth) | SVID→OpenBao / JWT-SVID→LiteLLM replaces the last standing shared secrets | DC hardening |

**Standing decision rule:** SA tokens + Keycloak until a trigger fires; **cert-manager csi-driver-spiffe if T2 fires alone** and stays single-cluster; **full SPIRE when T1, T3, or T4 fires**, or T2+T5 together.

**Cheap prep to do now** (keeps every door open at ~zero cost): pick and record trust-domain names *now* (e.g. `lab.agents.<org>` / `dc.agents.<org>`; renaming a trust domain later means reissuing everything); keep one-SA-per-agent discipline (already the norm here — it maps 1:1 onto SPIFFE ID templates); prefer gateway/SDK auth abstractions that can swap bearer-token for mTLS later.

## 12. Recommendation for this platform

1. **Now (lab):** Don't deploy. Proceed with Keycloak as planned. Do the §11 prep (trust-domain naming decision recorded in the repo; SA hygiene). Explicitly drop any assumption that Cilium provides SPIRE-based mTLS — it's deprecated upstream (§4.5).
2. **Optional lab spike (1–2 days, education not production):** helm-charts-hardened 0.30.1 with SQLite + one ClusterSPIFFEID + agentgateway 1.5 SPIFFE config, to validate §4.3's CSI behavior on Talos and the agent→gateway mTLS path before anyone needs it under pressure. Worth doing once the Keycloak and agentgateway pillars are stable, not before.
3. **DC:** Re-evaluate against the trigger table at DC design time. If any of T1–T4 is in the DC requirements, deploy SPIRE *from day one there* (HA servers + Postgres + controller-manager + OIDC provider, GitOps-managed), because retrofitting identity is far harder than including it.

## 13. Open questions (need hands-on validation)

1. SPIFFE CSI driver behavior on **Talos** specifically (hostPath for the driver DaemonSet under Talos's security defaults; pod-termination behavior during Talos upgrades).
2. Keycloak accepting **JWT-SVIDs as client assertions** (token exchange config, §6.1) — pattern is standard, exact configuration unproven.
3. OpenBao parity with Vault's cert/JWT auth for SVIDs (§6.6).
4. agentgateway v1.5.0 SPIFFE support in practice — release-note-verified only; no docs/tutorial existed to review as of 2026-08-29.
5. Istio-ambient-with-SPIRE status, only if a mesh evaluation happens (undocumented upstream as of Istio 1.30.4).
6. Exact SPIRE Prometheus metric names/cardinality for Alloy scraping (§6.5).
