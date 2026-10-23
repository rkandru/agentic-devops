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

**Status:** done

- [x] Through Seam 1, a Ready Ticket on the fake Forge is claimed: its label becomes `agent-running` and a comment names the Run
- [x] The scripted Coder receives a first Turn containing the Run token, Ticket content, comment thread, repo, base commit and Run Limits
- [x] A Ticket without the `ready-for-agent` label, or on a repo that isn't opted in, is never claimed
- [x] Tests assert only on externally visible outcomes (labels, comments, Turns received), never on tables or internal state
- [x] The sweep interval and the opted-in repos are configurable

## Implementation notes (2026-10-23)

Built in `src/factory-dispatcher/` (Go 1.27, pgx, testcontainers; all MIT/Apache):
- `dispatcher/`: the three ports plus `Clock` and `Store` (`ports.go`), `Config` (opted-in repos with their kagent Agent, sweep interval, Run Limits), `Sweep` (claim), `Serve` (sweep on an interval) and the first-Turn text (`turn.go`).
- `postgres/`: the `Store` on the Dispatcher's own database. A partial unique index allows one unfinished Run per Ticket.
- `dispatchertest/`: Seam 1: `FakeForge` (real on-disk git repo per repo), `ScriptedCoder` (records Turns), `MemStore`, `FakeClock`, and a shared Postgres container with one database per test.
- Tests (`go test ./...`, about 4s, needs Docker) assert only on labels, comments and Turns received. The label and opted-in-repo guards were checked by mutation.
- Not in this ticket: a `main` and the real GitHub, kagent and S3 adapters (tickets 05, 07, 13).

Review findings left for later tickets:
- **Ticket 09:** a crash between recording the Run and sending the first Turn leaves a `claimed` Run that later sweeps skip, so its first Turn is never sent. Restart recovery must resume `claimed` Runs.
- `FakeForge.ListTickets` does the label filtering itself, so the "never claimed without the label" test proves the fake as much as the Dispatcher. If the real Forge adapter filters differently, add a guard in `Sweep`.
- `Serve` does its first sweep one interval after start, not at start.
