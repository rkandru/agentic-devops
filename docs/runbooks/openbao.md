# Runbook: OpenBao and External Secrets on the homelab

OpenBao is the secret store Agent Onboarding draws from; External Secrets
Operator (ESO) copies secrets from it into Kubernetes Secrets. At the company
Vault takes OpenBao's place behind the same store name (last section).

| What | Where |
|---|---|
| OpenBao 2.7.3, chart `openbao/openbao` 0.30.8 | namespace `openbao`, pod `openbao-0`, Service `openbao:8200` (https) |
| ESO 2.15.0, chart `external-secrets/external-secrets` 2.15.0 | namespace `external-secrets` |
| Argo CD Applications | talos-homelab `apps/openbao.yaml`, `apps/external-secrets.yaml` |
| Values, store, Cilium policies, OpenBao policies | `deploy/openbao/`, `deploy/external-secrets/` |
| Store every `ExternalSecret` names | `ClusterSecretStore/platform-secrets` (usable from namespace `kagent` only; elsewhere ESO reports `denied by spec.condition`) |
| KV v2 mount | `secret/`; paths `platform/...` (DevOps) and `agents/<team>/...` (teams) |
| Scripts | `scripts/openbao-{tls,init,unseal,configure,kv-put,snapshot,smoke-test}.sh` |
| Files only you hold (all mode 600, under `~/.secrets/`) | `openbao-init.json` (5 unseal keys, root token), `openbao-users.json` (team logins), `openbao-ca/` (CA key), `openbao-snapshots/` |

**Rule for every step:** never `cat`, `echo` or paste anything from
`~/.secrets/openbao-*`. The scripts read those files themselves and pass
secrets to the pod on `kubectl exec` stdin, never as arguments (arguments
show in `ps` and in the API server's audit log).

## Identities and policies

| Who | Logs in with | Policy | Can |
|---|---|---|---|
| ESO | Kubernetes auth, role `external-secrets`, bound to ServiceAccount `external-secrets/external-secrets`, audience `openbao` | `platform-read` | read `secret/data/platform/*` and `secret/data/agents/*`; nothing else, never write |
| Team `<team>` member | userpass `<team>-dev` (homelab stand-in for SSO) | `team-<team>` | create/read/update/delete/list `agents/<team>/*` only |
| Snapshot script | 15-min child of root | root (snapshot needs `sys/storage/raft/snapshot`; policy `snapshot` exists for a future cron identity) | take a Raft snapshot |
| DevOps admin scripts | 15-min child of the root token, revoked on exit | root | everything |

Teams come from `catalog/teams.yaml` (ticket 02). Registering a team = add it
there, then re-run `scripts/openbao-configure.sh`: it writes `team-<team>` and
the `<team>-dev` login.

## First install (fresh cluster)

Order matters: the TLS Secret must exist before the pod starts, and OpenBao
must be unsealed and configured before the store goes Ready.

```sh
scripts/openbao-tls.sh                      # CA + server cert -> openbao/openbao-tls, external-secrets/openbao-ca
kubectl apply -f <talos-homelab>/apps/openbao.yaml
kubectl -n openbao get pod openbao-0 -w     # Running, 0/1 Ready: sealed and uninitialised, as expected
scripts/openbao-init.sh                     # writes ~/.secrets/openbao-init.json (600); prints nothing secret
scripts/openbao-unseal.sh                   # openbao-0: unsealed
kubectl apply -f <talos-homelab>/apps/external-secrets.yaml
scripts/openbao-configure.sh                # kv-v2, kubernetes + userpass auth, policies, roles, team logins
kubectl get clustersecretstore platform-secrets   # READY True, STATUS Valid
scripts/openbao-smoke-test.sh               # dummy values end to end; ALL PASSED
```

Immediately after init: copy `~/.secrets/openbao-init.json` to offline storage
(a password manager or an encrypted USB key). Losing 3 of the 5 keys loses
every secret in OpenBao; there is no recovery.

Once the cluster is merged to `main`, root adopts both Applications; the
scripts are still needed on a fresh cluster.

## Unseal after a restart

OpenBao seals itself whenever its process restarts: a pod deletion, a
rescheduling, a node reboot, a full cluster restart (`docker restart` of the
Talos nodes). **This is a human step after every cluster restart.**

Symptoms: `openbao-0` is `Running` but `0/1` Ready; Argo CD shows `openbao`
Progressing; `kubectl get clustersecretstore platform-secrets` shows READY
False; ExternalSecrets stop refreshing (existing Secrets stay as they were, so
running agents keep working until something needs a new or rotated value).

```sh
kubectl -n openbao exec openbao-0 -- bao status   # Sealed: true
scripts/openbao-unseal.sh                         # openbao-0: unsealed
kubectl -n openbao get pod openbao-0              # 1/1 Ready
kubectl annotate clustersecretstore platform-secrets force-sync=$(date +%s) --overwrite
kubectl get clustersecretstore platform-secrets   # STATUS Valid, READY True
```

Without the annotation ESO re-checks the store on its own within a few
minutes; the annotation just makes it immediate.

Tested 2026-12-13: `kubectl delete pod openbao-0` → pod back `0/1`, `Sealed
true`, store `InvalidProviderConfig`, Argo `Progressing` →
`scripts/openbao-unseal.sh` → pod `1/1`, store `Valid`, Argo `Healthy`, smoke
test passes.

Auto-unseal is deliberately not set up: on the homelab the only place to put
an unseal key would be a Kubernetes Secret next to the data it protects. At
the company Vault auto-unseals with the cloud KMS (see the last section).

## Snapshot and restore

Raft snapshots hold every secret, encrypted with the barrier key; they are
useless without the unseal keys, so store them apart from `openbao-init.json`.

```sh
scripts/openbao-snapshot.sh save          # ~/.secrets/openbao-snapshots/openbao-<UTC>.snap
scripts/openbao-snapshot.sh restore FILE  # replaces ALL data with the snapshot (HTTP API; see the script)
scripts/openbao-unseal.sh                 # if restore left it sealed
```

Take one after any change you'd hate to redo (a new team, Backstage's
secrets). A restore brings back the token store and auth config of the
snapshot's moment too, so re-run `scripts/openbao-configure.sh` afterwards if
the snapshot predates a configuration change.

When there is an S3 bucket for it: turn on `snapshotAgent` in
`deploy/openbao/values.yaml` (the chart's CronJob, every 15 minutes, 14-day
expiry), with its own Kubernetes auth role holding policy `snapshot`, and add
the bucket's FQDN to the OpenBao namespace's Cilium egress.

Rebuilding on a new cluster from a snapshot: a snapshot can only be restored
into an initialised, unsealed server. So:

1. `scripts/openbao-tls.sh`, apply `apps/openbao.yaml` (as in *First install*).
2. Move the original `~/.secrets/openbao-init.json` aside (e.g. to
   `openbao-init.original.json`, keeping mode 600), then run
   `scripts/openbao-init.sh` and `scripts/openbao-unseal.sh`: this throwaway
   init only exists to accept the restore.
3. `scripts/openbao-snapshot.sh restore FILE`. OpenBao now holds the original
   data and barrier, and seals.
4. Put the original init file back as `~/.secrets/openbao-init.json` (delete
   the throwaway one) and run `scripts/openbao-unseal.sh`.
5. Apply `apps/external-secrets.yaml`; the store goes Ready with the restored
   Kubernetes auth config (it stores no cluster CA or reviewer token: OpenBao
   reads its own pod's, so a new cluster's CA is picked up). Re-running
   `scripts/openbao-configure.sh` is safe and fixes anything that drifted.

## Reading the status

- `kubectl get clustersecretstore platform-secrets`: `CAPABILITIES ReadWrite`
  is ESO's fixed label for the Vault provider *type*, not what this store may
  do. OpenBao's `platform-read` policy is what makes ESO read-only (the smoke
  test proves the 403 on write).
- `kubectl -n openbao exec openbao-0 -- bao status`: `Sealed`, `HA Mode active`,
  Raft indexes. Needs no token.
- `scripts/openbao-smoke-test.sh`: the whole chain with dummy values, about a
  minute; it cleans up after itself.

## Writing secrets

- **A team** writes its own keys (e.g. its model key for ticket 10) through the
  UI or CLI, logged in as `<team>-dev` (password in `~/.secrets/openbao-users.json`,
  handed to the team out of band). The kagent-agent chart reads property
  `apiKey`, so: `bao kv put -mount=secret agents/<team>/anthropic apiKey=-` and
  paste the key on stdin.
- **DevOps** writes `platform/...` (Backstage, Catalog MCP credentials, GitHub
  Apps) with `scripts/openbao-kv-put.sh PATH FILE`: FILE is a mode-600 file of
  `KEY=VALUE` lines that you write yourself (e.g. `~/.secrets/grafana-mcp.env`
  with `value=Bearer ...` for `platform/mcp/grafana-mcp`; ticket 02's
  `scripts/catalog-seed-secrets.sh` seeds that one for you). Each property becomes one
  `property` an ExternalSecret can name. The script uses a 15-minute child of
  the root token and prints only property names. Never log in with the root
  token directly.

UI and CLI from your laptop:

```sh
kubectl -n openbao port-forward svc/openbao 8200:8200
# UI: https://localhost:8200/ui (the certificate is from the private CA in
# ~/.secrets/openbao-ca/ca.crt; trust it or click through). Method: Username,
# user demo-dev. You see secret/agents/demo/ and nothing else.
export BAO_ADDR=https://localhost:8200 BAO_CACERT=~/.secrets/openbao-ca/ca.crt
bao login -method=userpass username=demo-dev     # prompts for the password
```

## TLS certificate renewal (yearly)

No cert-manager on this cluster. The server certificate lasts 365 days, the CA
10 years. Renew before `notAfter` (`scripts/openbao-tls.sh` prints it):

```sh
scripts/openbao-tls.sh        # new server cert from the same CA; the CA ConfigMap is unchanged
# wait ~1 min for the Secret volume to update, then reload without sealing:
kubectl -n openbao exec openbao-0 -- sh -c 'kill -HUP $(pidof bao)'
```

## Audit log

The `file` audit device is declared in OpenBao's config (`deploy/openbao/values.yaml`)
and writes JSON lines to the container's stdout, with secret values
HMAC'd. Read it with `kubectl -n openbao logs openbao-0 | grep '"type":"response"'`.
It reaches Loki once the cluster ships pod logs (see Known gaps in ticket 06):
nothing about OpenBao needs to change then.

## What changes at the company (Vault)

Only addresses and authentication. The store name, paths, policies and
everything that consumes them stay the same.

| | Homelab | Company |
|---|---|---|
| Server | OpenBao 2.7.3, 1 replica, Raft | Vault, 3+ replica HA Raft (existing) |
| `platform-secrets` `spec.provider.vault.server` | `https://openbao.openbao.svc:8200` | the company Vault URL |
| `caProvider` | ConfigMap `openbao-ca` from `scripts/openbao-tls.sh` | the corporate CA bundle (or drop it if Vault's cert chains to a public CA) |
| `auth.kubernetes.mountPath` / `role` | `kubernetes` / `external-secrets` | the Kubernetes auth mount Vault has for this cluster (often one per cluster, e.g. `kubernetes-<cluster>`) / a role bound to `external-secrets/external-secrets` |
| `serviceAccountRef.audiences` | `openbao` | whatever audience the Vault role requires (commonly `vault`) |
| `path` (KV v2 mount) | `secret` | the KV v2 mount Vault teams use; if it isn't `secret`, change `path` here only |
| Policies | `deploy/openbao/policies/*.hcl` applied by `openbao-configure.sh` | the same HCL, applied by Vault's own config-as-code (Terraform `vault_policy`), and team policies bound to SSO groups |
| Team login | userpass `<team>-dev` | OIDC with corporate SSO, team = SSO group → `team-<team>` policy |
| Unseal | manual, `openbao-unseal.sh` | auto-unseal with the cloud KMS / HSM |
| Snapshots | `openbao-snapshot.sh` to a local file | Vault's automated snapshots to object storage |
| Audit | file device → stdout | Vault's existing audit devices → SIEM |

Not changing: `ClusterSecretStore` name `platform-secrets`, `ExternalSecret`
`remoteRef.key` values (`agents/<team>/<name>`, `platform/...`), the
`apiKey` property, the kagent-agent chart, Agent Specs, Backstage's manifests,
and the rule that ESO's identity is read-only.
