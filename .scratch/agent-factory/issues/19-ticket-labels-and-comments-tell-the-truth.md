# 19: Ticket labels and comments tell the truth

**What to build:** What a Ticket shows on GitHub matches what the factory is doing, and the Coder is not fed the factory's own chatter.

From the roadmap: B1, B4, B12, B14, B22.

**Blocked by:** none

**Status:** ready-for-human (B1 needs a decision first: which label, if any, means "pull request open, waiting for review")

- [ ] A Ticket whose Run succeeded no longer carries `agent-running`, and the label that replaces it (decided first) is documented in `GLOSSARY.md`
- [ ] Re-labelling a Ticket `ready-for-agent` removes a stale `needs-info` or `ready-for-human` in the same step
- [ ] The Coder's first Turn leaves out the Dispatcher's own comments (pickup, Hand-off, refusal), identified by the GitHub App's login rather than by their text
- [ ] The label swap cannot make one sweep see `agent-running` missing and cancel a healthy Run (a single call, or a grace of one sweep before cancelling)
- [ ] `submit_changes` after the first does not blank the pull request summary until `report_result`

Notes: today `ci.go` ends a succeeded Run without relabelling, so the Ticket stays in the per-sweep Hand-off listing until it is closed. B12 is mitigated by add-before-remove but not closed.
