# 29: Beyond the pilot

**What to build:** The factory runs more than one repo, survives a Dispatcher restart without a gap, and the end-to-end checks are broader than one smoke test.

From the roadmap: C4, C15, C17, C19, C20.

**Blocked by:** 17

**Status:** ready-for-human (scope and order to be decided after the pilot results)

- [ ] A second Dispatcher replica can stand by (a Postgres advisory lock, or similar) and take over within one sweep interval, with a test that kills the leader
- [ ] Per-repo Coder images, Contracts, egress policies, GitHub App installs and concurrency limits are in place for a second repo
- [ ] An end-to-end suite runs the failure paths (CI Rounds, `needs-info`, cancel, run limit, restart, dropped callback) against a kind or real cluster
- [ ] GitHub webhooks cut the label-to-claim latency, with the sweep still the source of truth (ADR 0006)
- [ ] The phase 2 items in ADR 0009 (LiteLLM and agentgateway on the model path, GitOps delivery, higher concurrency, Specialists) are each a ticket or an explicit "no"
