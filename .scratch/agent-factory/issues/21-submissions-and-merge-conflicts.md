# 21: Submissions and merge conflicts

**What to build:** A Coder can bring a branch up to date with `main` and have the Submission accepted, and the Dispatcher can ask for that itself.

From the roadmap: B5, B6, B7, B8.

**Blocked by:** none

**Status:** ready-for-agent

- [ ] The Protected Path check ignores paths changed only by `main` when the Submission is a merge of `main` into the branch, and still refuses a protected path the Coder itself changed (each case has a test with a real git history)
- [ ] When the pull request becomes `CONFLICTING`, the Dispatcher sends the Coder a Turn to merge `main` and keep both sides' intent, counted as a CI Round or as its own limited Round
- [ ] `submit_changes` accepts a `base_commit` that is the current branch head as well as the Run's base, so a Coder that rebased is not refused
- [ ] `PushSubmission` is told the Run's base and refuses a bundle that does not build on it

Notes: shown working by hand in Run `run-0ce98163f7c6` (a comment plus re-label). Ticket 18 is the conversational route; this is the automatic one.
