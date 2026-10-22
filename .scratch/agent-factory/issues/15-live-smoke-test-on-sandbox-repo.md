# 15: Live smoke test on the sandbox repo

**What to build:** Seam 2, a rerunnable live smoke test of the whole loop on the homelab. It:
1. creates a trivial Ticket on `factory-sandbox` and labels it `ready-for-agent`
2. waits for a green, ready-for-review pull request from the GitHub App
3. checks that the Run Artifacts and a Snapshot exist in S3
4. cleans up the Ticket, branch and pull request

It is the acceptance check for the alpha16 risks in ADR 0002.

**Blocked by:** 07, 10, 12, 13

**Status:** ready-for-agent

- [ ] One command runs the smoke test end to end and exits non-zero on any failure, with a clear reason
- [ ] It asserts a ready-for-review pull request authored by the GitHub App, with green required checks
- [ ] It asserts that the Run Artifacts (transcript, Submission, Run Result) and a Snapshot are present in S3
- [ ] It leaves `factory-sandbox` clean afterwards and can be run repeatedly
