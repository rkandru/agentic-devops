# 23: Repo and image hygiene

**What to build:** Nothing in the repo is stale, unpinned or dead-but-authoritative.

From the roadmap: B10, B11, B20, B21, C11.

**Blocked by:** none

**Status:** ready-for-agent

- [ ] The harness image is rebuilt and re-pinned by one command, `AGENTS.md` and the image tools (`rg`, and later helm, kubeconform) change together, and a check fails if the Agent's pinned digest is older than `deploy/factory-harness/`
- [ ] `harness.image` is either used (the Dispatcher checks it against the Agent's Harness) or removed from the Contract schema and the sandbox template
- [ ] Tickets 07 and 13 have their real statuses, and the root `README.md` describes the factory and links `docs/agent-factory/`
- [ ] The SeaweedFS and Postgres test images are pinned by version or digest
- [ ] A written dependency policy (licences MIT, Apache, BSD, PostgreSQL; pinned bases) is checked in CI for the Go modules (see ticket 25)
