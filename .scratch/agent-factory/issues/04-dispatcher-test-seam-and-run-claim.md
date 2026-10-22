# 04: Dispatcher test seam and Run claim

**What to build:** The first slice of the Dispatcher (ADR 0006): a Go service with its own Postgres database and three ports (Forge, AgentRuntime, ArtifactStore). A sweep finds a Ready Ticket on an opted-in repo and claims it: the label changes from `ready-for-agent` to `agent-running`, and a comment names the Run. It then starts a Run by sending the first Turn, which carries:
- the per-Run token
- the repo, plus the Ticket's title, body and full comment thread
- the base commit
- the Run Limits

This ticket also builds Seam 1, the test harness every later Dispatcher ticket uses:
- a fake Forge backed by a real on-disk git repository
- a scripted Coder acting as the fake AgentRuntime
- an in-memory ArtifactStore
- a controllable clock
- real Postgres via testcontainers

**Blocked by:** None (can start immediately)

**Status:** ready-for-agent

- [ ] Through Seam 1, a Ready Ticket on the fake Forge is claimed: its label becomes `agent-running` and a comment names the Run
- [ ] The scripted Coder receives a first Turn containing the Run token, Ticket content, comment thread, repo, base commit and Run Limits
- [ ] A Ticket without the `ready-for-agent` label, or on a repo that isn't opted in, is never claimed
- [ ] Tests assert only on externally visible outcomes (labels, comments, Turns received), never on tables or internal state
- [ ] The sweep interval and the opted-in repos are configurable
