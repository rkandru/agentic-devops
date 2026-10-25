# 12: CI Rounds and ready-for-review

**What to build:** "Done" means green CI (ADR 0005). After a done Run Result, the Dispatcher watches the required checks on the pull request's head commit, while the Session is suspended.
- **On failure:** it sends a CI Round Turn into the same Session, carrying the failing check names, trimmed log tails, and the round number out of the maximum. There are at most 3 CI Rounds. Time spent waiting on CI does not count as active time.
- **Green checks with a done Run Result:** the draft pull request becomes ready for review, and the Run succeeds.
- **CI Rounds exhausted:** the Ticket is handed off as `ready-for-human`.

**Blocked by:** 05, 11

**Status:** done

- [x] Failing checks → the scripted Coder receives a CI Round Turn with check names and trimmed log tails, in the same Session
- [x] Green checks → the pull request is marked ready for review, and the Run succeeds
- [x] A fourth failure → the Ticket becomes `ready-for-human`, and the comment shows which checks are failing
- [x] Time spent waiting on CI doesn't count towards the active-time limit
- [x] Log tails are trimmed to a bounded size before reaching the Coder

## Built

A done `report_result` no longer ends the Run: `Store.AwaitCI` moves it to `awaiting-ci` (new state; the pull request stays a draft) and the sweep (`reconcileAwaitingCI`, `dispatcher/ci.go`) reads the Contract's `requiredChecks` on the Submission's head through the new `Forge.CheckRuns`. Any failed check → `Store.StartCIRound` then `AgentRuntime.SendTurn` of a CI Round Turn into the same Session; all passed → the pull request is upserted as ready and the Run succeeds; otherwise it waits. A failure once `Limits.CIRounds` rounds have run hands off `ready-for-human` naming the failing checks. Log tails are trimmed to the last 4 KiB (line-aligned) by the Dispatcher. `TurnStartedAt` resets with each CI Round and awaiting-ci Runs are never time-limited, so CI waiting is excluded. CI results are stored as `ci/after-round-N.json` Run Artifacts. The operator can stop an awaiting-ci Run like any other.

## Known gaps

- A failure is acted on as soon as any required check fails, without waiting for the others to finish.
- The active-time limit is still per Turn, not cumulative across CI Rounds.
- A crash between `StartCIRound` and `SendTurn` leaves a Run on a Turn nobody is working; the turn-ended check hands it off (ticket 09 for proper recovery).
- A Factory Contract with no `requiredChecks` is invalid (the repo is never claimed), so "done" always means green CI.
- The real Forge adapter (ticket 13) must implement `CheckRuns` (GitHub check runs plus job log tails) and the real AgentRuntime `SendTurn`.
- `FakeForge.Bundle` now uses fixed commit dates so rebuilt history stays fast-forwardable.
