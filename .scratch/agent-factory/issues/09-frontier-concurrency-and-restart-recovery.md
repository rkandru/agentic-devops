# 09: Frontier, blocker gating, concurrency cap, restart recovery

**What to build:** The Dispatcher starts only Tickets on the Frontier, and it is safe to restart.
- A Ready Ticket with open Blocking Edges waits, then starts on its own when its last blocker closes.
- A concurrency cap (default 1) is applied in Frontier order.
- A Ticket with a non-terminal Run is never claimed again.
- After a Dispatcher restart, in-flight Runs are tracked again from the Dispatcher's database and the AgentRuntime's task state.
- Repeating a sweep is harmless.

**Blocked by:** 04

**Status:** ready-for-agent

- [ ] A Ready Ticket blocked by an open Ticket is not claimed, and it is claimed on the first sweep after its blocker closes
- [ ] With the cap at 1 and two Frontier Tickets, only the older one is claimed until its Run ends
- [ ] Running two sweeps back to back, or concurrently, never creates two Runs for one Ticket
- [ ] After a simulated restart mid-Run, the Run carries on to completion, with no duplicate comments, labels, branches or pull requests

## Also cover (found in tickets 08, 11, 12)

- A crash between `FinishRun` and the relabel/comment of a Hand-off leaves the Ticket `agent-running` with no active Run (08).
- A crash between `Store.StartCIRound` and `AgentRuntime.SendTurn` leaves a Run on a Turn nobody is working; it should be re-sent or handed off, not stranded (12).
- A Run in `awaiting-ci` must resume being watched after a restart; this works today because the sweep reads it from the database, but the restart test should cover it (12).
