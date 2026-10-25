# 24: kagent and cluster hardening

**What to build:** The factory survives kagent's alpha behaviour and its own network policies are verified, in git, and rebuildable.

From the roadmap: B17, B19, C12, C13, C18.

**Blocked by:** none

**Status:** ready-for-agent

- [ ] A leaked kagent worker slot (all new Sessions failing with "no worker has room") is detected, reported on the Ticket as a Run error, and the runbook or an alert names the fix (`kubectl -n kagent rollout restart deploy/kagent-default`)
- [ ] Everything applied by hand to the cluster (metrics-server, the spike Harness, Agent and EgressPolicy) is in git or removed, and a rebuild from scratch reproduces the factory
- [ ] The worker pool's limits and replicas are sized for the concurrency in use (three sandboxes on one 2 GiB worker today), with the numbers and the test that shows them
- [ ] Every factory network policy is checked against Hubble flows after a deploy (callback in, MCP in, S3 and GitHub out); the Argo-owned `netpol-agentic.yaml` is the only place the Postgres rule lives
- [ ] The hand-written `SessionService` descriptors in `kagent/sessions.go` have a test that fails when a kagent upgrade changes a field number, and the upgrade path off alpha16 is written down (ADR 0002)
