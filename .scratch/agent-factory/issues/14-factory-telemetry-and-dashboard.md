# 14: Factory telemetry and dashboard

**What to build:** The operator can watch the factory in Grafana Cloud. Dispatcher and kagent traces and metrics go through Alloy, with content capture off. A factory dashboard shows the Pilot Repo metrics from ADR 0010:
- Runs by state
- time from label to pull request
- CI Rounds per Run
- `needs-info` rate
- token spend per Run
- merge rate (pull requests merged without human code changes)

**Blocked by:** 13

**Status:** ready-for-agent

- [ ] Dispatcher spans and metrics, and kagent GenAI spans, arrive in Grafana Cloud through Alloy
- [ ] Prompt and response content is not captured in telemetry
- [ ] The dashboard shows every metric listed above for the live Runs from ticket 13
- [ ] The dashboard is stored as code alongside the existing Grafana assets
