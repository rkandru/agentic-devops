# 08: Hand-offs: needs-info, blocked, missing or invalid Run Result

**What to build:** The factory gives Tickets back to the operator cleanly. Each Hand-off posts exactly one Ticket comment and leaves the agent branch and draft pull request in place.
- A **needs_info** Run Result posts the Coder's questions as a comment and relabels the Ticket `needs-info`.
- A **blocked** Run Result, a Turn that ends without a valid Run Result, or a Run error relabels it `ready-for-human`, with a comment summarising what was done and why the Run stopped.
- When the operator re-labels an answered Ticket `ready-for-agent`, a fresh Run starts from the existing agent branch head and reads the whole comment thread.

**Blocked by:** 05

**Status:** done

- [x] needs_info → the questions are posted, the label is `needs-info`, and the Run ends
- [x] blocked, a Turn ending with no Run Result, or a Run error → the label is `ready-for-human`, with a summary comment
- [x] Every Hand-off posts exactly one comment and leaves the branch and pull request in place
- [x] A rerun after `needs-info` uses the existing agent branch head as its base commit, and its first Turn includes the operator's answer

## Implementation notes (2026-10-24)

`dispatcher/handoff.go` holds the Hand-off: artifacts, then `FinishRun`, then the relabel and the one comment. `report_result` with `needs_info` or `blocked` calls it directly. The sweep now first reconciles active Runs against a new `AgentRuntime.TurnStatus` (working / ended / failed): an ended Turn with the Run still active means no valid Run Result, a failed one is a Run error, and a `StartSession` error is handed off at once. A new claim starts from `Forge.BranchHead("agent/<n>")` when the branch exists, and the first Turn already carries the whole comment thread.

Not in this ticket:
- **Ticket 09:** the Run is ended before its label and comment are written, so a crash in between leaves the Ticket `agent-running` with no active Run (restart recovery). The real `TurnStatus` adapter (A2A task state, push callback) comes with the real AgentRuntime.
- A stale `needs-info` label is not removed when the operator re-labels `ready-for-agent` without removing it.
