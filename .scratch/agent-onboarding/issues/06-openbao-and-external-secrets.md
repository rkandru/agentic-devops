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

**Status:** done

- [x] An `ExternalSecret` in `kagent` materialises a Secret from `platform/` and from `agents/<team>/`
- [x] A team's OpenBao identity can write and read only `agents/<team>/*`
- [x] The ESO identity can read but never write
- [x] Sealing or restarting OpenBao is recovered by following the runbook
- [x] A runbook says what changes at the company (Vault address and auth only)

## Built

- **OpenBao 2.7.3** (chart `openbao/openbao` 0.30.8), Argo Application `openbao` (talos-homelab `apps/openbao.yaml`, values and Cilium policy from `deploy/openbao/` on `feat/agent-onboarding`). One replica, integrated Raft (HA mode, so 3 replicas is `server.ha.replicas: 3` plus `raft join`), Shamir 5/3, TLS on from a private CA (`scripts/openbao-tls.sh`; no cert-manager on the cluster), restricted Pod Security, read-only root filesystem. The `file` audit device is declared in the server config and writes JSON to stdout (tokens and values HMAC'd).
- **External Secrets Operator 2.15.0**, Argo Application `external-secrets` (`apps/external-secrets.yaml`, `deploy/external-secrets/`). `ClusterSecretStore/platform-secrets` (`external-secrets.io/v1`) → `https://openbao.openbao.svc:8200`, KV v2 mount `secret`, Kubernetes auth (role `external-secrets`, ServiceAccount token with audience `openbao`, no static token), usable only from namespace `kagent`.
- **Policies** (`deploy/openbao/policies/`): `platform-read` (ESO: read `secret/data/platform/*` and `secret/data/agents/*`, nothing else), `team-<team>` from `catalog/teams.yaml` (`agents/<team>/*` only; `platform` and `demo` today), `snapshot`. Team login: userpass `<team>-dev`.
- **Cilium default-deny** in both namespaces: OpenBao takes 8200 only from the ESO controller and from the node (port-forward), egress only kube-apiserver + DNS; each ESO Deployment has its own policy (controller → apiserver, OpenBao, DNS; webhook ← apiserver). All four endpoints show policy enforcement on both directions; a pod in `default` times out reaching OpenBao.
- **Scripts** (secrets only ever on `kubectl exec` stdin, never arguments or output): `openbao-tls.sh`, `openbao-init.sh` (writes `~/.secrets/openbao-init.json`, 600), `openbao-unseal.sh`, `openbao-configure.sh` (idempotent; mints a 15-minute child of the root token and revokes it), `openbao-kv-put.sh` (DevOps writes `platform/...` from a 600 file), `openbao-snapshot.sh` (save/restore), `openbao-smoke-test.sh` (the acceptance criteria with dummy values). Shared code in `scripts/lib/openbao.sh`.
- **Runbook** `docs/runbooks/openbao.md`: first install, unseal after a restart, snapshot and restore (incl. rebuilding on a new cluster), writing secrets, TLS renewal, audit log, what changes at the company.
- **Verified live (2026-12-13):** smoke test passed twice (before and after a restart and a restore): ExternalSecrets in `kagent` materialised Secrets from `platform/smoke-test` and `agents/demo/smoke-test`; `demo-dev` got 403 on `agents/platform/*` and `platform/*`; the ESO identity got 403 on write and delete; a rotated value reached the Secret in 10–11 s (refreshInterval 10s). An ExternalSecret in `demo` was refused (`denied by spec.condition`). `kubectl delete pod openbao-0` → sealed, store not-Ready → `openbao-unseal.sh` → store Valid. Snapshot → write marker → restore → marker gone. Test ExternalSecrets and dummy KV entries removed afterwards.

## Known gaps

- **Not HA.** 1 replica vs the company Vault's 3+: an OpenBao restart is an outage for new/rotated secrets until a human unseals (existing Secrets stay). Needs a third node (or the control plane untainted) and ~100 MiB per extra replica.
- **Manual unseal after every OpenBao restart, including every cluster restart.** No auto-unseal: the only key store on the homelab would be a Kubernetes Secret beside the data. The company uses KMS/HSM auto-unseal.
- **Snapshots are local files, not S3.** `scripts/openbao-snapshot.sh save` → `~/.secrets/openbao-snapshots/`, run by hand. The chart's `snapshotAgent` CronJob is off until a bucket exists (needs its own Kubernetes auth role with policy `snapshot`, and S3 egress in the Cilium policy).
- **`bao operator raft snapshot restore` (2.7.3 CLI) fails** with "unexpected EOF" on a valid snapshot; the restore script posts to the HTTP API with curl instead. Re-check on the next OpenBao upgrade.
- **TLS from a private CA, not cert-manager.** Server certificate valid 365 days (until 2027-12-13), renewed by re-running `openbao-tls.sh` + SIGHUP; nothing alerts before it expires. The CA key sits in `~/.secrets/openbao-ca/`.
- **Audit logs don't reach Loki yet.** This cluster ships metrics only: the `monitoring` Application's k8s-monitoring values have no pod-log feature or Loki destination. The audit device already writes JSON to stdout, so the fix is outside this ticket: enable `podLogs` (at least for namespace `openbao`) with a Loki destination in talos-homelab `monitoring/values.yaml` (user-gated: existing Application, and Grafana Cloud quota).
- **Team login is userpass, one shared `<team>-dev` per team**, not Keycloak/SSO. The `platform` realm has no per-team groups, and Keycloak's issuer (`http://localhost:8081`) differs from its in-cluster address, which OpenBao's OIDC discovery rejects. Path: add `team-<team>` groups to `deploy/keycloak/realm-platform.yaml`, then enable OpenBao's `jwt` auth with `jwks_url` (Service DNS) + `bound_issuer` (localhost) and roles binding `groups` → `team-<team>`, as agentgateway already does.
- **ESO's one identity can read every team's keys.** A team can only reach another team's key through an ExternalSecret in `kagent`, which CI (`keyRef` under the team's path) and the agents AppProject guard, not OpenBao. Per-team isolation inside the cluster would need a namespace per team with a namespaced SecretStore and a per-team role.
- **Root token and all five key shares sit in one file** (`~/.secrets/openbao-init.json`) with one custodian. The company splits shares among custodians and revokes the root token after setup (`bao operator generate-root` when needed).
- Backstage (ticket 11) must add its namespace to the store's `conditions` in `deploy/external-secrets/manifests/cluster-secret-store.yaml`.
- `kubectl get clustersecretstore` shows `CAPABILITIES ReadWrite`: ESO's label for the provider type. OpenBao's policy is what makes ESO read-only.

