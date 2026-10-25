# Roadmap: pending work, known gaps, production-grade items

Back to [README](README.md).

Sizes are rough: **S** up to a day, **M** about a week, **L** more than a week. Priorities: **P1** before the factory is trusted on anything beyond the sandbox repo, **P2** before wider or unattended use, **P3** when convenient. These are estimates made while documenting, not commitments.

## A. Pending tickets

| Ticket | Goal | Blocked by | Size | Prio | Notes |
|---|---|---|---|---|---|
| 14 telemetry and dashboard | Dispatcher + kagent traces/metrics through Alloy to Grafana Cloud, content capture off; a dashboard for Runs by state, label-to-PR time, CI Rounds per Run, needs-info rate, token spend per Run, merge rate, stored as code under `grafana/` | 13 (done live) | L | P1 | The Dispatcher emits no metrics or traces today (only `log.Printf`). Token spend per Run has no source for Codex ([live-findings.md](live-findings.md)); kagent telemetry is metrics only (`kagent-values.yaml`). Merge rate needs GitHub data (PR merged without human commits) |
| 15 live smoke test (Seam 2) | one command: create Ticket on `factory-sandbox`, label, wait for green ready PR by the App, check S3 artifacts and a Snapshot, clean up; non-zero exit with a clear reason | 07, 10, 12, 13 | M | P1 | It would also give the first live evidence for the unverified list: CI Rounds, needs-info, cancel, restart |
| 16 `talos-homelab` harness image, Contract, Coder | image with helm, kubeconform, yamllint, shellcheck (release binaries, since Alpine 3.22 lacks two), same result as CI; Contract with the same Protected Paths as CODEOWNERS; Coder `EgressPolicy` allowing the Helm chart repositories | 03, 06, 10 | M | P1 | `harness.image` is not read by Go, so the image is chosen by the `Harness` manifest. Contract must list `bootstrap/`, `talos/`, kagent, agentgateway, Cilium apps |
| 17 pilot go-live | opt in `talos-homelab`, run 10-15 real Tickets, measure ADR 0010 metrics (50% merged without human code changes, cost per merged PR, time label to PR, needs-info rate), write a results note | 14, 15, 16 | L (calendar time) | P1 | Phase 2 only after these are met |
| 18 continue a conversation | let a human carry on a finished Run's conversation; the result reaches the PR through the Dispatcher with limits, audit and Session lifetime | 13 | L | P2 | See below |

### Ticket 18: the trigger decision

| Option | How | Needs | Verdict in ticket |
|---|---|---|---|
| **A. GitHub comment** | a comment from an allowed person on the Ticket or its PR, starting with an agreed marker (e.g. `/agent`), is picked up by the sweep; the Dispatcher reopens the Run, sends the comment into the existing Session with the Run token | a comment reader for PRs as well as Tickets; an allow-list (collaborators or CODEOWNERS); a record of the last comment handled; tokens in every continuation Turn | **recommended first**: reuses polling, `SendTurn` and comment threads; auditable; authenticated by GitHub identity |
| **B. kagent UI chat** | the human just chats | a token valid for the whole conversation (the Coder did not trust a remembered one), detecting tasks the Dispatcher did not start (`ListTasks` vs recorded Turns), **authentication in front of the kagent UI** | rejected for now: the chat becomes a way to move code onto a branch with no auth in phase 1 |
| Today's fallback | comment on the Ticket and re-label `ready-for-agent`: a fresh Run from the branch head with the thread as context | nothing | works (used live for a merge-conflict fix) but loses the Coder's workspace and reasoning |

Other requirements recorded in the ticket: a transition to reopen a finished Run (`succeeded`, `handed-off`, `needs-info` are terminal, so `activeRun` refuses calls), `turn_started_at` and the concurrency cap applied to continuations, `transcript.txt` rewritten after each continuation Turn, the reaper measuring from last activity and skipping Sessions in progress, PR back to draft while the Coder works and ready again on green, a fallback to a fresh Run (with a Ticket comment) when the Session is gone or its Snapshot expired (14 days), and ADR 0005 updated (not reversed). Risks: a resumed Session can fail to resume (worker-slot leak, suspend timeouts), `succeeded` stops being final (reaper, labels, telemetry must tolerate it), parallel Runs touching the same files will conflict. Natural first continuation: an automatic "bring this branch up to date with main" Turn.

## B. Known gaps in the code and live runs

| # | Gap | Why it matters | Where | Size | Prio |
|---|---|---|---|---|---|
| B1 | A Ticket keeps `agent-running` after its Run succeeds | misleading board state; also keeps the Ticket in the per-sweep Hand-off listing until closed. Needs a decision on what label (if any) means "PR open" | `ci.go:72` | S | P1 |
| B2 | One bad Ticket (e.g. open blocker in another repo) fails the whole `ListTickets` for that label/repo | stalls the repo's Frontier and Hand-off completion | `github/forge.go:160-169` | S | P1 |
| B3 | Nothing times out while `awaiting-ci`; a never-reporting required check holds a slot for ever | silent stall | `ci.go`, `forge.go:405` | S | P1 |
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

## C. Production-grade work to consider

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
