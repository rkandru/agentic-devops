# 20: Sweep resilience and API hygiene

**What to build:** One bad Ticket, a slow call or a busy repo cannot stall the sweep, and GitHub and kagent are called with the manners a production client needs.

From the roadmap: B2, B13, B16, B18, C8, C9.

**Blocked by:** none

**Status:** ready-for-agent

- [ ] A Ticket that cannot be read (for example blocked by an issue in another repo) is skipped with a log line and a one-time Ticket comment; the rest of the repo's Tickets are still listed, and Hand-off completion still runs
- [ ] Every kagent gRPC call, S3 call and GitHub request has a deadline, so a hung call fails the step instead of blocking the sweep
- [ ] GitHub calls retry with backoff on 5xx and on primary and secondary rate limits (honouring `Retry-After`), and use conditional requests (ETags) for the per-sweep reads
- [ ] The per-sweep GitHub cost no longer grows with the number of Tickets in `needs-info` or `ready-for-human` (read only what changed)
- [ ] Claims of several Tickets in one sweep do not each wait for the previous Ticket's GitHub round trips
- [ ] Every write is reviewed for repeats: comment de-duplication, non-forced pushes, artifact overwrites, each with a test that fails the call once and repeats it
