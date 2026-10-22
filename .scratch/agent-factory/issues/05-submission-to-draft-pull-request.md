# 05: Submission to draft pull request

**What to build:** The Dispatcher serves the factory tools to the Coder over streamable-HTTP MCP (ADR 0003, ADR 0004).
- **`submit_changes`** takes a Run token, a base commit, and the Coder's commits as a git bundle. It applies them to `agent/<ticket>`, pushes, and opens a draft pull request: authored by the factory, closing the Ticket, its body carrying the Run identifier. Later Submissions in the same Run update the same branch and pull request.
- **`report_result`** takes a Run token, a status (done, needs_info or blocked), a summary, questions and a submission id. Its input is validated against a schema. A done Run Result puts the summary into the pull request body and ends the Run as succeeded. (CI Rounds come in ticket 12.)

Unknown or finished Run tokens are rejected.

**Blocked by:** 04

**Status:** ready-for-agent

- [ ] Through Seam 1, the scripted Coder calls `submit_changes` over real HTTP, and the fake Forge's git repo has `agent/<ticket>` holding exactly the submitted commits
- [ ] The first accepted Submission opens a draft pull request that links and closes the Ticket and carries the Run identifier
- [ ] A second Submission in the same Run updates the same branch and pull request
- [ ] `report_result` with done puts the summary into the pull request body and ends the Run
- [ ] Schema-invalid `report_result` input is rejected with an error the Coder can act on (e.g. needs_info without questions, or done without a submission id)
- [ ] Calls with an unknown or finished Run token are rejected
