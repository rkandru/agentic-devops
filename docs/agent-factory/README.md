# Agent Factory: how it works

The Agent Factory takes a GitHub issue labelled `ready-for-agent` (a Ticket) and drives it to a ready-for-review pull request, or hands it back to a human. A Go service, the **Dispatcher**, polls GitHub, starts a **Coder** (Codex in a gVisor sandbox, run by kagent) per Ticket, receives the Coder's commits through two MCP tools, pushes them as a GitHub App, watches CI, and writes an audit trail to S3. The Coder never holds write credentials.

Vocabulary (Ticket, Run, Turn, CI Round, Run Result, Hand-off, Frontier, Blocking Edge, Protected Path, Factory Contract, ...) is defined in [GLOSSARY.md](../../GLOSSARY.md); it is not repeated here. Decisions are in [docs/adr/](../adr/) (0001-0011). The original design is [.scratch/agent-factory/spec.md](../../.scratch/agent-factory/spec.md) and the tickets are in [.scratch/agent-factory/issues/](../../.scratch/agent-factory/issues/).

**Truth order:** the code is what runs. Where spec, tickets and code disagree, the sub-docs say so (collected in [tickets-and-status.md](tickets-and-status.md#spec-and-ticket-statements-the-code-contradicts)).

Reading order if you are new to Go: [go-primer.md](go-primer.md), then this page, then [dispatcher-sweep-and-claim.md](dispatcher-sweep-and-claim.md).

## Contents

| Doc | Read it to learn |
|---|---|
| [go-primer.md](go-primer.md) | Just enough Go to read this repo: packages, ports (interfaces), errors, `context`, goroutines, mutexes, table tests, `go test` |
| [dispatcher-sweep-and-claim.md](dispatcher-sweep-and-claim.md) | `Serve`/`Wake`/`Sweep`, Frontier, Blocking Edges, concurrency cap, claim, crash-safe `startRun`, restart recovery, operator stop, active-time limit, first-Turn text, branch naming |
| [run-lifecycle-and-store.md](run-lifecycle-and-store.md) | The ports (`ports.go`), Run states and every transition, Run Artifacts, Session reaper, Postgres columns |
| [factory-tools.md](factory-tools.md) | `submit_changes` and `report_result`: order of checks, every error message |
| [ci-rounds-and-handoffs.md](ci-rounds-and-handoffs.md) | awaiting-ci polling, CI Rounds, ready-on-green, needs-info / blocked / error Hand-offs, comment replay |
| [factory-contract-and-protected-paths.md](factory-contract-and-protected-paths.md) | `factory-contract.yaml` parsing and the Protected Path matcher |
| [adapter-github.md](adapter-github.md) | The Forge on GitHub: App auth, issues, dependencies, git bundle push, PRs, checks |
| [adapter-kagent.md](adapter-kagent.md) | The AgentRuntime on kagent: A2A 1.0 over gRPC, Sessions, push-callback JWT, transcript renderer |
| [adapter-postgres-s3.md](adapter-postgres-s3.md) | SQL guards in the Store and the S3 ArtifactStore |
| [main-and-config.md](main-and-config.md) | `main.go`, every env var, defaults, behaviour on bad config |
| [testing.md](testing.md) | The fakes (Seam 1), how to add a test, test index by behaviour |
| [deploy-and-ops.md](deploy-and-ops.md) | Images, manifests, network policies, secrets, scripts, debugging a stuck Run |
| [live-findings.md](live-findings.md) | What was verified live vs only in tests; incidents and fixes |
| [tickets-and-status.md](tickets-and-status.md) | Tickets 01-18, status, contradictions between spec and code |
| [roadmap.md](roadmap.md) | Pending tickets, known gaps, production-grade work (size, priority) |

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

Enforcement outside the Go code: Cilium network policies (default-deny egress; Argo CD owns `deploy/manifests/netpol-agentic.yaml`), kagent `EgressPolicy` for the sandbox, GitHub App permissions. See [deploy-and-ops.md](deploy-and-ops.md).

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

Failure and Hand-off paths (needs_info, blocked, Turn ended with no result, limits, operator stop) are in the state diagram below and in [ci-rounds-and-handoffs.md](ci-rounds-and-handoffs.md).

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
| succeeded | `agent-running` stays (not removed; see [roadmap](roadmap.md#b-known-gaps-in-the-code-and-live-runs)) | none (the PR is the signal) |
| needs-info | `needs-info` | questions |
| handed-off | `ready-for-human` | why it stopped |
| cancelled | untouched | none |

## Where to look

| Component | Sub-doc | Source |
|---|---|---|
| Sweep loop, claim, restart recovery | [dispatcher-sweep-and-claim.md](dispatcher-sweep-and-claim.md) | `src/factory-dispatcher/dispatcher/dispatcher.go`, `config.go`, `branch.go`, `turn.go` |
| Ports and Run types | [run-lifecycle-and-store.md](run-lifecycle-and-store.md) | `dispatcher/ports.go`, `artifacts.go`, `reap.go` |
| Factory tools | [factory-tools.md](factory-tools.md) | `dispatcher/tools.go` |
| CI Rounds, Hand-offs | [ci-rounds-and-handoffs.md](ci-rounds-and-handoffs.md) | `dispatcher/ci.go`, `handoff.go` |
| Factory Contract, Protected Paths | [factory-contract-and-protected-paths.md](factory-contract-and-protected-paths.md) | `dispatcher/contract.go` |
| GitHub | [adapter-github.md](adapter-github.md) | `github/{app,client,git,forge}.go` |
| kagent | [adapter-kagent.md](adapter-kagent.md) | `kagent/{runtime,sessions,push,transcript}.go` |
| Database, S3 | [adapter-postgres-s3.md](adapter-postgres-s3.md) | `postgres/store.go`, `s3store/store.go` |
| Process wiring | [main-and-config.md](main-and-config.md) | `cmd/factory-dispatcher/{main,settings}.go` |
| Test fakes | [testing.md](testing.md) | `dispatchertest/*.go`, `*_test.go` |
| Cluster, images, scripts | [deploy-and-ops.md](deploy-and-ops.md) | `deploy/`, `scripts/`, `src/factory-dispatcher/Dockerfile` |

## Current status (2026-10-25, last commit `e07df43`)

- **Built:** everything in the table above. `go build ./...` and `go vet ./...` pass.
- **Verified live** on the homelab (Talos-in-Docker, kagent 1.0.0-alpha16): claim and relabel, Session start, factory tools over MCP, draft PR authored by the App, CI watch and ready-on-green, S3 artifacts, native dependencies as Blocking Edges, three parallel Runs, branch reuse, merge-conflict follow-up via comment plus re-label, `DeleteSession`, push-JWT verification against the real JWKS.
- **Only tested in code (not seen live):** cancelling a still-working task, CI Rounds on a real failing check, needs_info/blocked from a real Coder, active-time cancellation, polling recovering a dropped callback, the session reaper, restart recovery, the Dispatcher port being unreachable from outside the cluster.
- **Not built:** telemetry and dashboard (ticket 14), live smoke script (15), `talos-homelab` Coder and Contract (16), pilot go-live (17), continuing a conversation (18; trigger undecided).

Details: [live-findings.md](live-findings.md), [tickets-and-status.md](tickets-and-status.md), [roadmap.md](roadmap.md).

Roadmap in one paragraph: finish tickets 14-17 (observability, smoke test, pilot repo), fix known gaps (stale `agent-running` after success, the Dispatcher's own comments fed back to the Coder, a bad blocker poisoning a repo's listing, no timeout on awaiting-ci), then production hardening (auth in front of kagent, secret management, HA, backups, CI for the Go code, observability, rate limits). The sized table is in [roadmap.md](roadmap.md).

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

Build and deploy (details and prerequisites in [deploy-and-ops.md](deploy-and-ops.md)):

```sh
scripts/build-factory-dispatcher.sh              # prints ghcr.io/rkandru/factory-dispatcher@sha256:...
scripts/factory-dispatcher-deploy.sh <that ref>  # rerunnable; applies Dispatcher and Coder
```

Directing an AI agent: give it the sub-doc for the area plus the matching test file. Every behaviour change needs a Seam 1 test first (see [testing.md](testing.md#add-a-test)); tests assert only labels, comments, Turns, branches, PRs, artifacts and cancellations, never internal state.
