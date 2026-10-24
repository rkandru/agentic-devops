# 11: Run Limits and cancellation

**What to build:** A stuck or unwanted Run can't run forever.
- Active Turn time is limited (default 60 minutes). On breach, the Dispatcher cancels the task and hands the Ticket off as `ready-for-human`, with a summary.
- The operator can stop a Run by removing `agent-running` from the Ticket or by closing it. The Dispatcher then cancels the task.

**Blocked by:** 04

**Status:** done

- [x] With the clock advanced past the active-time limit mid-Turn, the task is cancelled and the Ticket becomes `ready-for-human`, with a summary comment
- [x] Removing `agent-running` cancels the Run's task and changes no labels
- [x] Closing the Ticket cancels the Run's task
- [x] The active-time limit is configurable

## Built

`reconcileRuns` now first checks each active Run's Ticket (`Forge.GetTicket`, which gains `Ticket.Closed`): if it is closed or lacks `agent-running`, the Dispatcher calls the new `AgentRuntime.CancelSession`, stores the artifacts and ends the Run as `cancelled`, writing nothing to the Ticket. Otherwise a `working` Turn older than `Config.Limits.ActiveTime` is cancelled and handed off as `ready-for-human`. Runs record `TurnStartedAt` (`Store.SetImplementing` takes it); the Postgres schema adds `turn_started_at`.

`activeRun` also checks the Ticket on every factory tool call, so a stopped Run's late `submit_changes` or `report_result` is rejected at once rather than at the next sweep.

## Known gaps

- Active time is measured per Turn, from when the Turn was sent. CI Rounds (ticket 12) must reset it with each new Turn and may want a cumulative budget.
- A zero `ActiveTime` disables the limit.
- Relabelling a running Ticket `ready-for-agent` counts as removing `agent-running`: the Run is cancelled and a fresh one claims it in the same sweep. This replaced the old "label change lost" test; the `ErrActiveRun` guard on `CreateRun` is no longer covered through Seam 1.
- A Run is cancelled on the first sweep that sees `agent-running` missing, with no confirmation; a Forge that relabels non-atomically could cause a spurious cancel.
- A Run with no recorded Turn start (pre-migration) has no active-time limit.
- Cancelling is silent (no comment). The real `CancelSession` adapter (A2A task cancel) comes with the real AgentRuntime (ticket 13).
- The real Forge adapter (ticket 13) should relabel atomically (or tolerate a stale read), since one sweep seeing `agent-running` missing cancels the Run.
- The Forge adapter's `GetTicket` must return closed Tickets with `Closed` set.
