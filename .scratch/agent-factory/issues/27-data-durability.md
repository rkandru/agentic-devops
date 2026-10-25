# 27: Data durability

**What to build:** Run history and artifacts survive a lost disk or bucket, and the schema changes safely.

From the roadmap: C5, C6, C14.

**Blocked by:** none

**Status:** ready-for-agent

- [ ] The shared Postgres, including the `factory_dispatcher` database, is backed up, and a restore is tested
- [ ] Schema changes are numbered migrations applied once, not `CREATE/ALTER ... IF NOT EXISTS` on every start
- [ ] The artifact bucket is in a region near the cluster (or the slow persists are accepted in writing), has versioning and encryption, and the lifecycle rules match the retention (substrate 14 days, runs 180 days)
- [ ] A rebuild runbook covers the order of scripts, the hand-applied pieces (ticket 24) and where each secret comes from, and one full rebuild is run from it

Notes: `scripts/factory-s3-move.sh` already moves the bucket; it was never run. Snapshot uploads from the homelab to Sydney took 11-20 seconds (ticket 06).
