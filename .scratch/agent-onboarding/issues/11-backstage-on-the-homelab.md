# 11: Backstage deployed and hardened on the homelab

**What to build:** Backstage running on the homelab with the hardening and shape the company instance will get, before any templates. See the spec's Backstage section.
- **Image:** pinned release and plugins (Renovate), multi-arch, on GHCR by digest, Trivy-scanned, with an SBOM.
- **Deployment:**
  - Argo-managed
  - 2 replicas, a PodDisruptionBudget
  - non-root, read-only root filesystem, all capabilities dropped, `RuntimeDefault` seccomp, no ServiceAccount token
- **Database:** its own Postgres database and user.
- **Secrets:** all from OpenBao through ESO.
- **Network:** Cilium default-deny, with ingress only through the platform Gateway over TLS, and egress only to Keycloak, `api.github.com`, Postgres and the Argo CD API.
- **Login and permissions:**
  - Keycloak OIDC, with guest auth off and unknown users refused
  - users and groups ingested from Keycloak
  - the permission framework enabled
- **GitHub:** a `backstage-agents` GitHub App with contents read and actions write on `agentic-devops` only.
- **Argo CD:** the plugin through a read-only Argo CD account limited to the `agents` AppProject.
- **Audit:** audit and scaffolder logs to Loki.

**Blocked by:** 06

**Status:** not started

- [ ] A Keycloak user signs in. A user not in the catalog, and an anonymous visitor, cannot
- [ ] The pod runs with the security context above, and `kubectl auth can-i --list` for it shows nothing
- [ ] From the pod, every destination other than the four allowed ones is blocked (tested)
- [ ] Backstage's GitHub App cannot push to or open a PR on any repo (tested by trying)
- [ ] Killing one replica causes no downtime
- [ ] Trivy reports no critical vulnerabilities in the deployed image, or each is triaged in an exceptions file
- [ ] A runbook says what changes at the company (SSO provider, hostname, managed Postgres, Vault)
