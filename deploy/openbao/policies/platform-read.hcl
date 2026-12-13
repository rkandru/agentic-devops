# platform-read: the External Secrets Operator's identity (Kubernetes auth role
# `external-secrets`). Read-only on both prefixes of the KV v2 mount `secret`:
# platform/ for DevOps-owned secrets, agents/ because ESO is also how a team's
# model key reaches its agent in kagent. No create/update/delete/patch/list
# anywhere, so ESO can never write (a PushSecret against this store is denied).
path "secret/data/platform/*" {
  capabilities = ["read"]
}

path "secret/data/agents/*" {
  capabilities = ["read"]
}
