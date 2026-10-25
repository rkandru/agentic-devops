# Status and roadmap

Part of the Agent Factory docs ([README](README.md) has the overview). Section 1 is where each of tickets 01-18 stands and where the spec and tickets disagree with the code; section 2 is pending work, known gaps and production-grade items.

**Files covered:** none (no Go source). Section 1 draws on `.scratch/agent-factory/issues/NN-*.md` and `.scratch/agent-factory/spec.md`.

## Contents

- [1. Tickets 01-18: goal, status, where implemented](#1-tickets-01-18-goal-status-where-implemented): [Table](#table) · [Spec and ticket statements the code contradicts](#spec-and-ticket-statements-the-code-contradicts) · [Possible code defects found while reading](#possible-code-defects-found-while-reading)
- [2. Roadmap: pending work, known gaps, production-grade items](#2-roadmap-pending-work-known-gaps-production-grade-items): [A. Pending tickets](#a-pending-tickets) · [B. Known gaps in the code and live runs](#b-known-gaps-in-the-code-and-live-runs) · [C. Production-grade work to consider](#c-production-grade-work-to-consider) · [Where each gap is ticketed](#where-each-gap-is-ticketed)

## 1. Tickets 01-18: goal, status, where implemented

Source: `.scratch/agent-factory/issues/NN-*.md` and `.scratch/agent-factory/spec.md`. "Ticket status" is the status written in the ticket file; "Real status" is what the code and live notes show.

### Table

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
| 12 | CI Rounds and ready-for-review | done | done | `dispatcher/ci.go` | acts on first failing check; no time limit while awaiting CI (fix in PR #4, not merged) |
| 13 | Live happy path on the homelab | **ready-for-human**, all boxes unchecked | happy path ran live (operator); adapters, main, image, manifests, deploy script built | `github/`, `kagent/`, `postgres/`, `cmd/`, `Dockerfile`, `deploy/factory-dispatcher/`, `scripts/factory-dispatcher-deploy.sh` | ticket file never updated; dropped-callback recovery and external unreachability not shown |
| 14 | Factory telemetry and dashboard | ready-for-agent | not started | - | all |
| 15 | Live smoke test on the sandbox repo (Seam 2) | ready-for-agent | not started | - | all |
| 16 | `talos-homelab` Harness image, Contract, Coder | ready-for-agent | not started; harness image lacks helm/kubeconform | - | all |
| 17 | Pilot go-live on `talos-homelab` | ready-for-human | not started | - | blocked by 14, 15, 16 |
| 18 | Continue a conversation with the Coder | ready-for-human (trigger undecided) | not started | - | decision on trigger A vs B (see [roadmap](#a-pending-tickets)) |

Tickets 19-29 (in PR #5, not merged) group the roadmap's B and C items; see [Where each gap is ticketed](#where-each-gap-is-ticketed).

Ordering of the work in git: 01/02 (2026-10-22), 04 and 06 (10-23), 05, 07, 08, 10, 11 (10-24), 12, 09, adapters and deploy (10-25), then post-live fixes on 10-25: S3 exact hosts, named branches, Session names and reaper, readable transcripts, cap of 3, callback log line (commits from `48d1f84` on).

### Spec and ticket statements the code contradicts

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

### Possible code defects found while reading

Listed for triage; none was reproduced.

| Where | Observation |
|---|---|
| `github/forge.go:160-169` with `140-142` | `ListTickets` returns `nil, err` if any single Ticket errors (for example one open blocker in another repo), so one bad Ticket hides all Tickets of that label in that repo for that sweep, including Hand-off completion. `GetTicket` of such a Ticket also errors, which makes `operatorStopped` fail for its Run |
| `dispatcher/ci.go:25-28` and `github/forge.go:405` | no timeout while `awaiting-ci`: a mistyped `requiredChecks` name stays pending for ever and holds a concurrency slot; a broken Contract errors every sweep with no Hand-off. Fix for the missing timeout: PR #4 (branch `fix/ci-wait-timeout`), not merged |
| `dispatcher/ci.go:50` | the first failing required check triggers a CI Round without waiting for the others (ticket 12 known gap) |
| `dispatcher/dispatcher.go:187` | `claim` reports `claimed=true` even if `startRun` failed, so a failing start consumes cap room for that sweep (the Run is retried next sweep via `resumeClaim`) |
| `dispatcher/artifacts.go:37-52` | artifacts are written before the `FinishRun` guard; concurrent finishers (tool call vs sweep) would overwrite `result.json` and then fail (tool calls are not under the sweep mutex) |
| `kagent/runtime.go:159-178` | `TurnStatus` reads the newest listed task; right after `SendTurn` (returns immediately) a not-yet-listed new task would make the previous completed task look like an ended Turn. Not observed |
| `dispatcher/tools.go:81` | every `submit_changes` rewrites the PR body without the summary until the next `report_result` |
| `dispatcher/dispatcher.go:205` | a Ticket with both `ready-for-agent` and `agent-running` is accepted; harmless |
| `dispatcher/handoff.go` (never removes labels) | `needs-info` / `ready-for-human` survive a rerun, so a Ticket can carry `agent-running` and `needs-info` together |

## 2. Roadmap: pending work, known gaps, production-grade items

Sizes are rough: **S** up to a day, **M** about a week, **L** more than a week. Priorities: **P1** before the factory is trusted on anything beyond the sandbox repo, **P2** before wider or unattended use, **P3** when convenient. These are estimates made while documenting, not commitments.

### A. Pending tickets

| Ticket | Goal | Blocked by | Size | Prio | Notes |
|---|---|---|---|---|---|
| 14 telemetry and dashboard | Dispatcher + kagent traces/metrics through Alloy to Grafana Cloud, content capture off; a dashboard for Runs by state, label-to-PR time, CI Rounds per Run, needs-info rate, token spend per Run, merge rate, stored as code under `grafana/` | 13 (done live) | L | P1 | The Dispatcher emits no metrics or traces today (only `log.Printf`). Token spend per Run has no source for Codex ([ops-and-findings.md section 2](ops-and-findings.md#2-live-findings-what-was-verified-what-broke-what-to-remember)); kagent telemetry is metrics only (`kagent-values.yaml`). Merge rate needs GitHub data (PR merged without human commits) |
| 15 live smoke test (Seam 2) | one command: create Ticket on `factory-sandbox`, label, wait for green ready PR by the App, check S3 artifacts and a Snapshot, clean up; non-zero exit with a clear reason | 07, 10, 12, 13 | M | P1 | It would also give the first live evidence for the unverified list: CI Rounds, needs-info, cancel, restart |
| 16 `talos-homelab` harness image, Contract, Coder | image with helm, kubeconform, yamllint, shellcheck (release binaries, since Alpine 3.22 lacks two), same result as CI; Contract with the same Protected Paths as CODEOWNERS; Coder `EgressPolicy` allowing the Helm chart repositories | 03, 06, 10 | M | P1 | `harness.image` is not read by Go, so the image is chosen by the `Harness` manifest. Contract must list `bootstrap/`, `talos/`, kagent, agentgateway, Cilium apps |
| 17 pilot go-live | opt in `talos-homelab`, run 10-15 real Tickets, measure ADR 0010 metrics (50% merged without human code changes, cost per merged PR, time label to PR, needs-info rate), write a results note | 14, 15, 16 | L (calendar time) | P1 | Phase 2 only after these are met |
| 18 continue a conversation | let a human carry on a finished Run's conversation; the result reaches the PR through the Dispatcher with limits, audit and Session lifetime | 13 | L | P2 | See below |

#### Ticket 18: the trigger decision

| Option | How | Needs | Verdict in ticket |
|---|---|---|---|
| **A. GitHub comment** | a comment from an allowed person on the Ticket or its PR, starting with an agreed marker (e.g. `/agent`), is picked up by the sweep; the Dispatcher reopens the Run, sends the comment into the existing Session with the Run token | a comment reader for PRs as well as Tickets; an allow-list (collaborators or CODEOWNERS); a record of the last comment handled; tokens in every continuation Turn | **recommended first**: reuses polling, `SendTurn` and comment threads; auditable; authenticated by GitHub identity |
| **B. kagent UI chat** | the human just chats | a token valid for the whole conversation (the Coder did not trust a remembered one), detecting tasks the Dispatcher did not start (`ListTasks` vs recorded Turns), **authentication in front of the kagent UI** | rejected for now: the chat becomes a way to move code onto a branch with no auth in phase 1 |
| Today's fallback | comment on the Ticket and re-label `ready-for-agent`: a fresh Run from the branch head with the thread as context | nothing | works (used live for a merge-conflict fix) but loses the Coder's workspace and reasoning |

Other requirements recorded in the ticket: a transition to reopen a finished Run (`succeeded`, `handed-off`, `needs-info` are terminal, so `activeRun` refuses calls), `turn_started_at` and the concurrency cap applied to continuations, `transcript.txt` rewritten after each continuation Turn, the reaper measuring from last activity and skipping Sessions in progress, PR back to draft while the Coder works and ready again on green, a fallback to a fresh Run (with a Ticket comment) when the Session is gone or its Snapshot expired (14 days), and ADR 0005 updated (not reversed). Risks: a resumed Session can fail to resume (worker-slot leak, suspend timeouts), `succeeded` stops being final (reaper, labels, telemetry must tolerate it), parallel Runs touching the same files will conflict. Natural first continuation: an automatic "bring this branch up to date with main" Turn.

### B. Known gaps in the code and live runs

| # | Gap | Why it matters | Where | Size | Prio |
|---|---|---|---|---|---|
| B1 | A Ticket keeps `agent-running` after its Run succeeds | misleading board state; also keeps the Ticket in the per-sweep Hand-off listing until closed. Needs a decision on what label (if any) means "PR open" | `ci.go:72` | S | P1 |
| B2 | One bad Ticket (e.g. open blocker in another repo) fails the whole `ListTickets` for that label/repo | stalls the repo's Frontier and Hand-off completion | `github/forge.go:160-169` | S | P1 |
| B3 | Nothing times out while `awaiting-ci`; a never-reporting required check holds a slot for ever. **Fix in PR #4, not merged** (branch `fix/ci-wait-timeout`: new `CI_WAIT_LIMIT`, default 30m, hands the Ticket back as `ready-for-human`) | silent stall | `ci.go`, `forge.go:405` | S | P1 |
| B4 | The Dispatcher's own comments are fed back to the Coder in the first Turn | noise and wasted context; also lets refusal/Hand-off text steer the Coder | `turn.go:22-27` | S | P2 |
| B5 | Protected Path check on a merge of `main` also tests paths `main` changed | a merge-conflict follow-up is rejected if `main` touched a Protected Path since the base | `forge.go:265-285` | M | P2 |
| B6 | No automatic merge-conflict Turn | conflicts need a human comment + re-label | - | M | P2 |
| B7 | `submit_changes` requires `base_commit` to equal the Run base exactly | a Coder that sends the current branch head is refused | `tools.go:55` | S | P3 |
| B8 | `PushSubmission` does not receive the Run base, so it cannot check the bundle builds on it | a bundle on another repo commit that fast-forwards is accepted | `ports.go:69`, `forge.go:290` | S | P3 |
| B9 | No usage or spend data for Codex; the spec's third Run Limit (spend) does not exist | cost bounded only by the provider-side cap and active time | `config.go:22` | L | P2 |
| B10 | Harness image changes (`AGENTS.md`, skills, `rg`, helm/kubeconform) need a rebuild, a new digest and a redeploy; there is no automation or pin check | stale instructions in the sandbox | `deploy/factory-harness/` | S | P3 |
| B11 | `harness.image` in the Contract is parsed but unused and empty in the sandbox template | dead field that looks authoritative | `contract.go:21` | S | P3 |
| B12 | Label swap is two calls; one sweep that sees `agent-running` missing cancels the Run | rare spurious cancel; mitigated by add-before-remove | `forge.go:185`, `dispatcher.go:287` | M | P2 |
| B13 | Claims are sequential, each with several GitHub round trips | latency with many Frontier Tickets | `dispatcher.go:91-102` | S | P3 |
| B14 | Stale `needs-info` / `ready-for-human` label survives a rerun | confusing labels | `handoff.go` | S | P2 |
| B15 | Active time is per Turn, not cumulative across CI Rounds; the first failing check triggers a CI Round | a Run can exceed 60 min in total; premature CI Rounds | `dispatcher.go:338`, `ci.go:50` | S | P3 |
| B16 | No per-call deadline on kagent gRPC or S3 | a hung call blocks the sweep | `kagent/runtime.go` | S | P2 |
| B17 | Leaked kagent worker slot after a failed suspend is not detected | all new Sessions fail until `rollout restart deploy/kagent-default` | ticket 06 | M | P2 |
| B18 | Per-sweep GitHub cost grows with the number of Tickets labelled `agent-running`/`needs-info`/`ready-for-human` (2 reads each) | rate-limit pressure | `handoff.go:81-117` | M | P3 |
| B19 | Hand-applied cluster state not in git (metrics-server, spike Harness/Agent/EgressPolicy) | rebuild loses it | ticket 06 | S | P2 |
| B20 | Stale ticket files (07, 13) and root `README.md` | misleading status | `.scratch/`, `README.md` | S | P3 |
| B21 | SeaweedFS test image unpinned (`latest`) | flaky tests | `dispatchertest/s3.go:23` | S | P3 |
| B22 | `submit_changes` resets the PR body without the summary until `report_result` | brief inconsistency | `tools.go:81` | S | P3 |

### C. Production-grade work to consider

| # | Item | Rationale | Size | Prio |
|---|---|---|---|---|
| C1 | Authentication and authorisation in front of the kagent UI/API; define who may label `ready-for-agent`, comment, or steer | phase 1 has none (ADR 0009); anyone who can open the UI can chat with a Coder; GitHub triage rights already gate labelling | L | P1 |
| C2 | Run-token hygiene | tokens appear in the first Turn, the stored transcript and tool-call args; they die when the Run leaves `claimed`/`implementing`, but redacting them in `transcript.txt` and rotating on continuation (ticket 18) is cheap | S | P2 |
| C3 | Secrets management: External Secrets Operator, rotation, GitHub App key handling, no key in Helm release records (`kagent install --set` for the OpenAI key) | static Secrets from a local env file today | M | P1 |
| C4 | Dispatcher HA / leader election | one replica, `Recreate`, sweep mutex is per process; a second replica would double-claim except for the unique index. A Postgres advisory lock gives safe standby | M | P2 |
| C5 | Postgres backups and real migrations | schema is `CREATE/ALTER ... IF NOT EXISTS` at startup, shared Postgres has no backup documented; Run history and tokens live there | M | P1 |
| C6 | S3: region near the cluster (or another allowed region), versioning/encryption, access logging; lifecycle review | Sydney bucket causes 11-20 s persists and suspend timeouts; audit trail retention 180 days | S | P2 |
| C7 | Observability: structured logs, metrics (Runs by state, sweep duration/errors, callback accept/refuse, GitHub/kagent errors), traces, alerts (stuck Run, sweep failing, slot leak), dashboard | only `log.Printf` today; ticket 14 covers part | L | P1 |
| C8 | Rate limits, backoff and caching for GitHub and kagent APIs (ETags, conditional requests, secondary rate limit handling) | no retries; cost per sweep grows with Tickets | M | P2 |
| C9 | Retries and idempotency review of every write (comment dedupe is by exact text; pushes are non-forced; artifacts overwrite) | exactly-once claims are by construction, not tested under GitHub failures | M | P2 |
| C10 | CI for the Go code and image supply chain: `go vet`, `go test` (with `-race`) in GitHub Actions, build, vulnerability scan, SBOM, signing, digest bump automation | no CI runs the 1900-line test file today | M | P1 |
| C11 | Pinned base images and dependency policy | Dispatcher and harness bases are digest-pinned; test containers (`seaweedfs:latest`, `postgres:18-alpine`) are not; licence rule (MIT/Apache/BSD/PostgreSQL) is manual | S | P2 |
| C12 | Resource limits and capacity planning for kagent workers | one worker pod, 2 Gi, shared by up to 3 sandboxes; Dispatcher limit 512 Mi | M | P2 |
| C13 | Network policy validation with Hubble; keep policies in git with the Argo-owned file | missing/over-broad policies show as timeouts (S3 incident) | S | P2 |
| C14 | Disaster recovery / rebuild runbook | scripts rebuild kagent and the factory, but hand-applied pieces and ordering are spread over READMEs | M | P2 |
| C15 | End-to-end suite against a kind or real cluster (beyond ticket 15's single smoke test) | Seam 1 uses fakes for GitHub and kagent | L | P2 |
| C16 | Cost controls: dedicated OpenAI project with a hard spend limit (spec story 36), later LiteLLM per-Ticket budgets (ADR 0011) | the only spend bound today is active time plus the provider cap | S | P1 |
| C17 | Multi-repo and multi-Coder: per-repo Agent already supported by `FACTORY_REPOS`; needs per-repo Harness images, Contracts, egress policies, GitHub App installs, per-repo concurrency | pilot repo is `talos-homelab` | M | P3 |
| C18 | Upgrade path off kagent alpha: Kubernetes 1.37 requirement, field-number drift in the hand-written `SessionService` descriptors, A2A changes | alpha16 is pinned; ADR 0002 keeps the AgentRuntime seam so Jobs + agent-sandbox could replace kagent | L | P2 |
| C19 | Webhooks (GitHub App) to cut latency; sweep stays the source of truth | ADR 0006; polling is 60 s | M | P3 |
| C20 | Phase 2 items from ADR 0009: LiteLLM + agentgateway on the model path, ESO, GitOps delivery, concurrency 5, Specialists (Jenkins, Artifactory, Grafana) | not started | L | P3 |

Suggested order: B1-B3 and C10 first (small, high value), then tickets 15, 16, 14, 17, then C1/C3/C5/C7/C16 before widening beyond the pilot.


### Where each gap is ticketed

Tickets 19-29 (in pull request #5, not merged) group the B and C items above. Gap B3 has its own fix in pull request #4 (branch `fix/ci-wait-timeout`), not merged.

| Ticket | Gaps |
|---|---|
| 19 | B1, B4, B12, B14, B22 |
| 20 | B2, B13, B16, B18, C8, C9 |
| 21 | B5, B6, B7, B8 |
| 22 | B9, B15, C16 |
| 23 | B10, B11, B20, B21, C11 |
| 24 | B17, B19, C12, C13, C18 |
| 25 | C10 |
| 26 | C1, C2, C3 |
| 27 | C5, C6, C14 |
| 28 | C7 |
| 29 | C4, C15, C17, C19, C20 |
| (PR #4, not a ticket) | B3 |
