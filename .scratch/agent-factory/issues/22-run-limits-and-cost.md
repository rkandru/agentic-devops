# 22: Run limits and cost

**What to build:** The Run Limits in the spec all exist, and spend is bounded by more than the provider's cap.

From the roadmap: B9, B15, C16.

**Blocked by:** none

**Status:** ready-for-human (B9 needs a decision: where spend data comes from for the Codex harness)

- [ ] Spend per Run is known: either kagent reports usage for the Codex harness (today the usage metadata is null), or the Dispatcher reads it from the provider by a Run-scoped key or project
- [ ] A spend Run Limit stops a Run the way the active-time limit does, with a Hand-off comment saying so
- [ ] Active time is counted across a Run's Turns, not per Turn, so CI Rounds cannot take a Run past the limit in total
- [ ] A check that fails while others are still pending does not start a CI Round before CI has finished (or this is decided to be intended)
- [ ] The OpenAI key the Coder uses belongs to a dedicated project with a hard spend limit (spec story 36), checked by `scripts/factory-secrets.sh` or its docs

Notes: `config.go` has only ActiveTime, CIRounds and CIWait. ADR 0011 describes LiteLLM per-Ticket budgets as the later answer.
