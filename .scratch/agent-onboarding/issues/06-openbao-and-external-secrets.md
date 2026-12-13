# 06: OpenBao and External Secrets Operator on the homelab

**What to build:** The secret store everything else draws from, matching Vault at the company:
- OpenBao, Argo-managed:
  - HA Raft with 3 replicas where the nodes allow, otherwise 1 with snapshots to S3
  - TLS on
  - audit log to Loki
  - auto-unseal documented, or a manual unseal runbook
- External Secrets Operator, plus a `ClusterSecretStore` named the same as the one the company's Vault will use, authenticating with the Kubernetes auth method (no static token)
- Paths:
  - `platform/` for DevOps-owned secrets: Backstage, Catalog MCP credentials, GitHub Apps
  - `agents/<team>/` for team keys, with one OpenBao policy per team
- Moving the existing script-made Secrets (`scripts/factory-secrets.sh`) is out of scope. New onboarding secrets start here.

**Blocked by:** None (can start immediately)

**Status:** not started

- [ ] An `ExternalSecret` in `kagent` materialises a Secret from `platform/` and from `agents/<team>/`
- [ ] A team's OpenBao identity can write and read only `agents/<team>/*`
- [ ] The ESO identity can read but never write
- [ ] Sealing or restarting OpenBao is recovered by following the runbook
- [ ] A runbook says what changes at the company (Vault address and auth only)
