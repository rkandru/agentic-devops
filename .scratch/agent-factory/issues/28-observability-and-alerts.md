# 28: Observability and alerts

**What to build:** The operator learns a Run is stuck, the sweep is failing or a callback is refused without reading logs.

From the roadmap: C7 (ticket 14 covers the dashboard and the Alloy path).

**Blocked by:** 14

**Status:** ready-for-agent

- [ ] The Dispatcher logs in a structured form with the Run id, Ticket and Session id on every line about a Run
- [ ] Metrics: Runs by state, sweep duration and errors, push callbacks accepted and refused, GitHub and kagent errors, time spent in `awaiting-ci`
- [ ] Alerts: a Run in one state longer than its limit, a sweep that has failed several times in a row, a callback refusal, the Dispatcher not sweeping
- [ ] Traces cover a Run from claim to finish, with prompt and response content off

Notes: today there are only `log.Printf` lines, plus the accepted-callback line added for ticket 13.
