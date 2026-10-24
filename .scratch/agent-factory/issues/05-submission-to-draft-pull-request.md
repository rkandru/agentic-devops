# 05: Submission to draft pull request

**What to build:** The Dispatcher serves the factory tools to the Coder over streamable-HTTP MCP (ADR 0003, ADR 0004).
- **`submit_changes`** takes a Run token, a base commit, and the Coder's commits as a git bundle. It applies them to `agent/<ticket>`, pushes, and opens a draft pull request: authored by the factory, closing the Ticket, its body carrying the Run identifier. Later Submissions in the same Run update the same branch and pull request.
- **`report_result`** takes a Run token, a status (done, needs_info or blocked), a summary, questions and a submission id. Its input is validated against a schema. A done Run Result puts the summary into the pull request body and ends the Run as succeeded. (CI Rounds come in ticket 12.)

Unknown or finished Run tokens are rejected.

**Blocked by:** 04

**Status:** done

- [x] Through Seam 1, the scripted Coder calls `submit_changes` over real HTTP, and the fake Forge's git repo has `agent/<ticket>` holding exactly the submitted commits
- [x] The first accepted Submission opens a draft pull request that links and closes the Ticket and carries the Run identifier
- [x] A second Submission in the same Run updates the same branch and pull request
- [x] `report_result` with done puts the summary into the pull request body and ends the Run
- [x] Schema-invalid `report_result` input is rejected with an error the Coder can act on (e.g. needs_info without questions, or done without a submission id)
- [x] Calls with an unknown or finished Run token are rejected

## Implementation notes (2026-10-24)

Built in `src/factory-dispatcher/`: `dispatcher/tools.go` serves `submit_changes` and `report_result` as an MCP server over streamable HTTP (`Dispatcher.Tools()`, official Go SDK, Apache-2.0/MIT). The Forge port gains `GetTicket`, `PushSubmission` and `UpsertPullRequest`; the Store gains token lookup, Submissions and an atomic `FinishRun`. Seam 1 gains a real MCP `ToolClient`, `ScriptedCoder.Script`, and `FakeForge` bundle/branch/pull-request helpers. Also fixed a race in `TestServeSweepsOnTheConfiguredInterval` (it advanced the clock before `Serve` registered its ticker).

Not in this ticket, left for later ones:
- **Ticket 08:** `report_result` with `needs_info` or `blocked` validates, then returns a "not handled yet" error. Terminal transitions (relabel, the one Ticket comment) are also not done for `done`: the Ticket keeps `agent-running` and the pull request stays draft until ticket 12.
- **Ticket 09:** tool calls and a Run's side effects are not serialised (concurrent `submit_changes` / `report_result` can interleave). `StartSession` failing after the Coder already acted leaves the Run stuck.
- **Real Forge adapter:** `PushSubmission` must check the bundle builds on the Run's base commit (only the fake does so, incidentally, via git). A second Run on the same Ticket reuses `agent/<ticket>`; the base commit should then be the existing branch head (spec), which needs the adapter and ticket 08/09.
- **Ticket 10:** Protected Path validation of Submissions.
