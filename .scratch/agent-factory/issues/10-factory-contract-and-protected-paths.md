# 10: Factory Contract and Protected Paths

**What to build:** Repos opt in through a Factory Contract, and the factory cannot rewrite itself or its host (ADR 0010). At claim time the Dispatcher reads the Factory Contract from the repo's default branch. A repo without one is never worked on. `submit_changes` rejects any Submission that touches a Protected Path (from the Factory Contract or the factory-wide defaults) and returns the refused paths. The Contract's checks are passed to the Coder in the first Turn.

**Blocked by:** 05

**Status:** ready-for-agent

- [x] A Ready Ticket on a repo with no Factory Contract is never claimed, and the reason is visible to the operator
- [x] A Submission touching a default Protected Path is rejected, with every refused path listed, and nothing is pushed
- [x] A Submission touching a Contract-declared Protected Path is rejected the same way
- [x] The first Turn includes the Contract's checks
