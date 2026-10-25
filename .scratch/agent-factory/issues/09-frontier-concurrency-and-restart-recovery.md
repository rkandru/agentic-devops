# 09: Frontier, blocker gating, concurrency cap, restart recovery

**What to build:** The Dispatcher starts only Tickets on the Frontier, and it is safe to restart.
- A Ready Ticket with open Blocking Edges waits, then starts on its own when its last blocker closes.
- A concurrency cap (default 1) is applied in Frontier order.
- A Ticket with a non-terminal Run is never claimed again.
- After a Dispatcher restart, in-flight Runs are tracked again from the Dispatcher's database and the AgentRuntime's task state.
- Repeating a sweep is harmless.

**Blocked by:** 04

**Status:** done

- [x] A Ready Ticket blocked by an open Ticket is not claimed, and it is claimed on the first sweep after its blocker closes
- [x] With the cap at 1 and two Frontier Tickets, only the older one is claimed until its Run ends
- [x] Running two sweeps back to back, or concurrently, never creates two Runs for one Ticket
- [x] After a simulated restart mid-Run, the Run carries on to completion, with no duplicate comments, labels, branches or pull requests

## Also cover (found in tickets 08, 11, 12)

- A crash between `FinishRun` and the relabel/comment of a Hand-off leaves the Ticket `agent-running` with no active Run (08).
- A crash between `Store.StartCIRound` and `AgentRuntime.SendTurn` leaves a Run on a Turn nobody is working; it should be re-sent or handed off, not stranded (12).
- A Run in `awaiting-ci` must resume being watched after a restart; this works today because the sweep reads it from the database, but the restart test should cover it (12).

## Implementation notes (2026-10-25)

In `src/factory-dispatcher/`:
- `Ticket.BlockedBy` carries the Blocking Edges (same-repo numbers); a blocker is open until `GetTicket` says it is closed. `Sweep` builds the Frontier (`frontier`), orders it by Ticket number then repo, and claims while `Config.MaxConcurrentRuns` (default 1) leaves room under the count of unfinished Runs. Sweeps hold a mutex, so concurrent sweeps cannot overshoot the cap; the partial unique index stays the backstop for one Run per Ticket.
- `startRun` is the claim's second half (relabel, pickup comment, `StartSession`), and checks the tracker before each step. `reconcileRuns` calls it for a `claimed` Run with no Session, which finishes a claim cut short by a crash.
- `Store.LatestRun` plus `completeHandOffs`: a Ticket whose latest Run ended in a Hand-off but lacks the relabel or the comment gets them on the next sweep, rebuilt from `result.json`.
- A crash between `StartCIRound` and `SendTurn` ends in a Hand-off (the Turn reads as ended without a Run Result), not a resend: the Dispatcher cannot tell an unsent Turn from a Coder that went quiet. A `awaiting-ci` Run resumes from the database.
- Tests: `world.restart`, `crashAt` and `sweepUntilCrash` simulate a process dying at a chosen Forge or runtime call.

Left alone:
- A crash between `StartSession` and `SetImplementing` loses the Session id, so recovery starts a second Session on the same Run (one extra Turn, same token). Closing it needs an idempotency key on `StartSession`, which the kagent adapter (ticket 13) can supply.
- `Serve` still does its first sweep one interval after start; an existing test asserts that.
- The frontier order is by Ticket number, not creation time.
- Review notes, not fixed: the cap assumes one Dispatcher process (no cross-process lock); `completeHandOffs` re-reads each handed-off Ticket's `result.json` every sweep, which grows with old Hand-offs; the rebuilt Hand-off comment must stay in step with the live one; `startRun` cancels silently if a Ticket loses both labels before its Session starts.
