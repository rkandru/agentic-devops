# 12: CI Rounds and ready-for-review

**What to build:** "Done" means green CI (ADR 0005). After a done Run Result, the Dispatcher watches the required checks on the pull request's head commit, while the Session is suspended.
- **On failure:** it sends a CI Round Turn into the same Session, carrying the failing check names, trimmed log tails, and the round number out of the maximum. There are at most 3 CI Rounds. Time spent waiting on CI does not count as active time.
- **Green checks with a done Run Result:** the draft pull request becomes ready for review, and the Run succeeds.
- **CI Rounds exhausted:** the Ticket is handed off as `ready-for-human`.

**Blocked by:** 05, 11

**Status:** ready-for-agent

- [ ] Failing checks → the scripted Coder receives a CI Round Turn with check names and trimmed log tails, in the same Session
- [ ] Green checks → the pull request is marked ready for review, and the Run succeeds
- [ ] A fourth failure → the Ticket becomes `ready-for-human`, and the comment shows which checks are failing
- [ ] Time spent waiting on CI doesn't count towards the active-time limit
- [ ] Log tails are trimmed to a bounded size before reaching the Coder
