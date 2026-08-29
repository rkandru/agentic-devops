# Keycloak as the Platform Identity Provider — Evaluation Report

**Date:** 2026-08-29 · **Evaluated version:** Keycloak 26.7.2 (released 2026-08-19)
**Scope:** OIDC issuer for the agent platform — SSO for internal teams, service identities for agents, token flows through the gateway layer (agentgateway), integration with Grafana, ArgoCD, kagent, LiteLLM, and the Kubernetes API on Talos.

---

## 1. Executive summary

**Verdict: adopt Keycloak. It is the only permissively-licensed candidate whose OAuth 2.0 Token Exchange (RFC 8693) support is GA, and agentgateway explicitly ships open-source backend-auth support for exactly the "user token → gateway exchanges → downstream-scoped token" flow against Keycloak.** The prior report's assumption that agentgateway would execute token exchange against Keycloak is now **verified on both sides**: Keycloak's Standard Token Exchange has been [officially supported since 26.2](https://www.keycloak.org/2025/05/standard-token-exchange-kc-26-2) (May 2025), and agentgateway [open-sourced RFC 8693 token exchange, RFC 7523 jwt-assertion, and Entra OBO backend auth in July 2026](https://agentgateway.dev/blog/2026-07-12-agentgateway-token-exchange-jwt-assertion-entra-obo/), with Keycloak named as a tested IdP.

The honest costs, quantified in this report:

- **The upgrade treadmill is the real operational price, not RAM.** Keycloak ships 4 minor releases/year and [only the latest minor gets security fixes](https://endoflife.date/keycloak) (26.6 went EOL 2026-07-09, three months after release). A critical CVSS 9.1 account-takeover CVE landed this month (CVE-2026-18963, patched next day in 26.7.2). You must be able to upgrade Keycloak quarterly, forever, or pay Red Hat for the LTS build.
- **Memory is moderate, not monstrous.** Official sizing: [1250 MB per pod baseline](https://www.keycloak.org/high-availability/multi-cluster/concepts-memory-and-cpu-sizing) including 10k cached sessions. For a small internal-team deployment, 2×(0.5 vCPU, 1.25–1.5 GiB) pods plus a shared Postgres is genuinely enough — the "Keycloak is heavy" reputation dates from the WildFly era and external-Infinispan HA designs, both gone (sessions are DB-persisted by default since 26.0; 26.7's multi-cluster v2 removes external Infinispan even for multi-cluster).
- **Key constraint to design around:** Standard Token Exchange is **same-realm only and has no actor_token** ([docs](https://www.keycloak.org/securing-apps/token-exchange)). This dictates a **single-realm** design for the platform — which is the right call for one org anyway.
- **LiteLLM's JWT auth is Enterprise-gated** ([confirmed](https://docs.litellm.ai/docs/proxy/token_auth)), so Keycloak tokens cannot replace LiteLLM virtual keys in OSS. Keep virtual keys as the LLM-access credential; Keycloak governs humans and the gateway tier.

Alternatives don't beat it for this platform: Zitadel moved to **AGPL 3.0** (policy friction), Ory Hydra's RFC 8693 claim was **retracted by its own maintainers**, Authentik and Authelia have no standard token exchange, and Dex is a federator, not a user-managing IdP (though it supports token exchange and is a fine fallback if you want something radically lighter and are willing to give up the gateway exchange flow and user management).

---

## 2. Architecture overview

Keycloak (current: **26.7.2**, Quarkus distribution) is a standalone OIDC/OAuth2/SAML identity provider:

- **Server**: single Java/Quarkus process serving the admin console, account console, login UI, and all OIDC endpoints (`/realms/{realm}/protocol/openid-connect/...`). Stateless apart from caches; all durable state in an external RDBMS.
- **Database**: required. [PostgreSQL 14.x–18.x supported, 17.x tested](https://www.keycloak.org/server/db) — the lab's existing **Postgres 17.5 can be shared** (dedicated database or schema; `db-schema` option exists). Aurora PostgreSQL supported for DC/cloud.
- **Sessions**: since **26.0**, [user sessions are persisted in the database by default](https://www.keycloak.org/2024/12/storing-sessions-in-kc26) ("persistent user sessions"). Sessions survive pod restarts and upgrades. Embedded Infinispan remains only as a local/replicated *cache*.
- **Clustering**: embedded Infinispan over JGroups; since **26.1** the [default discovery is JDBC-PING via the shared database](https://www.keycloak.org/2025/01/keycloak-2610-released) (no multicast, no headless-service gymnastics; the Operator uses the `kubernetes` stack). **External Infinispan is only ever needed for multi-site**, and [26.7's "multi-cluster v2" removes even that](https://www.keycloak.org/2026/07/keycloak-2670-released), using embedded caches with DB-backed synchronization.
- **Extension model**: Java SPIs (custom authenticators, mappers, event listeners) loaded from a `providers/` dir — relevant later if custom claims logic is needed.

### Token-flow architecture for this platform (the part that matters)

```
human ──OIDC login──> Keycloak realm "platform"
  │ access_token (aud: agentgateway client)
  ▼
agentgateway ──RFC 8693 exchange (its own client creds + subject_token)──> Keycloak
  │ new access_token (aud/scope: downstream service, e.g. kagent API, MCP tool)
  ▼
downstream service validates the narrowed token via Keycloak JWKS
```

Constraints of Keycloak's Standard Token Exchange (V2), verified from the [current securing-apps docs](https://www.keycloak.org/securing-apps/token-exchange):

- Grant `urn:ietf:params:oauth:grant-type:token-exchange`; **internal-internal, same realm only**. Cross-realm/external → use identity brokering, or the preview identity-chaining features (below).
- The exchanging client must be **confidential** and must appear in the subject token's **`aud`** claim (so the gateway's client must be an audience of user tokens — configure an audience mapper).
- `requested_token_type`: access_token (default), id_token, refresh_token (opt-in per client).
- **No `actor_token`** — the exchange re-scopes the *subject's* token; there is no GA delegation ("service X acting for user Y" composite) semantics. A "Token Exchange Delegation" feature is **experimental in 26.7** using `may_act` claims.
- Legacy Token Exchange V1 (the decade-long preview feature) is deprecated; don't build on it.

Adjacent features on the roadmap toward cross-domain agent identity, all pinned:

- **26.5** (Jan 2026): [JWT Authorization Grant (RFC 7523) + Identity Chaining](https://www.keycloak.org/2026/01/jwt-authorization-grant) — accept signed JWT assertions from *external* issuers, chain identity across trust domains. **Preview.**
- **26.7** (Jul 2026): [Identity Assertion JWT Authorization Grant (ID-JAG / "Cross App Access") — experimental](https://www.keycloak.org/2026/07/keycloak-2670-released); also SCIM API (preview), Shared Signals Framework transmitter, AuthZEN (experimental), Identity Brokering API v2. agentgateway has a matching [Cross App Access backend-auth doc](https://agentgateway.dev/docs/kubernetes/main/security/backend-authn-cross-app-access/).

---

## 3. Enterprise-readiness assessment

- **Governance**: [CNCF incubating since April 2023](https://www.cncf.io/blog/2023/04/11/keycloak-joins-cncf-as-an-incubating-project/) (still incubating as of Aug 2026); Red Hat is the primary sponsor and productizes it as "Red Hat build of Keycloak". Completed a CNCF-funded fuzzing audit (Ada Logics). This is one of the most widely deployed OSS IdPs in existence; production track record is not in question.
- **Release cadence / LTS**: [4 minor releases/year, a major every 2–3 years; only the newest minor receives fixes](https://endoflife.date/keycloak). Recent EOLs: 26.4 → 2026-01-06, 26.5 → 2026-04-08, 26.6 → 2026-07-09. **There is no free LTS.** Red Hat build of Keycloak is the paid LTS route. Plan for a quarterly upgrade cycle as a standing operational task.
- **CVE track record**: mature process, but 2026 has been busy. [26.7.2 (2026-08-19) fixed 8 CVEs](https://www.keycloak.org/2026/08/keycloak-2672-released), including [CVE-2026-18963](https://www.wiz.io/vulnerability-database/cve/cve-2026-18963) — **CVSS 9.1 unauthenticated account takeover via the reset-credentials flow** (disclosed 2026-08-18; upstream fix released **next day**; Red Hat shipped four errata same-day). Read that two ways: the response machinery is excellent, and an IdP is a maximum-value target — patch speed on your side is what actually matters.
- **Config-as-code maturity** (needed for the GitOps mandate):
  - [keycloak/terraform-provider-keycloak](https://github.com/keycloak/terraform-provider-keycloak) — **officially adopted into the Keycloak org** ([Dec 2024](https://www.keycloak.org/2024/12/terraform-provider-adoption), succeeding mrparkers); v5.9.0 (2026-07-31); supports the latest three Keycloak minors.
  - [adorsys/keycloak-config-cli](https://github.com/adorsys/keycloak-config-cli) — actively maintained (releases through March 2026); YAML realm config applied idempotently via the Admin API; runs cleanly as an ArgoCD-synced Job.

---

## 4. Limitations & blockers

### Scaling

- **MINOR — throughput is a non-issue at this size.** Official numbers: [1 vCPU per 15 password logins/sec, per 120 client-credential grants/sec, per 120 token refreshes/sec](https://www.keycloak.org/high-availability/multi-cluster/concepts-memory-and-cpu-sizing). Internal teams at one org will not approach this; a 2-pod deployment has an order of magnitude of headroom.
- **MINOR — DB write pressure from persistent sessions.** Sizing guide: ~1400 write IOPS and 0.35–0.7 vCPU per 100 login/logout/refresh per second — scaled to this org's load, negligible against Postgres 17.5, but Keycloak session tables now live in the shared DB; give it its own database and monitor it.
- **MINOR — CPU throttling sensitivity.** The sizing doc warns performance "dropped significantly when its Pods were throttled"; set CPU *limits* well above requests (they recommend ~150% headroom for spikes/failover).

### Authentication / authorization

- **MAJOR — token exchange is same-realm, subject-only.** No `actor_token` (delegation) in GA; exchange narrows/re-scopes a user token but cannot express "agent A acting for user U" as a first-class composite claim in a supported way. Compensating control: the RFC 8693 `azp`/`aud`/`scope` of the exchanged token still identifies the exchanging client (the gateway), which is auditable; true delegation semantics are experimental (Token Exchange Delegation, 26.7) and previewed via identity chaining (26.5). Do not build load-bearing flows on preview features.
- **MAJOR — LiteLLM JWT auth is Enterprise-gated.** [Confirmed from LiteLLM docs](https://docs.litellm.ai/docs/proxy/token_auth): JWT-based auth (and [JWT→virtual-key mapping](https://docs.litellm.ai/docs/proxy/jwt_key_mapping), and OAuth2 auth) are Enterprise features. Compensating control: keep LiteLLM virtual keys as the LLM credential (already deployed, already gives budgets/rate limits); Keycloak does not extend to the model-gateway hop in OSS. This is a LiteLLM limitation, not a Keycloak one, but it bounds the "one token everywhere" ambition.
- **MINOR — public clients cannot exchange tokens** (confidential only). Fine here: the exchanging party is agentgateway, a server-side confidential client.
- **MINOR — quarterly forced upgrades of the security-critical component** (see §3). Needs a standing process, not a workaround.

### Multi-tenancy / BYOA

- **MAJOR (as a design constraint, easily satisfied) — realm-per-team would break the gateway exchange flow**, because Standard Token Exchange is internal-internal within one realm. Therefore: **one realm for the org**, teams as groups. This is also the community-consensus default — realm-per-tenant is reserved for hard isolation needs and gets painful beyond ~5–20 realms ([realms vs Organizations analysis, Keycloak 26](https://www.intension.de/en/infoblog/client-separation-starting-with-keycloak-26-realms-or-organizations-as-an-architectural-choice/)).
- **MINOR — future external multi-tenancy has a native path.** The [Organizations feature](https://skycloak.io/blog/multitenancy-in-keycloak-using-the-organizations-feature/) (preview KC 25, GA since KC 26) models tenants inside one realm with per-org IdPs, email-domain routing, membership/invitations, and org claims — but no per-org clients/roles/themes. Choosing one realm today does **not** block later SaaS tenancy.
- **MINOR — BYOA service identities are a solved pattern**: one confidential client per agent with the client-credentials grant ("service account"), giving each agent a `client_id`, rotatable secret, scoped audience, and group/role claims — enforceable at agentgateway. SPIFFE/SPIRE later can replace client secrets with workload-attested identities; Keycloak doesn't conflict with that (and 26.5+ identity chaining is explicitly aimed at bridging such trust domains).

### Deployment/packaging (cross-cutting)

- **MINOR — no official Helm chart, and the Bitnami chart is dead.** Bitnami's free catalog ended 2025-08-28 ([bitnami/charts#35164](https://github.com/bitnami/charts/issues/35164)); Keycloak is explicitly **not** in the free "secure images" set, and [keycloak/keycloak#42143](https://github.com/keycloak/keycloak/issues/42143) (hosting a successor chart) remains an open discussion with no decision. Use the official **Keycloak Operator** or the community **[codecentric keycloakx](https://github.com/codecentric/helm-charts/tree/master/charts/keycloakx)** chart (actively maintained; chart 7.2.0 tracking KC 26.6.2 at last check).
- **MINOR — the Operator's `KeycloakRealmImport` CR is create-only** (no updates, [weak on day-2 drift](https://github.com/keycloak/keycloak/issues/24526); the separate [keycloak-realm-operator](https://github.com/keycloak/keycloak-realm-operator) is a self-described temporary workaround whose CR updates are ignored — avoid). Compensating control: manage realm *content* with keycloak-config-cli or the official Terraform provider; use the Operator only for the server lifecycle.

**No BLOCKERs identified** for the intended use (internal teams, single org, gateway-mediated token exchange).

---

## 5. Integration with this stack

| Pillar | Status | Detail |
|---|---|---|
| **agentgateway** | **Verified (docs)** | JWT/OIDC inbound auth with Keycloak as trusted issuer; [open-source `backendAuth.oauthTokenExchange` (RFC 8693) and RFC 7523 jwt-assertion](https://agentgateway.dev/blog/2026-07-12-agentgateway-token-exchange-jwt-assertion-entra-obo/), Keycloak named and shown in examples (including a cross-realm RFC 7523 example). Some OBO/extauth patterns are Solo **Enterprise** ([auth-patterns matrix](https://github.com/rvennam/agentgateway-auth-patterns)) — the raw token-exchange backend auth is OSS. Cross-check with the agentgateway report for version pinning. |
| **Grafana** | **Verified (docs), with a caveat** | [Generic OAuth works in OSS](https://grafana.com/docs/grafana/latest/setup-grafana/configure-security/configure-authentication/keycloak/): role mapping via `role_attribute_path` JMESPath over Keycloak roles; groups need a Group Membership mapper. **Team Sync is Enterprise/Cloud-only.** Caveat: today observability is **Grafana Cloud** — its SSO is configured org-side in Grafana Cloud and requires Keycloak to be reachable from Grafana's cloud, which the lab (port-forward only, default-deny egress) cannot offer. Keycloak-for-Grafana is realistically a DC/self-hosted-LGTM item. |
| **ArgoCD** | **Verified (docs)** | [Native OIDC against Keycloak](https://argo-cd.readthedocs.io/en/stable/operator-manual/user-management/keycloak/) (no Dex needed): confidential client or PKCE (PKCE enables `argocd login --sso` CLI), `groups` client scope with Group Membership mapper, groups→roles in `argocd-rbac-cm` (`g, ArgoCDAdmins, role:admin`). Keycloak ≥17 issuer URLs have no `/auth` prefix. |
| **Kubernetes API (Talos)** | **Verified (feature), needs hands-on validation (Talos wiring)** | [Structured Authentication Configuration went **GA in K8s 1.34**](https://github.com/kubernetes/enhancements/issues/3331) — available in the lab's K8s 1.36. `AuthenticationConfiguration` supports multiple JWT authenticators + CEL claim mapping (groups claim → K8s groups → RBAC). On Talos, wire via `cluster.apiServer` machine-config patch (`--authentication-config` + mounting the config file); community guides exist for [Talos OIDC](https://oneuptime.com/blog/post/2026-03-03-set-up-oidc-authentication-on-talos-linux/view) but the exact Talos v1.13.5 patch needs lab validation. Client side: kubelogin (`kubectl oidc-login`). |
| **kagent** | **Split: OSS = generic, Enterprise = first-class** | OSS kagent auths its UI via an **oauth2-proxy subchart** (docs name Cognito/Okta/Dex; Keycloak works as a generic OIDC provider for oauth2-proxy — *inferred, not explicitly documented for OSS*). [Solo Enterprise for kagent has a dedicated Keycloak guide](https://docs.solo.io/kagent/latest/security/idp/keycloak/) (backend+frontend clients, PKCE, `kagent-admin/reader/writer` groups mapped via CEL). User-level RBAC in OSS kagent is still in-progress ([kagent#1270](https://github.com/kagent-dev/kagent/issues/1270)). |
| **LiteLLM** | **Verified: Enterprise-gated** | [JWT auth](https://docs.litellm.ai/docs/proxy/token_auth), JWT→virtual-key mapping, OAuth2, and admin-UI SSO are all LiteLLM Enterprise. OSS integration is: none at the request path — agents keep LiteLLM virtual keys. Keycloak still governs *who gets issued* a virtual key (process-level, not protocol-level). |
| **Postgres 17.5 (deployed)** | **Verified** | [PostgreSQL 17.x is a supported/tested Keycloak database](https://www.keycloak.org/server/db). Use a dedicated database in the shared instance. Sessions now persist here — include it in backup scope. |
| **SPIFFE/SPIRE (future)** | Compatible direction | Keycloak 26.5+ identity chaining / RFC 7523 acceptance of external issuers is the standards-track bridge; nothing chosen here forecloses SPIRE for workload identity later. |

---

## 6. Open-source alternatives

Compared on: RFC 8693 token exchange, operational weight, k8s-nativeness, license, multi-team fit.

| | Token exchange (RFC 8693) | Ops weight | K8s story | License | Multi-team fit |
|---|---|---|---|---|---|
| **Keycloak 26.7** | **GA since 26.2** (same-realm, no actor token) | Moderate (Java, ~1.25 GiB/pod, quarterly upgrades) | Official Operator + community chart | **Apache 2.0** | Realm + groups + Organizations (GA) |
| **Zitadel v3+** | Yes, incl. impersonation — [introduced as beta behind a feature flag in v2.49+](https://zitadel.com/docs/guides/integrate/token-exchange) | Light (Go + Postgres) | Helm chart, k8s-friendly | **AGPL 3.0** [since v3, 2025-03-31](https://zitadel.com/blog/apache-to-agpl) (was Apache 2.0) | Orgs/projects model, good |
| **Ory (Hydra+Kratos+Keto)** | **Claimed then retracted** — [maintainers admitted release notes were wrong; not fully supported](https://github.com/ory/hydra/discussions/3359) | High DIY: 3–4 services + your own UI glue | Charts exist; assembly required | Apache 2.0 | Build-it-yourself |
| **Authentik** | No standard RFC 8693 (not documented as supported) | Light-moderate (Python/Django) | Helm chart | [MIT core + paid EE directory](https://github.com/goauthentik/authentik/discussions/18682) | Good SSO UX; weaker standards depth |
| **Dex** | **Yes** — [exchanges upstream-IdP tokens for Dex tokens](https://dexidp.io/docs/guides/token-exchange/) | Very light (stateless Go) | CNCF sandbox, k8s-native | Apache 2.0 | **Not an IdP** — no user store, no admin UI; federates to a real IdP |
| **Authelia** | No | Very light | Helm chart | Apache 2.0 | OIDC provider is [OpenID-certified but officially still beta](https://www.authelia.com/roadmap/active/openid-connect/), off by default; homelab-tier |

Honest read:

- **Zitadel is the only serious rival on features** — modern, lighter to run, real token exchange. It loses on **license**: AGPL 3.0 requires explicit justification under the repo's licensing policy, and this is the org's identity core, the worst place to take on AGPL review burden or a future commercial-license dependency. If the policy ever relaxes, re-evaluate Zitadel first.
- **Ory** is disqualified for this use case by the token-exchange retraction plus the integration surface (Hydra issues tokens but delegates login/consent to code you write + Kratos). It's a toolkit for building an identity product, not a drop-in org IdP.
- **Dex is the lean fallback**, not a competitor: if the platform decided against running a full IdP, Dex federating to Google Workspace/GitHub could give ArgoCD/Grafana/kubectl SSO at ~50 MiB of RAM — but you'd lose local users/groups admin, service-account clients with budgetable identities, and the Keycloak-side exchange semantics agentgateway documents. Not recommended as the primary, sensible as glue.
- **Authentik/Authelia**: fine SSO portals; neither has the token-exchange capability this architecture is built around.

---

## 7. Licensing

- **Keycloak**: Apache 2.0. No open core, no feature gates — everything in this report is in the OSS distribution. (Red Hat build of Keycloak is a support/LTS product, not a feature unlock.) **Fully compliant with the repo licensing policy.**
- **Zitadel**: AGPL 3.0 from v3 (commercial license available) — requires explicit justification per policy.
- **Ory**: Apache 2.0 (OSS components); Ory Network is the hosted product.
- **Authentik**: MIT core; `enterprise/` directory under a separate paid EE license (RADIUS, support SLAs, some compliance features).
- **Dex**: Apache 2.0 (CNCF).
- **Authelia**: Apache 2.0.
- Adjacent gates that affect the *integration*, not Keycloak: **LiteLLM JWT/OAuth auth = Enterprise**; **Grafana Team Sync = Enterprise/Cloud**; **kagent's polished Keycloak flow = Solo Enterprise** (OSS uses oauth2-proxy); some agentgateway extauth/OBO patterns = Solo Enterprise (core RFC 8693 backend auth is OSS).

---

## 8. Resource footprint

**Lab (Talos-in-Docker on Apple Silicon, 2 nodes):** feasible.

- Multi-arch images (linux/arm64) have shipped since Keycloak 17.0.1 ([keycloak#8825](https://github.com/keycloak/keycloak/issues/8825), closed at milestone 17.0.1) — runs natively on Apple Silicon.
- 1 replica, request ~0.5 vCPU / 1.25 GiB (official base: [1250 MB/pod including 10k cached sessions](https://www.keycloak.org/high-availability/multi-cluster/concepts-memory-and-cpu-sizing); with a handful of users you can likely trim toward ~1 GiB via heap options — *unverified below the official number, validate in lab*). Reuse Postgres 17.5. No ingress needed: port-forward the HTTP port; set `hostname` config to the forwarded URL so issuer URLs are stable.
- Startup is the CPU-hungry moment; don't set a tight CPU limit or liveness will flap.

**DC (multi-team production):** modest.

- 2–3 replicas × (request 0.5–1 vCPU / 1.25–1.5 GiB, limit 2 vCPU / 1.7 GiB), PodDisruptionBudget, JDBC-PING clustering (automatic), persistent sessions in Postgres (HA Postgres + backups are the real availability dependency — Keycloak pods are disposable). For perspective, the official worked example serving **45 logins/sec + 720 grants+refreshes/sec** is 3 pods × 3 vCPU — an internal org is far below that; 2×1 vCPU is comfortable.
- DB: ~a few GB storage at this user count; watch write IOPS from session persistence.
- No external Infinispan at any point in this plan (single-site; and 26.7 multi-cluster v2 drops it even for two-cluster DR).

---

## 9. Recommendations

**Lab now:**

1. Deploy Keycloak **26.7.2** via the **official Keycloak Operator** (it gained kustomize install in 26.7, fits ArgoCD app-of-apps; alternatively the codecentric `keycloakx` chart if Operator+ArgoCD CRD-health friction appears). Point it at a new `keycloak` database in Postgres 17.5. **Never the Bitnami chart** (frozen since 2025-08-28).
2. **Single realm** (`platform`). Teams = groups (`/team-a` …); humans via SSO; one confidential client per agent (client-credentials service accounts); clients for ArgoCD (PKCE for CLI), kagent-ui (via oauth2-proxy), and agentgateway.
3. Manage realm content as code from day one: Operator CR for the server only; **keycloak-config-cli** Job (or the official Terraform provider v5.9+) for realms/clients/mappers, synced by ArgoCD. Do not rely on `KeycloakRealmImport` for day-2 changes (create-only).
4. Prove the load-bearing flow end-to-end: user token (aud: agentgateway) → agentgateway `backendAuth.oauthTokenExchange` → Keycloak Standard Token Exchange → narrowed token → downstream (e.g., kagent API). This is the single most valuable lab experiment; both sides claim support, nobody has proven it in *this* stack.
5. Wire **kubectl OIDC** via K8s 1.36 structured authentication config on Talos (machine-config patch) + kubelogin; map Keycloak groups → K8s RBAC.
6. Add ArgoCD OIDC login against the realm.

**Defer to DC:**

- Grafana OIDC (blocked in lab by Grafana Cloud + no ingress; revisit with self-hosted LGTM per the observability report).
- 2–3 replica HA, PDBs, real TLS/hostname via ingress.
- Organizations feature — only if/when external tenancy appears.
- SPIFFE/SPIRE bridging via identity chaining — wait for those features to leave preview (track 26.8+ release notes).

**Standing prerequisites:**

- A **quarterly Keycloak upgrade routine** (renovate the image tag, staged in lab first). Budget for it; skipping it is how IdPs get owned (see CVE-2026-18963).
- Keycloak's database in backup/restore scope (sessions + realm config live there).

---

## 10. Open questions (need hands-on validation)

1. **The exchange flow's fine print**: does agentgateway's OSS `oauthTokenExchange` against Keycloak 26.7 preserve the claims downstream services need (groups, azp), and does the audience-mapper setup (gateway client in user-token `aud`) work as documented? Which exact agentgateway release carries the feature (blog says "upcoming release" as of 2026-07-12)?
2. **Talos v1.13.5 wiring** for `--authentication-config` (mounting the AuthenticationConfiguration file into kube-apiserver via machine config) — feature is GA in K8s, the Talos patch shape is unverified here.
3. **Real lab memory floor**: can 26.7 run acceptably at ~768 MiB–1 GiB with <100 sessions? Official baseline says 1250 MB; small-deployment tuning is undocumented.
4. **oauth2-proxy + OSS kagent with Keycloak** specifically (docs name Cognito/Okta/Dex; Keycloak-as-generic-OIDC is inferred).
5. **Operator vs keycloakx under ArgoCD**: CRD health checks, sync-wave ordering (the realm-import Job races the server CR per [keycloak#24526](https://github.com/keycloak/keycloak/issues/24526)), and upgrade UX — pick after trying both in lab.
6. **Grafana Cloud SSO** against a lab Keycloak is assumed infeasible (no inbound reachability) — confirm, or park until self-hosted Grafana.
