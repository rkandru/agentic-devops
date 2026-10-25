# Tickets 01-18: goal, status, where implemented

Back to [README](README.md). Source: `.scratch/agent-factory/issues/NN-*.md` and `.scratch/agent-factory/spec.md`. "Ticket status" is the status written in the ticket file; "Real status" is what the code and live notes show.

## Table

| # | Goal | Ticket status | Real status | Implemented in | Still open |
|---|---|---|---|---|---|
| 01 | Rebuildable kagent 1.0.0-alpha16 homelab: pinned install, S3 Snapshots, signed push, telemetry, secrets script, lifecycle rules | done (verified 2026-10-23) | done | `deploy/kagent-install/`, `scripts/install-kagent.sh`, `factory-secrets.sh`, `factory-s3-setup.sh`, `deploy/manifests/local-path-storage.yaml` | telemetry is metrics only (ticket 14) |
| 02 | GitHub App, read-only token, `factory-sandbox` repo | done | done | `scripts/factory-github-wizard.sh`, `factory-repo-setup.sh`, `deploy/factory-sandbox/` | read token is the operator's, not a machine user's (ADR 0003 note) |
| 03 | `talos-homelab` CI gate and CODEOWNERS | done | done (work lives in the other repo) | `talos-homelab` | a failing PR proven only locally (`test-check.sh`) |
| 04 | Dispatcher skeleton: ports, sweep, claim, Seam 1 harness | done | done | `dispatcher/dispatcher.go`, `ports.go`, `config.go`, `turn.go`, `dispatchertest/` | - |
| 05 | `submit_changes` and `report_result` -> draft PR | done | done; "done ends the Run" superseded by 12 | `dispatcher/tools.go` | `PushSubmission` cannot verify base (port lacks it) |
| 06 | Codex Coder spike in a kagent sandbox | done (accepted with unresolved items) | done | `deploy/factory-harness/`, `deploy/factory-spike/`, `scripts/factory-spike-coder.sh` | token-in-files grep unexplained; bucket far away; hand-applied metrics-server and spike resources; IAM policy typo |
| 07 | Run Artifacts in S3 | **ready-for-agent**, one box unchecked | code does write artifacts on hand-off and cancel (`handoff.go:54`, `dispatcher.go:333`); CI evidence is written too (`ci.go:102`) | `s3store/store.go`, `dispatcher/artifacts.go` | ticket file is stale; pin the SeaweedFS test image tag |
| 08 | Hand-offs: needs-info, blocked, missing result | done | done | `dispatcher/handoff.go`, `tools.go` | stale `needs-info` label not removed on rerun |
| 09 | Frontier, blockers, cap, restart recovery | done | done | `dispatcher.go` (`frontier`, `Sweep`, `startRun`, `reconcileRuns`), `handoff.go` (`completeHandOffs`) | cap assumes one process; per-Ticket `LatestRun` query each sweep |
| 10 | Factory Contract and Protected Paths | done | done | `dispatcher/contract.go`, `tools.go` | no `**` glob; Contract re-read each call |
| 11 | Run Limits and cancellation | done | done | `dispatcher.go` (`overActiveTime`, `cancelByOperator`) | limit is per Turn, not cumulative; silent cancel; spend limit not built |
| 12 | CI Rounds and ready-for-review | done | done | `dispatcher/ci.go` | acts on first failing check; no time limit while awaiting CI |
| 13 | Live happy path on the homelab | **ready-for-human**, all boxes unchecked | happy path ran live (operator); adapters, main, image, manifests, deploy script built | `github/`, `kagent/`, `postgres/`, `cmd/`, `Dockerfile`, `deploy/factory-dispatcher/`, `scripts/factory-dispatcher-deploy.sh` | ticket file never updated; dropped-callback recovery and external unreachability not shown |
| 14 | Factory telemetry and dashboard | ready-for-agent | not started | - | all |
| 15 | Live smoke test on the sandbox repo (Seam 2) | ready-for-agent | not started | - | all |
| 16 | `talos-homelab` Harness image, Contract, Coder | ready-for-agent | not started; harness image lacks helm/kubeconform | - | all |
| 17 | Pilot go-live on `talos-homelab` | ready-for-human | not started | - | blocked by 14, 15, 16 |
| 18 | Continue a conversation with the Coder | ready-for-human (trigger undecided) | not started | - | decision on trigger A vs B (see [roadmap](roadmap.md#a-pending-tickets)) |

Ordering of the work in git: 01/02 (2026-10-22), 04 and 06 (10-23), 05, 07, 08, 10, 11 (10-24), 12, 09, adapters and deploy (10-25), then post-live fixes on 10-25: S3 exact hosts, named branches, Session names and reaper, readable transcripts, cap of 3, callback log line (commits `48d1f84` ... `e07df43`).

## Spec and ticket statements the code contradicts

The code is the truth for what runs today.

| # | Statement | Where stated | What the code does |
|---|---|---|---|
| 1 | Branch `agent/<ticket>` | spec lines 19, 56, 151; tickets 05, 08 | `<type>/kagent-<n>[-<slug>]` (`branch.go:15`); `agent/<n>` only for Runs that predate it (`branch.go:62`) |
| 2 | Concurrency default 1; "concurrency above 1" out of scope | spec story 6, Out of Scope; ADR 0009 | code default 1 (`config.go:49`), but the manifest sets `MAX_CONCURRENT_RUNS=3` (`dispatcher.yaml:51-52`) and three Runs ran live |
| 3 | Run Limits include spend; the AgentRuntime reads "token usage" | spec "Dispatcher" section; GLOSSARY "Run Limits" | `RunLimits` has `ActiveTime` and `CIRounds` only (`config.go:22`); no usage on the port. Codex reports no usage anyway |
| 4 | "Every terminal transition writes Run Artifacts and posts exactly one Ticket comment" | spec, state machine | success and cancel post no comment (cancel silent by design, ticket 11); success also leaves the label unchanged |
| 5 | Run Result `done` ends the Run as succeeded | ticket 05 | `done` moves the Run to `awaiting-ci`; success happens only when required checks are green (ticket 12, `ci.go`) |
| 6 | A2A "through agentgateway" | spec "AgentRuntime" | direct gRPC to the kagent controller :8083 (`main.go`, `settings.go:63`); ADR 0009 says gateways are bypassed in phase 1 |
| 7 | Run Limits (active time, CI Rounds) are configuration | spec "Configuration" | fixed in `DefaultConfig`; no env var (`main.go:89-91`) |
| 8 | Contract declares the Harness image | spec "Factory Contract" | parsed, never used by the Dispatcher (`contract.go:21-23`); the image comes from the `Harness` manifest |
| 9 | Ticket 07 "Hand-off and cancelled Runs do not write artifacts" | ticket 07 (status `ready-for-agent`) | they do (`handoff.go:54` -> `record`; `dispatcher.go:333`); the unchecked box is stale |
| 10 | Ticket 13 status and unchecked boxes | ticket 13 | the live happy path ran; the ticket was not updated |
| 11 | Ticket 04: "`Serve` does its first sweep one interval after start" | ticket 04 | fixed in ticket 09: sweeps at start (`dispatcher.go:54`) |
| 12 | ADR 0003: Coder's token from "a machine user" | ADR 0003 body | superseded by its own 2026-10-22 phase 1 note (operator's fine-grained token) |
| 13 | Root `README.md` describes the platform as "planning" with Holmes as phase 1 | `README.md` | the factory (this tree) is not mentioned there |
| 14 | Spec user story 31: relabel `ready-for-agent` starts a fresh Run that "continues from the existing agent branch" | spec | true; but a stale `needs-info` or `ready-for-human` label stays on the Ticket |

Spec items that match the code: Protected Paths defaults (spec lists the Contract, workflows, CODEOWNERS), 60 minute / 3 CI Round defaults, 14/180 day lifecycle, draft PR then ready on green, one Run per Ticket via unique index, S3 key layout `runs/<repo>/<ticket>/<run-id>/` under `factory-local/`.

## Possible code defects found while reading

Listed for triage; none was reproduced.

| Where | Observation |
|---|---|
| `github/forge.go:160-169` with `140-142` | `ListTickets` returns `nil, err` if any single Ticket errors (for example one open blocker in another repo), so one bad Ticket hides all Tickets of that label in that repo for that sweep, including Hand-off completion. `GetTicket` of such a Ticket also errors, which makes `operatorStopped` fail for its Run |
| `dispatcher/ci.go:25-28` and `github/forge.go:405` | no timeout while `awaiting-ci`: a mistyped `requiredChecks` name stays pending for ever and holds a concurrency slot; a broken Contract errors every sweep with no Hand-off |
| `dispatcher/ci.go:50` | the first failing required check triggers a CI Round without waiting for the others (ticket 12 known gap) |
| `dispatcher/dispatcher.go:187` | `claim` reports `claimed=true` even if `startRun` failed, so a failing start consumes cap room for that sweep (the Run is retried next sweep via `resumeClaim`) |
| `dispatcher/artifacts.go:37-52` | artifacts are written before the `FinishRun` guard; concurrent finishers (tool call vs sweep) would overwrite `result.json` and then fail (tool calls are not under the sweep mutex) |
| `kagent/runtime.go:159-178` | `TurnStatus` reads the newest listed task; right after `SendTurn` (returns immediately) a not-yet-listed new task would make the previous completed task look like an ended Turn. Not observed |
| `dispatcher/tools.go:81` | every `submit_changes` rewrites the PR body without the summary until the next `report_result` |
| `dispatcher/dispatcher.go:205` | a Ticket with both `ready-for-agent` and `agent-running` is accepted; harmless |
| `dispatcher/handoff.go` (never removes labels) | `needs-info` / `ready-for-human` survive a rerun, so a Ticket can carry `agent-running` and `needs-info` together |
