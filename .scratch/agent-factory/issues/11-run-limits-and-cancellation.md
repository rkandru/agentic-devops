# 11: Run Limits and cancellation

**What to build:** A stuck or unwanted Run can't run forever.
- Active Turn time is limited (default 60 minutes). On breach, the Dispatcher cancels the task and hands the Ticket off as `ready-for-human`, with a summary.
- The operator can stop a Run by removing `agent-running` from the Ticket or by closing it. The Dispatcher then cancels the task.

**Blocked by:** 04

**Status:** ready-for-agent

- [ ] With the clock advanced past the active-time limit mid-Turn, the task is cancelled and the Ticket becomes `ready-for-human`, with a summary comment
- [ ] Removing `agent-running` cancels the Run's task and changes no labels
- [ ] Closing the Ticket cancels the Run's task
- [ ] The active-time limit is configurable
