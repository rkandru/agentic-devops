# 18: Continue a conversation with the Coder

**What to build:** A human can carry on a Run's conversation after the Coder has reported, and what the Coder does as a result reaches the pull request through the Dispatcher, with the Run's limits, audit trail and Session lifetime following along. Typical follow-ups: "there is a merge conflict, fix it", review feedback on the pull request, "also handle X".

Today the only way back to the Coder is a fresh Run (re-label the Ticket). It starts from the branch head with the Ticket's comment thread, but loses the Coder's own context: its workspace, what it already tried and why.

**Blocked by:** 13

**Status:** ready-for-human (the trigger, below, needs a decision before it can be built)

- [ ] A follow-up from a human, after a Run has succeeded or been handed off, reaches the same Session and the Coder can deliver the result with `submit_changes` and `report_result`
- [ ] The pull request is updated on the same branch, goes back to draft while the Coder works, and is marked ready again only after the required checks are green
- [ ] The follow-up counts against the Run Limits (active time, CI Rounds) and against `MaxConcurrentRuns`
- [ ] `transcript.txt` in the ArtifactStore includes the follow-up Turns, not only the Turns up to the first finish
- [ ] A Session with an ongoing conversation is not deleted by the retention reaper
- [ ] A Session that is gone or cannot resume (deleted, or its Snapshot expired after 14 days) falls back to a fresh Run that reads the Ticket thread, and says so on the Ticket
- [ ] Only people allowed to steer the factory can trigger a continuation

## What happened that prompted this

A person chatted with finished Run `run-bd1421750376` in the kagent UI ("resolve the merge conflict"). The Coder did it locally (commit `e671c81`) and then could not deliver it: "factory instructions prohibit direct pushes, and submitting through the dispatcher requires a new run token. This follow-up didn't include one." The commit existed only in that sandbox. (The same fix worked through the existing route, a comment plus re-labelling the Ticket, which starts a new Run on the same branch; that is what this ticket would make smoother.)

## What is required

1. **A way to reopen a finished Run.** `succeeded`, `handed-off` and `needs-info` are terminal, so `activeRun` rejects tool calls ("this Run has finished"). Needs a transition back to `implementing` (or a distinct `continuing` state), with `TurnStartedAt` set so the active-time limit applies, and `ActiveRuns` counting it toward the concurrency cap.
2. **A trigger.** Something has to tell the Dispatcher a continuation is wanted. See the decision below.
3. **Delivery into the existing Session.** `AgentRuntime.SendTurn` already sends a Turn into a Session (CI Rounds use it). A continuation Turn carries the Run token and the human's words, as the first Turn does.
4. **A token that outlives the first finish.** Tool calls are authorised by the Run token in the Turn. A follow-up typed in the UI has no token, and the Coder will not call a tool without one. Either the Dispatcher puts the token in every continuation Turn it sends (path A), or the token stays valid for the whole conversation and the Coder keeps it from its first Turn (path B, which the Coder did not trust in the UI chat above).
5. **Noticing Turns the Dispatcher did not start (path B only).** Poll the Session's tasks (`ListTasks`, already used) and compare with the Turns the Dispatcher recorded. A new, unrecorded task on a terminal Run is a continuation.
6. **Audit.** Write `transcript.txt` again at the end of each continuation Turn (today it is written once, when the Run first finishes). Record the continuation on the Ticket with one comment, as Hand-offs do.
7. **Session lifetime.** The reaper deletes a Session `SessionRetention` after the Run *finished*. It should measure from the Session's last activity instead, and skip a Session with a Turn in progress. Snapshots expire after 14 days (S3 lifecycle), so a long-idle Session may not resume; see the fallback in the checklist.
8. **Pull request state.** `UpsertPullRequest` with `Draft: true` while the Coder works, then the existing ready-on-green path (ticket 12). The pull request body already carries the Session id.
9. **Base commit and branch.** `submit_changes` requires `base_commit` to equal the Run's base. After a continuation the bundle (`HEAD ^base`) still builds on it, and the push is a fast-forward onto the same branch. Merge commits work (shown in Run `run-0ce98163f7c6`), but the Protected Paths check reads every commit in the bundle, including `main`'s.
10. **Authorisation.** In phase 1 anyone who can open the kagent UI is the operator (no auth). A continuation that arrives through GitHub is authenticated by GitHub identity; one that arrives through the UI is not.

## Decision needed: the trigger

- **A. Through GitHub (recommended first).** A comment from an allowed person on the Ticket or its pull request, written with an agreed marker (for example starting `/agent`), is picked up by the sweep. The Dispatcher reopens the Run and sends the comment into the existing Session with the token. Reuses what exists (polling, `SendTurn`, comment threads), is auditable in GitHub, and is authenticated by GitHub. Needs: a comment reader for pull requests as well as Tickets, an allow-list (collaborators or CODEOWNERS), and a record of the last comment handled so one is not acted on twice.
- **B. Through the kagent UI.** The human just chats. Needs requirements 4 and 5 above, and some form of authentication in front of the kagent UI, because the chat is then a way to move code onto a branch.
- **Today's fallback (no change).** Comment on the Ticket and re-label it `ready-for-agent`: a fresh Run, from the branch head, with the thread as context.

ADR 0005 says a `needs-info` answer does not resume the old Session and starts a fresh Run that reads the thread. That was chosen so a Run never depends on a Session that may have been suspended, snapshotted or reaped. Continuation changes that for Runs whose Session is still usable and keeps the fresh-Run path as the fallback, so the ADR needs updating, not reversing.

## Risks

- A resumed Session can fail to resume (ticket 06 saw suspend timeouts and a leaked worker slot). Treat a failed resume as a Run error and use the fallback, never as a stuck Run.
- Reopening makes `succeeded` no longer final. Anything that treats it as final (the reaper, the label logic, the telemetry in ticket 14) must tolerate a Run that comes back.
- Parallel Runs and continuations touching the same files will conflict. Run `run-0ce98163f7c6` shows the Coder can resolve a simple conflict when asked; an automatic "bring this branch up to date with main" Turn is the natural first continuation to build.
