# 13: Live happy path on the homelab

**What to build:** The first real end-to-end Run. It needs:
- **The real Forge adapter:** the GitHub App, including GitHub's native issue dependencies as Blocking Edges, and check status and logs. It must also implement `ReadFile` (the default branch, not a fixed `main`) and `SubmissionPaths` (every path any commit in the bundle touches after the base, renames off), which ticket 10 added to the port.
- **The real AgentRuntime adapter:** kagent A2A through agentgateway with no auth. Completion arrives by signed push callback and is confirmed by polling task state.
- **The factory tools** registered as the Coder's RemoteMCPServer, and allowed in its EgressPolicy.
- **The Dispatcher** deployed on the homelab by a rerunnable script, with its own database on the shared Postgres.

Labelling a `factory-sandbox` Ticket `ready-for-agent` produces a draft pull request authored by the GitHub App.

**Blocked by:** 05, 06, 12

**Status:** ready-for-human

- [ ] Labelling a trivial `factory-sandbox` Ticket yields `agent-running`, then a draft pull request from the GitHub App, then a Run that ends with a done Run Result
- [ ] Native issue dependencies on GitHub are honoured as Blocking Edges
- [ ] The push callback is received and its signature verified, and a dropped callback is recovered by polling
- [ ] The Dispatcher's port is not reachable from outside the cluster
- [ ] The deploy script can be rerun, and it is pinned

## Carried over from ticket 11

- `Forge.ReplaceLabel` should be atomic (one API call, or add before remove). The Dispatcher cancels a Run the first time it sees `agent-running` missing, so a remove-then-add window can kill a healthy Run.
- `Forge.GetTicket` must return closed Tickets with `Closed` set; `ListTickets` returns open ones only.
- `AgentRuntime.CancelSession` must cancel the A2A task of the Session's current Turn.

- Ticket 12 adds ports the real adapters must implement: `Forge.CheckRuns` (required GitHub check runs on a commit, with failing job log tails) and `AgentRuntime.SendTurn` (a later A2A message into the same Session). Marking the pull request ready is `UpsertPullRequest` with `Draft: false`.

## Progress

Built, with tests; none of it has run end to end yet:
- `src/factory-dispatcher/github/`: the Forge adapter (ticket 11's `ReplaceLabel`, `GetTicket` fixes included). Tested against a fake API and real local git remotes.
- `src/factory-dispatcher/kagent/`: the AgentRuntime adapter. kagent alpha16 serves **A2A 1.0 over gRPC** on :8083 (not JSON-RPC): `tenant` is `<ns>/<agent>`, `contextId` is the Session id, Sessions come from `kagent.api.v1.SessionService/CreateSession` (its `request_id` is the Run id, so it is idempotent), and push callbacks are Ed25519 JWTs checked against `<issuer>/.well-known/jwks.json` (a `token` in the push config is refused). Checked live against `snapshot-check`, including a real callback token. `CancelSession` of a *working* task is only tested against the fake.
- `cmd/factory-dispatcher/`: `main` and its env settings. `Dispatcher.Wake()` lets a verified callback start a sweep early.
- `Dockerfile` (digest-pinned bases, git inside), `scripts/build-factory-dispatcher.sh`, `deploy/factory-dispatcher/{dispatcher,coder}.yaml` and `scripts/factory-dispatcher-deploy.sh`. The manifests pass a server-side dry run.

Needs the human, in order:
1. `scripts/factory-secrets.sh` (the GitHub App Secret from the wizard).
2. `scripts/build-factory-dispatcher.sh`, then `scripts/factory-dispatcher-deploy.sh <digest>`.
3. Sync `deploy/manifests/netpol-agentic.yaml` (lets the Dispatcher reach the shared Postgres; Argo owns it).
4. Rebuild the harness image so its `AGENTS.md` mentions the factory tools. Until then the Coder's tool instructions are in the `coder` Agent's system prompt.
5. Label a `factory-sandbox` Ticket `ready-for-agent`, and check each acceptance item, including that the callback and the `/mcp` path really are allowed by the network policies (Hubble).

Known unknowns: which pods call `/mcp` (the ingress rule allows the `kagent` and `ate-system` namespaces), and the Coder's `harness.image` in the Factory Contract is still `""`.
