# 07: Post-sync smoke check reported on the pull request

**What to build:** An Argo `PostSync` hook Job in the chart. It waits up to 5 minutes for the `Agent` to be Ready. If the Agent Spec sets `smoke.prompt`, it sends that over A2A and checks for a non-empty reply. It comments the outcome on the PR that merged the commit, and fails (marking the Application Degraded) without rolling anything back.

**Blocked by:** 04

**Status:** not started

- [ ] A healthy agent gets a "Ready, answered: <first lines>" comment on its merged PR
- [ ] An agent with a bad tool allowlist or a missing key gets a failure comment naming the cause, and its Application is Degraded
- [ ] The hook Job has `backoffLimit` and `activeDeadlineSeconds` so it can never wedge the Application (see PLATFORM-BUILD-NOTES finding 15)
- [ ] The Job's identity can read Agents and comment on PRs and nothing else
