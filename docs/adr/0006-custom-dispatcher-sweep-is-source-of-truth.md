# A custom Go Dispatcher, driven by a reconciliation sweep, owns the factory's logic

kagent has no trigger or webhook mechanism, and khook only reacts to Kubernetes events. The factory's real logic needs code no matter how events arrive:
- the label state machine (`ready-for-agent` → `agent-running` → pull request / `needs-info` / `ready-for-human`)
- Frontier and blocker checks
- the concurrency cap and de-duplication
- Protected Path checks and pushes
- tracking CI Rounds
- writing Run Artifacts

It therefore lives in one Go service with its own Postgres database, kept separate from kagent's so kagent upgrades never touch Run history.

The Dispatcher treats a periodic **sweep** of tracker state as the source of truth. Webhooks, when added, only reduce latency. Phase 1 polls only (every ~60s), because GitHub cannot reach a laptop cluster and nothing is exposed.

## Considered Options

- **Argo Events + Sensors:** rejected. It only handles event intake, and the logic would still need a service.
- **Webhook-only:** rejected. Webhook deliveries are dropped silently.
