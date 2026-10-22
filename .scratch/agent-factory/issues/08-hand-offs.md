# 08: Hand-offs: needs-info, blocked, missing or invalid Run Result

**What to build:** The factory gives Tickets back to the operator cleanly. Each Hand-off posts exactly one Ticket comment and leaves the agent branch and draft pull request in place.
- A **needs_info** Run Result posts the Coder's questions as a comment and relabels the Ticket `needs-info`.
- A **blocked** Run Result, a Turn that ends without a valid Run Result, or a Run error relabels it `ready-for-human`, with a comment summarising what was done and why the Run stopped.
- When the operator re-labels an answered Ticket `ready-for-agent`, a fresh Run starts from the existing agent branch head and reads the whole comment thread.

**Blocked by:** 05

**Status:** ready-for-agent

- [ ] needs_info → the questions are posted, the label is `needs-info`, and the Run ends
- [ ] blocked, a Turn ending with no Run Result, or a Run error → the label is `ready-for-human`, with a summary comment
- [ ] Every Hand-off posts exactly one comment and leaves the branch and pull request in place
- [ ] A rerun after `needs-info` uses the existing agent branch head as its base commit, and its first Turn includes the operator's answer
