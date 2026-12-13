# snapshot: what scripts/openbao-snapshot.sh needs to take a Raft snapshot.
# Given to the short-lived token that script mints; nothing else.
path "sys/storage/raft/snapshot" {
  capabilities = ["read"]
}
