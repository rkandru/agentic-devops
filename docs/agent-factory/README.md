# Agent Factory: how it works

The Agent Factory takes a GitHub issue labelled `ready-for-agent` (a Ticket) and drives it to a ready-for-review pull request, or hands it back to a human. A Go service, the **Dispatcher**, polls GitHub, starts a **Coder** (Codex in a gVisor sandbox, run by kagent) per Ticket, receives the Coder's commits through two MCP tools, pushes them as a GitHub App, watches CI, and writes an audit trail to S3. The Coder never holds write credentials.

Vocabulary (Ticket, Run, Turn, CI Round, Run Result, Hand-off, Frontier, Blocking Edge, Protected Path, Factory Contract, ...) is defined in [GLOSSARY.md](../../GLOSSARY.md); it is not repeated here. Decisions are in [docs/adr/](../adr/) (0001-0011). The original design is [.scratch/agent-factory/spec.md](../../.scratch/agent-factory/spec.md) and the tickets are in [.scratch/agent-factory/issues/](../../.scratch/agent-factory/issues/).

**Truth order:** the code is what runs. Where spec, tickets and code disagree, the other docs say so (collected in [tickets-and-status.md](status-and-roadmap.md#spec-and-ticket-statements-the-code-contradicts)).

## Contents

| Doc | Read it to learn |
|---|---|
| [README.md](README.md) (this page) | What the Factory is, architecture, one Run end to end, Run states, current status, how to make a change |
| [dispatcher.md](dispatcher.md) | Every condition and decision of the Dispatcher's Go code, in seven sections: (1) Go primer, (2) `Serve`/`Wake`/`Sweep`, Frontier, Blocking Edges, concurrency cap, claim, crash-safe `startRun`, restart recovery, operator stop, active-time limit, first-Turn text, branch naming, config defaults, (3) ports (`ports.go`), Run states and every transition, Run Artifacts, Session reaper, Postgres columns, (4) `submit_changes` and `report_result`: order of checks, every error message, (5) awaiting-ci polling, CI Rounds, ready-on-green, needs-info / blocked / error Hand-offs, comment replay, (6) `factory-contract.yaml` parsing and the Protected Path matcher, (7) `main.go`, every env var, defaults, behaviour on bad config |
| [adapters-and-tests.md](adapters-and-tests.md) | The Forge on GitHub (App auth, issues, dependencies, git bundle push, PRs, checks); the AgentRuntime on kagent (A2A 1.0 over gRPC, Sessions, push-callback JWT, transcript renderer); SQL guards in the Store and the S3 ArtifactStore; the test fakes (Seam 1), how to add a test, test index by behaviour |
| [ops-and-findings.md](ops-and-findings.md) | Images, manifests, network policies, secrets, scripts, debugging a stuck Run; what was verified live vs only in tests; incidents and fixes |
| [status-and-roadmap.md](status-and-roadmap.md) | Tickets 01-18, status, contradictions between spec and code; pending tickets, known gaps, production-grade work (size, priority), and where each gap is ticketed |
| [deploy-to-a-new-environment.md](deploy-to-a-new-environment.md) | Standing the Factory up in another GitHub org, AWS account and cluster where kagent already runs: preflight, GitHub App and tokens, S3 and IAM, Artifactory images, secrets, Snapshots, deploy, smoke test, every hardcoded homelab value |

## Reading path

- New to Go: this page, then [dispatcher.md section 1](dispatcher.md#1-go-primer-for-this-repo) (the Go primer), then [dispatcher.md section 2](dispatcher.md#2-sweep-frontier-claim-recovery).
- Otherwise: this page, then [dispatcher.md](dispatcher.md).
- Then as needed: [adapters-and-tests.md](adapters-and-tests.md) for GitHub, kagent, Postgres, S3 and the tests; [ops-and-findings.md](ops-and-findings.md) for deploying and debugging; [status-and-roadmap.md](status-and-roadmap.md) for what is built and what is left.

## Architecture

```mermaid
flowchart LR
  subgraph GH["GitHub"]
    ISS["Issues, labels,<br/>native dependencies"]
    REPO["Repo: branches, PRs,<br/>check runs, contract file"]
  end
  subgraph FAC["namespace factory"]
    D["Dispatcher<br/>sweep + /mcp tools + /push receiver"]
  end
  subgraph AGE["namespace agentic"]
    PG[("Postgres<br/>db factory_dispatcher")]
  end
  subgraph KAG["namespaces kagent, ate-system"]
    KC["kagent controller :8083<br/>A2A gRPC + SessionService"]
    CODER["Coder Agent<br/>Codex harness in gVisor"]
  end
  S3[("S3 bucket<br/>factory-local/runs/<br/>factory-local/substrate/")]

  D -->|"REST, GraphQL, git push<br/>as GitHub App"| GH
  D -->|"SQL"| PG
  D -->|"gRPC: CreateSession, SendMessage,<br/>ListTasks, CancelTask"| KC
  KC -->|"HTTP POST /push/sessionId<br/>Bearer Ed25519 JWT"| D
  KC --> CODER
  CODER -->|"MCP: submit_changes,<br/>report_result"| D
  CODER -->|"git clone, read-only token<br/>injected at egress"| REPO
  D -->|"Put/Get Run Artifacts"| S3
  KC -.->|"Snapshots"| S3
```

Enforcement outside the Go code: Cilium network policies (default-deny egress; Argo CD owns `deploy/manifests/netpol-agentic.yaml`), kagent `EgressPolicy` for the sandbox, GitHub App permissions. See [ops-and-findings.md section 1](ops-and-findings.md#1-deploy-and-operate).

## One Run, end to end

```mermaid
sequenceDiagram
  autonumber
  actor H as Human
  participant GH as GitHub
  participant D as Dispatcher
  participant K as kagent
  participant C as Coder
  participant S as S3

  H->>GH: label Ticket ready-for-agent
  loop every 60 s, or woken by a push callback
    D->>GH: list Tickets labelled ready-for-agent (+ comments, blockers)
  end
  D->>GH: read factory-contract.yaml on default branch
  D->>D: insert Run (claimed), token, base commit
  D->>GH: ready-for-agent -> agent-running, pickup comment
  D->>K: CreateSession(request_id = Run id), SendMessage(first Turn + callback URL)
  K->>C: Turn: Run token, Ticket, base commit, checks
  C->>GH: git clone (read-only)
  C->>D: submit_changes(token, base, bundle)
  D->>GH: check Protected Paths, push branch, open DRAFT PR
  C->>D: report_result(done, submission_id)
  D->>D: Run -> awaiting-ci
  K-->>D: push callback (Turn completed) wakes sweep
  loop each sweep while awaiting-ci
    D->>GH: check runs of the submission head
  end
  alt a required check failed and CI Rounds remain
    D->>K: SendMessage(CI Round Turn with log tails)
    C->>D: submit_changes, report_result again
  else all required checks green
    D->>GH: mark PR ready for review
    D->>K: read transcript
    D->>S: transcript.txt, result.json, ci/after-round-N.json
    D->>D: Run -> succeeded
  end
```

Failure and Hand-off paths (needs_info, blocked, Turn ended with no result, limits, operator stop) are in the state diagram below and in [dispatcher.md section 5](dispatcher.md#5-ci-rounds-and-hand-offs).

## Run states

```mermaid
stateDiagram-v2
  [*] --> claimed: claim inserts the Run
  claimed --> implementing: startRun sends first Turn
  claimed --> cancelled: Ticket closed or label gone before Session started
  claimed --> handed_off: Contract unusable, repo de-opted, StartSession error
  implementing --> awaiting_ci: report_result done
  implementing --> needs_info: report_result needs_info
  implementing --> handed_off: blocked, Turn ended without result, Turn failed, active time exceeded
  implementing --> cancelled: agent-running removed or Ticket closed
  awaiting_ci --> implementing: required check failed, CI Round sent
  awaiting_ci --> succeeded: all required checks green, PR marked ready
  awaiting_ci --> handed_off: CI Rounds used up, CI Round Turn not sent
  awaiting_ci --> cancelled: agent-running removed or Ticket closed
  succeeded --> [*]
  needs_info --> [*]
  handed_off --> [*]
  cancelled --> [*]
```

State names in the database are `claimed`, `implementing`, `awaiting-ci`, `succeeded`, `needs-info`, `handed-off`, `cancelled` (`ports.go:185-201`). Labels the Dispatcher touches: `ready-for-agent`, `agent-running`, `needs-info`, `ready-for-human` (`config.go:6-11`).

| Run state at end | Ticket label after | Comment on Ticket |
|---|---|---|
| succeeded | `agent-running` stays (not removed; see [roadmap](status-and-roadmap.md#b-known-gaps-in-the-code-and-live-runs)) | none (the PR is the signal) |
| needs-info | `needs-info` | questions |
| handed-off | `ready-for-human` | why it stopped |
| cancelled | untouched | none |

## Where to look

| Component | Sub-doc | Source |
|---|---|---|
| Sweep loop, claim, restart recovery | [dispatcher.md section 2](dispatcher.md#2-sweep-frontier-claim-recovery) | `src/factory-dispatcher/dispatcher/dispatcher.go`, `config.go`, `branch.go`, `turn.go` |
| Ports and Run types | [dispatcher.md section 3](dispatcher.md#3-run-lifecycle-ports-and-store) | `dispatcher/ports.go`, `artifacts.go`, `reap.go` |
| Factory tools | [dispatcher.md section 4](dispatcher.md#4-factory-tools-submit_changes-and-report_result) | `dispatcher/tools.go` |
| CI Rounds, Hand-offs | [dispatcher.md section 5](dispatcher.md#5-ci-rounds-and-hand-offs) | `dispatcher/ci.go`, `handoff.go` |
| Factory Contract, Protected Paths | [dispatcher.md section 6](dispatcher.md#6-factory-contract-and-protected-paths) | `dispatcher/contract.go` |
| GitHub | [adapters-and-tests.md section 1](adapters-and-tests.md#1-github-adapter-forge) | `github/{app,client,git,forge}.go` |
| kagent | [adapters-and-tests.md section 2](adapters-and-tests.md#2-kagent-adapter-agentruntime) | `kagent/{runtime,sessions,push,transcript}.go` |
| Database, S3 | [adapters-and-tests.md section 3](adapters-and-tests.md#3-postgres-store-and-s3-artifactstore) | `postgres/store.go`, `s3store/store.go` |
| Process wiring | [dispatcher.md section 7](dispatcher.md#7-process-wiring-and-configuration) | `cmd/factory-dispatcher/{main,settings}.go` |
| Test fakes | [adapters-and-tests.md section 4](adapters-and-tests.md#4-testing-seam-1-the-fakes-and-the-test-index) | `dispatchertest/*.go`, `*_test.go` |
| Cluster, images, scripts | [ops-and-findings.md section 1](ops-and-findings.md#1-deploy-and-operate) | `deploy/`, `scripts/`, `src/factory-dispatcher/Dockerfile` |

## Current status (2026-10-25)

- **Built:** everything in the table above. `go build ./...` and `go vet ./...` pass.
- **Verified live** on the homelab (Talos-in-Docker, kagent 1.0.0-alpha16): claim and relabel, Session start, factory tools over MCP, draft PR authored by the App, CI watch and ready-on-green, S3 artifacts, native dependencies as Blocking Edges, three parallel Runs, branch reuse, merge-conflict follow-up via comment plus re-label, `DeleteSession`, push-JWT verification against the real JWKS.
- **Only tested in code (not seen live):** cancelling a still-working task, CI Rounds on a real failing check, needs_info/blocked from a real Coder, active-time cancellation, polling recovering a dropped callback, the session reaper, restart recovery, the Dispatcher port being unreachable from outside the cluster.
- **Not built:** telemetry and dashboard (ticket 14), live smoke script (15), `talos-homelab` Coder and Contract (16), pilot go-live (17), continuing a conversation (18; trigger undecided).

Details: [ops-and-findings.md section 2](ops-and-findings.md#2-live-findings-what-was-verified-what-broke-what-to-remember), [status-and-roadmap.md section 1](status-and-roadmap.md#1-tickets-01-18-goal-status-where-implemented), [status-and-roadmap.md section 2](status-and-roadmap.md#2-roadmap-pending-work-known-gaps-production-grade-items).

Roadmap in one paragraph: finish tickets 14-17 (observability, smoke test, pilot repo), fix known gaps (stale `agent-running` after success, the Dispatcher's own comments fed back to the Coder, a bad blocker poisoning a repo's listing, no timeout on awaiting-ci: fix in PR #4, not merged), then production hardening (auth in front of kagent, secret management, HA, backups, CI for the Go code, observability, rate limits). The sized table is in [status-and-roadmap.md section 2](status-and-roadmap.md#2-roadmap-pending-work-known-gaps-production-grade-items). Tickets 19-29 (PR #5, not merged) group these items; see [Where each gap is ticketed](status-and-roadmap.md#where-each-gap-is-ticketed).

## How to make a change

| You want to change | Edit | Test with |
|---|---|---|
| Which Tickets are picked, order, cap | `dispatcher/dispatcher.go` (`frontier`, `Sweep`, `claim`) | `dispatcher_test.go` tests on Frontier and cap |
| Text of the first Turn / CI Round Turn | `dispatcher/turn.go` | `TestCoderGetsEverythingInTheFirstTurn`, `TestFailingChecksSendACIRoundTurnInTheSameSession` |
| Branch naming | `dispatcher/branch.go` | `branch_test.go` |
| Defaults: limits, retention, default Protected Paths | `dispatcher/config.go` (`DefaultConfig`) | settings and dispatcher tests |
| A new env var | `cmd/factory-dispatcher/settings.go`, then `main.go`, then `deploy/factory-dispatcher/dispatcher.yaml` | `settings_test.go` |
| Tool validation or messages | `dispatcher/tools.go` | `TestInvalidResultsAreRejectedWithAnError` and neighbours |
| Protected Path rules, Contract schema | `dispatcher/contract.go` (and the template `deploy/factory-sandbox/factory-contract.yaml`) | the `Protected`/`Contract` tests |
| CI behaviour, Hand-off wording | `dispatcher/ci.go`, `handoff.go` | CI and Hand-off tests |
| What the Coder is told / its tools | `deploy/factory-dispatcher/coder.yaml` (system prompt), `deploy/factory-harness/AGENTS.md` (needs image rebuild) | live only |
| GitHub calls | `github/forge.go` | `github/forge_test.go` |
| kagent calls, callback verification | `kagent/runtime.go`, `push.go` | `kagent/runtime_test.go` |
| Transcript layout | `kagent/transcript.go` | `kagent/transcript_test.go` |
| DB schema | `postgres/store.go` `schema` constant (additive `ALTER ... IF NOT EXISTS` only) | any Seam 1 test |

Commands (run from `src/factory-dispatcher`):

```sh
go build ./... && go vet ./...
go test ./...                       # needs Docker (Postgres and SeaweedFS containers) and git
go test ./dispatcher -run TestFourth -v   # one test by name pattern
```

Build and deploy (details and prerequisites in [ops-and-findings.md section 1](ops-and-findings.md#1-deploy-and-operate)):

```sh
scripts/build-factory-dispatcher.sh              # prints ghcr.io/rkandru/factory-dispatcher@sha256:...
scripts/factory-dispatcher-deploy.sh <that ref>  # rerunnable; applies Dispatcher and Coder
```

Directing an AI agent: give it the section for the area plus the matching test file. Every behaviour change needs a Seam 1 test first (see [testing.md](adapters-and-tests.md#add-a-test)); tests assert only labels, comments, Turns, branches, PRs, artifacts and cancellations, never internal state.
