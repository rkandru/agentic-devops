# Dispatcher: all the Go logic

Part of the Agent Factory docs ([README](README.md) has the overview, diagrams and the "how to make a change" cheat sheet). This page holds every condition and decision of the Dispatcher's Go code as decision tables with `file:line` citations. Section 1 is a Go primer for readers who do not write Go.

**Files covered** (under `src/factory-dispatcher/`; each file is in exactly one section):
- Section 1: none (language concepts only)
- Section 2: `dispatcher/dispatcher.go`, `dispatcher/config.go`, `dispatcher/branch.go`, `dispatcher/turn.go`
- Section 3: `dispatcher/ports.go`, `dispatcher/artifacts.go`, `dispatcher/reap.go` (the SQL itself is in [adapters-and-tests.md section 3](adapters-and-tests.md#3-postgres-store-and-s3-artifactstore); this page explains the columns and states it stores)
- Section 4: `dispatcher/tools.go`
- Section 5: `dispatcher/ci.go`, `dispatcher/handoff.go` (`ciRoundTurn` in `turn.go` is described here)
- Section 6: `dispatcher/contract.go`
- Section 7: `cmd/factory-dispatcher/main.go`, `cmd/factory-dispatcher/settings.go`, `cmd/factory-dispatcher/settings_test.go`

Tests for the other files are indexed in [adapters-and-tests.md section 4](adapters-and-tests.md#4-testing-seam-1-the-fakes-and-the-test-index).

## Contents

- [1. Go primer for this repo](#1-go-primer-for-this-repo): [Layout](#layout) · [Ports (interfaces)](#ports-interfaces) · [Structs, methods, constructors](#structs-methods-constructors) · [Errors](#errors) · [`context.Context`](#contextcontext) · [Goroutines, channels, `select`](#goroutines-channels-select) · [Mutexes](#mutexes) · [Generics, closures, small syntax](#generics-closures-small-syntax) · [Tests](#tests) · [Reading a Go file top to bottom](#reading-a-go-file-top-to-bottom)
- [2. Sweep, Frontier, claim, recovery](#2-sweep-frontier-claim-recovery): [The loop (`Serve`, `Wake`, `Sweep`)](#the-loop-serve-wake-sweep) · [Frontier and Blocking Edges](#frontier-and-blocking-edges) · [Claim (`claim`, `dispatcher.go:159-188`)](#claim-claim-dispatchergo159-188) · [Restart and crash recovery](#restart-and-crash-recovery) · [`reconcileRuns` (`dispatcher.go:253-301`)](#reconcileruns-dispatchergo253-301) · [Branch naming (`branch.go`)](#branch-naming-branchgo) · [First Turn (`turn.go`)](#first-turn-turngo) · [Config (`config.go`)](#config-configgo)
- [3. Run lifecycle, ports and store](#3-run-lifecycle-ports-and-store): [Ports (`ports.go`)](#ports-portsgo) · [Run states](#run-states) · [Run Artifacts (`artifacts.go`)](#run-artifacts-artifactsgo) · [Session reaper (`reap.go`)](#session-reaper-reapgo) · [Postgres: `runs` columns](#postgres-runs-columns)
- [4. Factory tools: `submit_changes` and `report_result`](#4-factory-tools-submit_changes-and-report_result): [Common gate: `activeRun` (`tools.go:114-134`)](#common-gate-activerun-toolsgo114-134) · [`submit_changes(run_token, base_commit, bundle)` (`tools.go:50-91`)](#submit_changesrun_token-base_commit-bundle-toolsgo50-91) · [`report_result(run_token, status, summary, questions?, submission_id?)` (`tools.go:161-206`)](#report_resultrun_token-status-summary-questions-submission_id-toolsgo161-206) · [Failure/edge behaviour worth knowing](#failureedge-behaviour-worth-knowing) · [Pull request body (`pullRequestBody`, `tools.go:137-147`)](#pull-request-body-pullrequestbody-toolsgo137-147)
- [5. CI Rounds and Hand-offs](#5-ci-rounds-and-hand-offs): [Awaiting CI](#awaiting-ci) · [Hand-offs](#hand-offs)
- [6. Factory Contract and Protected Paths](#6-factory-contract-and-protected-paths): [Schema (`Contract`, `contract.go:19-32`)](#schema-contract-contractgo19-32) · [Parsing (`ParseContract`, `contract.go:42-61`)](#parsing-parsecontract-contractgo42-61) · [`LoadContract` (`contract.go:65-74`) and where it is called](#loadcontract-contractgo65-74-and-where-it-is-called) · [Protected Paths (`refusedPaths`, `contract.go:79-98`)](#protected-paths-refusedpaths-contractgo79-98)
- [7. Process wiring and configuration](#7-process-wiring-and-configuration): [What `main` does (`main.go:40-118`)](#what-main-does-maingo40-118) · [Environment variables (`settings.go:41-110`)](#environment-variables-settingsgo41-110) · [What happens with bad config](#what-happens-with-bad-config) · [Tests (`settings_test.go`)](#tests-settings_testgo)

## 1. Go primer for this repo

Just enough Go to read `src/factory-dispatcher/` with the sections below open beside it.

### Layout

| Go term | Meaning here |
|---|---|
| module | `go.mod`: name `github.com/rkandru/agentic-devops/src/factory-dispatcher`, Go 1.27.3, pinned dependencies |
| package | one directory = one package. `dispatcher` (logic), `github`, `kagent`, `postgres`, `s3store` (adapters), `dispatchertest` (fakes), `cmd/factory-dispatcher` (`main`) |
| exported | Capitalised names (`Sweep`, `Forge`) are visible to other packages; lowercase (`claim`, `startRun`) are private to the package |
| `_test.go` | test files, only built by `go test`. `package dispatcher_test` (note `_test`) means a test that uses the package from outside, like a caller |
| `internal` pieces | none; the adapters import `dispatcher` for the port types, never the reverse |

Dependency direction: `cmd` -> adapters -> `dispatcher`. `dispatcher` imports no adapter. That is what lets tests swap fakes in.

### Ports (interfaces)

An `interface` is a list of method signatures. Any type with those methods satisfies it, with no `implements` keyword. This repo calls the interfaces in `dispatcher/ports.go` "ports": `Forge`, `AgentRuntime`, `ArtifactStore`, `Store`, `Clock` (`ports.go:46,108,147,211,153`).

```go
var _ dispatcher.Forge = (*Forge)(nil)   // github/forge.go:42 - compile-time check "this type satisfies the port"
```

| Port | Real adapter | Fake (in `dispatchertest/`) |
|---|---|---|
| `Forge` | `github.Forge` | `FakeForge` (real git repos on disk) |
| `AgentRuntime` | `kagent.Runtime` | `ScriptedCoder` |
| `ArtifactStore` | `s3store.Store` | `MemStore`, `FailingStore` |
| `Store` | `postgres.Store` | real Postgres in a container (no fake) |
| `Clock` | `realClock` in `cmd/.../main.go:25` | `FakeClock` |

### Structs, methods, constructors

- `type Run struct { ID string; ... }` is a record. Fields are read as `run.State`.
- `func (d *Dispatcher) Sweep(ctx context.Context) error` is a method; `d` is the receiver (like `self`). `*Dispatcher` means a pointer: the method sees and may change the one shared object.
- `New(...)` functions are constructors by convention (`dispatcher.New`, `kagent.New`).
- Struct tags such as `` `json:"run_token"` `` (`tools.go:40`) tell the JSON codec the field name. `jsonschema:"..."` text becomes the tool's input description for the Coder.
- `const` blocks with typed strings (`RunClaimed RunState = "claimed"`, `ports.go:187`) act as enums.
- `switch { case cond: ... }` with no value is an if/else-if chain. `switch x { case a: }` compares `x`.

### Errors

Go has no exceptions. A function that can fail returns `error` as its last value.

```go
t, err := d.forge.GetTicket(ctx, repo, n)
if err != nil {
    return err            // pass it up; "nil" means success
}
```

| Idiom | Meaning |
|---|---|
| `fmt.Errorf("read ticket: %w", err)` | wrap `err` with context; `%w` keeps the original inside |
| `errors.Is(err, ErrNoContract)` | "is this error, or anything it wraps, that sentinel?" Sentinels are package variables like `ErrActiveRun` (`ports.go:208`) |
| `errors.Join(errs...)` | combine several errors into one; `nil` if the list is empty (`dispatcher.go:80,103`). `Sweep` keeps going after a failed step and reports all failures at the end |
| `errors.As(err, &pgErr)` | "is there an error of this type inside?" used for Postgres error codes (`postgres/store.go:70`) |
| `panic(...)` | crash; used only for impossible states (`randHex`) and in tests to simulate a process death |

An error returned from a **tool handler** (`submitChanges`, `reportResult`) is shown to the Coder as the tool's error text, so those messages are written for the Coder to act on.

### `context.Context`

First parameter of nearly every function that does I/O. It carries cancellation (and deadlines). When the process gets SIGTERM, `main` cancels the root context (`main.go:45`) and every in-flight call returns early. Nothing in the Dispatcher sets per-call timeouts on kagent or S3 calls; only the GitHub HTTP client (60 s) and JWKS client (15 s) have timeouts.

### Goroutines, channels, `select`

- `go f()` runs `f` concurrently. `main.go:100,104` start the HTTP server and the sweep loop this way.
- A channel (`chan struct{}`) passes values between goroutines. `Dispatcher.wake` has capacity 1: `Wake` does a non-blocking send (`select { case d.wake <- struct{}{}: default: }`, `dispatcher.go:38-43`), so many wake-ups before the next sweep merge into one.
- `select` waits on several channels and runs the first ready case: `Serve` waits on "context cancelled", "ticker fired", "wake requested" (`dispatcher.go:57-69`).
- `defer stop()` runs `stop` when the function returns (cleanup).

### Mutexes

`sync.Mutex` guards shared data. `d.sweeping.Lock(); defer d.sweeping.Unlock()` (`dispatcher.go:78-79`) means "only one sweep at a time in this process", which is what keeps the concurrency cap exact. Tool calls do **not** take this lock. Other mutexes: token cache in `github/app.go:32`, per-repo git lock `github/git.go:23`, `kagent.Runtime.agents` map, JWKS key cache.

### Generics, closures, small syntax

- `getAll[T any](...)` (`github/client.go:104`) is a generic function: works for any item type `T`.
- `func(...) {...}` inline functions are closures (used for `slices.SortFunc`, test helpers).
- `x, ok := m[key]` and `v, ok := value.(Type)` return a second boolean "found / is that type".
- `for _, t := range tickets` loops, ignoring the index.
- `_ = f()` discards a result on purpose.
- `[]string{...}` slice, `map[string]X` map, `*T` pointer, `&T{}` pointer to a new value.
- `append(a, b...)` adds all of `b`; `slices.ContainsFunc(list, fn)` is "any element matches".
- `max(a, b)` is a builtin; `cmp.Or(a, b, c)` returns the first non-zero (used to chain sort keys, `dispatcher.go:137`).

### Tests

Test functions are `func TestXxx(t *testing.T)` in `*_test.go`. `t.Fatal` stops the test, `t.Errorf` records a failure and continues, `t.Helper()` hides a helper from failure line numbers, `t.Cleanup(fn)` runs `fn` at the end.

**Table test:** a slice or map of cases looped over with `t.Run(name, func...)`. Examples: `TestPushCallbacksAreVerified` (`kagent/runtime_test.go:380`), `TestSettingsRejectBadInput` (`cmd/factory-dispatcher/settings_test.go:34`).

```sh
cd src/factory-dispatcher
go test ./...                              # everything; Docker must be running
go test ./dispatcher                       # one package
go test ./dispatcher -run CIRound -v       # tests whose name matches the regexp, verbose
go test ./... -count=1                     # skip the result cache
go vet ./...                               # static checks
```

`TestMain` (`dispatcher_test.go:23`) runs once per package: it starts a Postgres container before the tests and stops it after.

How Seam 1 tests are built: [adapters-and-tests.md section 4](adapters-and-tests.md#4-testing-seam-1-the-fakes-and-the-test-index).

### Reading a Go file top to bottom

1. `package` line, `import` block.
2. `const`/`var`/`type` declarations (data shapes and enums).
3. Functions; the exported ones first usually, helpers after.
4. In a function: `if err != nil { return ... }` lines are the failure branches; the rest is the main path. The sections below list each branch as a row in a decision table.

## 2. Sweep, Frontier, claim, recovery

### The loop (`Serve`, `Wake`, `Sweep`)

```mermaid
flowchart TD
  A["Serve starts"] --> B["Sweep once immediately"]
  B --> W{"wait for"}
  W -->|"ticker, every SweepInterval"| S["Sweep"]
  W -->|"Wake from a verified push callback"| S
  W -->|"context cancelled"| X["return ctx error"]
  S -->|"error: log sweep: ..., keep looping"| W
  S --> W
```

| Item | Behaviour | Where |
|---|---|---|
| `Serve` | Returns an error at once if `SweepInterval <= 0`. Otherwise sweeps at start (this is restart recovery), then on each tick or wake. A failed sweep is logged and retried at the next trigger. | `dispatcher.go:48-71` |
| `Wake` | Non-blocking send on a channel of capacity 1; any number of wakes before the next sweep merge into one. Called by the kagent push handler when a Turn has stopped. | `dispatcher.go:38-43` |
| Sweep mutex | `sweeping` serialises sweeps in one process, so the cap holds however sweeps are triggered. It does not protect against two Dispatcher processes (one replica is assumed, `deploy/factory-dispatcher/dispatcher.yaml:19`). | `dispatcher.go:24,78` |

#### Sweep order (`Sweep`, `dispatcher.go:77-104`)

| # | Step | If it errors |
|---|---|---|
| 1 | `reconcileRuns`: handle every unfinished Run (below) | error is collected, sweep continues |
| 2 | `completeHandOffs`: finish half-done Hand-offs ([ci-rounds-and-handoffs.md](#completing-hand-offs-after-a-crash)) | collected |
| 3 | `reapSessions`: delete old finished Sessions ([run-lifecycle-and-store.md](#session-reaper-reapgo)) | collected |
| 4 | `store.ActiveRuns`; `room = max(MaxConcurrentRuns, 1) - len(active)` | returns now with all errors |
| 5 | `room <= 0`: return (Frontier is not even listed) | - |
| 6 | `frontier`: build candidates | per-repo and per-Ticket errors collected |
| 7 | for each candidate in order, while `room > 0`: `claim`; `room--` only if it returned `claimed == true` | collected |

All errors are joined and returned together; steps 1-3 always run before claiming. `active` counts `claimed`, `implementing` **and** `awaiting-ci` Runs, so a Run waiting for CI holds a concurrency slot (`postgres/store.go:140-143`).

### Frontier and Blocking Edges

`frontier` (`dispatcher.go:113-141`):

| Condition | What happens | Where |
|---|---|---|
| For each repo in `Config.Repos` | `Forge.ListTickets(repo, "ready-for-agent")`; a list error skips that repo for this sweep | 116-121 |
| Ticket has `Closed` set | skipped | 123-125 |
| `blocked()` errors | Ticket skipped, error collected | 126-130 |
| `blocked()` true | Ticket skipped (waits) | 131 |
| otherwise | candidate | 132 |
| Ordering | `CreatedAt`, then `Number`, then `Repo` name (oldest first) | 136-139 |

`blocked` (`144-155`): for each number in `Ticket.BlockedBy`, `Forge.GetTicket`; the first blocker whose `Closed` is false means blocked. The GitHub adapter fills `BlockedBy` from the native `blocked_by` dependencies, already dropping closed ones; `blocked()` then re-checks each remaining blocker. A blocker in another repo makes the adapter return an error ([adapter-github.md](adapters-and-tests.md#methods)).

A Ticket becomes claimable on the first sweep after its last blocker is closed (test `TestReadyTicketWithAnOpenBlockerWaitsAndStartsOnTheFirstSweepAfterItCloses`, `dispatcher_test.go:1510`).

### Claim (`claim`, `dispatcher.go:159-188`)

Returns `(claimed bool, err error)`. `claimed` means "a Run now holds a slot". A refused Ticket or one another claim got to first returns `false`.

| Step | Condition | What happens | Line |
|---|---|---|---|
| 1 | `LoadContract` fails with `ErrNoContract` or `ErrInvalidContract` | `refuseToClaim`: log, post one explaining comment (skipped if an identical comment exists); Ticket stays `ready-for-agent`; `claimed=false` | 160-162, 237-249 |
| 1b | `LoadContract` fails otherwise (GitHub error) | returned as error, retried next sweep, no comment | 238-240 |
| 2 | `store.LatestRun` finds an earlier Run of this Ticket | branch = that Run's branch (`agentBranch(prev)`) | 166-169 |
| 2b | no earlier Run | branch = `branchName(t)` (new name) | 165 |
| 2c | `LatestRun` error other than `ErrUnknownRun` | return error | 170-171 |
| 3 | `Forge.BranchHead(branch)` exists | base commit = that head (rerun continues the work) | 173 |
| 3b | branch missing | base commit = `DefaultBranchHead` | 174-176 |
| 4 | build `Run{ID: "run-"+12 hex, Token: 48 hex, BaseCommit, Branch}`; `store.CreateRun` | inserts state `claimed` | 180-181 |
| 4b | `CreateRun` returns `ErrActiveRun` (partial unique index) | `claimed=false`, no error: another claim holds the Ticket | 182-184 |
| 5 | otherwise | `return true, startRun(...)`: slot is counted even if `startRun` fails | 187 |

`ErrActiveRun` comes from the index `runs_one_unfinished_per_ticket` ([adapters-and-tests.md section 3](adapters-and-tests.md#3-postgres-store-and-s3-artifactstore)). It is the backstop: the sweep mutex already prevents double claims inside one process.

#### `startRun`: the second half of a claim (`dispatcher.go:200-233`)

Built so it can be repeated after a crash: each step first looks at the tracker.

| # | Condition | What happens | Line |
|---|---|---|---|
| 1 | `GetTicket` errors | return error (Run stays `claimed`) | 201-204 |
| 2 | Ticket closed, or has neither `ready-for-agent` nor `agent-running` | operator took it back: `record(cancelled)` with summary "removed agent-running or closed the Ticket before the Run's Session started", transcript text "no Session was started" | 205-210 |
| 3 | Ticket has `ready-for-agent` | `ReplaceLabel(ready-for-agent -> agent-running)` | 211-215 |
| 4 | no comment equal to `Run <id> has picked up this Ticket.` | post it | 216-220 |
| 5 | `LoadContract` fails with no/invalid Contract | `handOffError` ("The Factory Contract is not usable: ...") | 221-225 |
| 5b | `LoadContract` other error | return error | 226 |
| 6 | `StartSession(agent, run.ID, sessionName, firstTurn)` fails | `handOffError` ("The Session could not be started: ...") | 228-231 |
| 7 | success | `store.SetImplementing(run, sessionID, now)`: Run is `implementing`, `turn_started_at = now` | 232 |

Session name (shown in the kagent UI): `<repo>#<n> <runId>` (`dispatcher.go:192`).

### Restart and crash recovery

`Serve` sweeps at start. Anything cut short is finished by the same code paths:

| Process died... | Left behind | Fixed by |
|---|---|---|
| after `CreateRun`, before relabel | Run `claimed`, no Session; Ticket `ready-for-agent` | sweep 1: `reconcileRuns` sees `SessionID == ""` -> `resumeClaim` -> `startRun` repeats steps 3-7 (`dispatcher.go:261-266`, `304-311`) |
| after relabel, before comment | `agent-running`, no pickup comment | `startRun` skips step 3, posts the comment |
| after comment, before `StartSession` | same | `startRun` calls `StartSession` |
| after `StartSession`, before `SetImplementing` | Session exists in kagent, Dispatcher forgot its id | `StartSession` is idempotent per Run id; kagent returns the existing Session without a second Turn ([adapter-kagent.md](adapters-and-tests.md#startsession-idempotency-important-for-recovery)) |
| mid Turn | Run `implementing` in the DB | normal `TurnStatus` polling resumes |
| while `awaiting-ci` | Run `awaiting-ci` in the DB | `reconcileAwaitingCI` resumes |
| after `StartCIRound`, before `SendTurn` | Run `implementing` on a Turn nobody is working | `TurnStatus` shows the old task ended -> handed off "Turn ended without a valid Run Result" (not re-sent) |
| after `FinishRun`, before relabel/comment | Run finished, Ticket still `agent-running` | `completeHandOffs` |

`resumeClaim` also handles a repo that has since been removed from `FACTORY_REPOS`: `handOffError("Its repo is no longer opted in to the factory.")` (`dispatcher.go:310`).

Tests: `TestRunClaimedBeforeItsFirstTurnWasSentIsResumedAfterARestartWithoutDuplicates` (1604, four crash points), `TestRunInFlightWhenTheDispatcherRestartsCarriesOnToCompletionWithoutDuplicates` (1632), `TestRunWaitingOnCIIsWatchedAgainAfterARestart` (1675), `TestCrashBetweenStartingACIRoundAndSendingItsTurnDoesNotStrandTheRun` (1690).

### `reconcileRuns` (`dispatcher.go:253-301`)

For every unfinished Run, in `created_at` order:

| Condition | What happens | Line |
|---|---|---|
| `SessionID == ""` | `resumeClaim` | 261-266 |
| state `awaiting-ci` | `reconcileAwaitingCI` (no active-time limit applies) | 268-273 |
| else: `operatorStopped` (Ticket closed or lacks `agent-running`) | `cancelByOperator` | 277,287-288 |
| `GetTicket` failed | error collected, checks continue | 278-280 |
| `TurnStatus` failed and not stopped | error collected, Run skipped this sweep | 281-285 |
| Turn `working` and `overActiveTime` | `cancelOverLimit` | 289-290 |
| Turn `ended` | `handOffError("Its Turn ended without a valid Run Result.")` | 291-292 |
| Turn `failed` | `handOffError("Its Turn ended in an error: <err>")` | 293-294 |
| Turn `working`, within limit | nothing | - |

Why `ended` means "no result": a Run that reported a Result has already left `implementing` (to `awaiting-ci` or a terminal state) inside the tool call, so a Run still `implementing` whose Turn ended never reported.

#### Operator stop and limits

| Function | Behaviour | Line |
|---|---|---|
| `operatorStopped` | `GetTicket`; true if `Closed` or no `agent-running` label | 315-321 |
| `cancelByOperator` | `CancelSession` (error aborts, retried next sweep); `Transcript` (on error stores text "transcript unavailable: ..."); `record(cancelled)` with `result.json` status `cancelled`. Writes **nothing** to the Ticket. | 325-334 |
| `overActiveTime` | true if `ActiveTime > 0`, `TurnStartedAt` set, and `now - TurnStartedAt > ActiveTime` (strictly greater) | 338-341 |
| `cancelOverLimit` | `CancelSession`, then `handOffError("Its Turn passed the Run Limit of N minutes of active time and was cancelled.")` | 345-351 |

Notes:
- Active time is per Turn, from when that Turn was sent. A CI Round resets it (`StartCIRound` sets `turn_started_at`); time in `awaiting-ci` is never counted.
- Re-labelling a running Ticket `ready-for-agent` counts as removing `agent-running`: the Run is cancelled, and in the same sweep the Ticket is claimed again as a fresh Run on the same branch (test at `dispatcher_test.go:349`).
- The first sweep that sees `agent-running` missing cancels. The GitHub adapter adds the new label before removing the old to avoid a false cancel ([adapters-and-tests.md section 1](adapters-and-tests.md#1-github-adapter-forge)).
- The spec's third Run Limit, spend, is not implemented anywhere in code (`RunLimits` has only `ActiveTime` and `CIRounds`, `config.go:22-25`).

### Branch naming (`branch.go`)

`<type>/kagent-<n>[-<slug>]` (`branchName`, line 15).

| Rule | Detail | Line |
|---|---|---|
| type | label `bug` -> `bugfix`; else `enhancement` -> `feat`; else `documentation` -> `docs`; else `chore` (first match in that order) | 23-33 |
| slug | lowercase title; only `a-z0-9` kept, any other run of characters becomes one `-`; leading/trailing dashes trimmed; empty slug means no suffix | 37-58 |
| slug length | max 40; if longer, cut at 40 and then back to the last `-` only if that dash is past position 20 | 9,50-56 |
| stored | named once at the first Run, saved in `runs.branch`; later Runs of the Ticket reuse it even if the title or labels change | `dispatcher.go:165-169` |
| legacy | Run with empty branch (before this feature) uses `agent/<n>` | 62-67 |

Tests: `TestBranchName`, `TestAgentBranchFallsBackForRunsFromBeforeNamedBranches` (`branch_test.go:5,27`), `TestRerunKeepsTheFirstRunsBranchWhenTheTicketIsRetitledAndRelabelled` (`dispatcher_test.go:917`).

### First Turn (`turn.go`)

Kagent prompts are static per Agent, so everything Run-specific is in the message (`firstTurn`, line 11):

```
Run token: <48 hex>
Repository: <owner/name>
Ticket: #<n> <title>
Base commit: <sha>
Run Limits: <N> minutes of active time, <M> CI Rounds.

Setup commands (run once after cloning):      <- only if Contract.setup non-empty
- `cmd`
Checks (run and pass these before submitting): <- only if Contract.checks non-empty
- `cmd`

## Ticket body

<body>

## Comments                                    <- only if there are comments
### <author>

<comment body>
```

- Comments include **all** comments, including the Dispatcher's own earlier ones (pickup, Hand-off, "will not work" comments). That is noise for the Coder ([roadmap](status-and-roadmap.md#b-known-gaps-in-the-code-and-live-runs)).
- The Run token is in the Turn text, so it is also in the stored transcript (`transcript.txt`). A token only works while its Run is `claimed` or `implementing` ([section 4](#4-factory-tools-submit_changes-and-report_result)).
- `ciRoundTurn` (line 44) builds the CI Round message: see [ci-rounds-and-handoffs.md](#ci-round-turn-text).
- Tests: `TestCoderGetsEverythingInTheFirstTurn` (228), `TestFirstTurnCarriesTheConfiguredRunLimits` (264), `TestFirstTurnIncludesTheFactoryContractChecks` (999).

### Config (`config.go`)

| Field | Default (`DefaultConfig`, line 46) | Settable from env? | Notes |
|---|---|---|---|
| `Repos []RepoConfig{Name, Agent}` | none | `FACTORY_REPOS` | `Agent` is the kagent Agent name in namespace `KAGENT_NAMESPACE` |
| `SweepInterval` | 60 s | `SWEEP_INTERVAL` | |
| `Limits.ActiveTime` | 60 min | **no** | change in code; 0 disables |
| `Limits.CIRounds` | 3 | **no** | change in code |
| `MaxConcurrentRuns` | 1 (manifest sets 3) | `MAX_CONCURRENT_RUNS` | below 1 is treated as 1 in `Sweep` |
| `SessionRetention` | 168 h | `SESSION_RETENTION` | 0 keeps Sessions for ever |
| `ProtectedPaths` | `factory-contract.yaml`, `.github/workflows/`, `.github/CODEOWNERS` | **no** | `ContractPath` constant in `contract.go:16` |

Labels (`config.go:6-11`): `ready-for-agent`, `agent-running`, `needs-info`, `ready-for-human`. Env wiring: [section 7](#7-process-wiring-and-configuration).

## 3. Run lifecycle, ports and store

### Ports (`ports.go`)

The Dispatcher touches the outside world only through these interfaces ([go-primer.md](#ports-interfaces)).

#### `Forge` (`ports.go:46-78`)

Real adapter: [adapters-and-tests.md section 1](adapters-and-tests.md#1-github-adapter-forge).

| Method | Contract |
|---|---|
| `ListTickets(repo, label)` | open Tickets carrying `label`, with comments and `BlockedBy` |
| `GetTicket(repo, n)` | one Ticket, open or closed (`Closed` tells) |
| `ReplaceLabel(repo, n, remove, add)` | swap labels |
| `Comment(repo, n, body)` | post a comment |
| `DefaultBranchHead(repo)` / `BranchHead(repo, branch)` | commit to start from / head of a branch and whether it exists |
| `ReadFile(repo, path)` | file on the default branch, `ok=false` if missing |
| `SubmissionPaths(repo, base, bundle)` | every path any commit in the bundle touches after `base` (adds, edits, deletes, both ends of renames, paths a later commit puts back) |
| `PushSubmission(repo, branch, bundle)` | apply the bundle's HEAD to `branch` (create or fast-forward); returns new head |
| `UpsertPullRequest(pr)` | open the PR for `pr.Head`, or update title, body and draft state; fills `Number`, `URL` |
| `CheckRuns(repo, commit, names)` | state of each named check in order of `names`; unreported = pending; failed carries a log tail |

`PushSubmission` does not receive the Run's base commit, so the real adapter cannot check the bundle builds on it (only the earlier `SubmissionPaths(base, ...)` call uses it).

#### `AgentRuntime` (`ports.go:108-126`)

Real adapter: [adapters-and-tests.md section 2](adapters-and-tests.md#2-kagent-adapter-agentruntime).

| Method | Contract |
|---|---|
| `StartSession(agent, runID, name, firstTurn)` | create Session and send the first Turn; **idempotent per `runID`** (repeat returns the Session, sends nothing) |
| `TurnStatus(sessionID)` | `working`, `ended` (finished, with or without a Run Result), or `failed` (+ error text) |
| `SendTurn(sessionID, turn)` | later Turn into the same Session (CI Round) |
| `CancelSession(sessionID)` | cancel the current Turn's task |
| `Transcript(sessionID)` | conversation as text |
| `DeleteSession(sessionID)` | delete; an already-gone Session is not an error |

The spec also wanted "token usage" on this port. It is not there (see [roadmap](status-and-roadmap.md#2-roadmap-pending-work-known-gaps-production-grade-items)).

#### `ArtifactStore`, `Clock`, `Store`

| Port | Methods | Real |
|---|---|---|
| `ArtifactStore` (147) | `Put(key, data)`, `Get(key)`; only the Dispatcher writes | `s3store.Store` |
| `Clock` (153) | `Now()`, `NewTicker(d)` (channel + stop func) | `realClock` in `main.go` |
| `Store` (211-240) | `CreateRun`, `SetImplementing`, `AwaitCI`, `StartCIRound`, `ActiveRuns`, `LatestRun`, `RunByToken`, `AddSubmission`, `Submission`, `FinishRun`, `RunsToReap`, `MarkSessionDeleted` | `postgres.Store` |

Errors: `ErrActiveRun` (a second unfinished Run for a Ticket), `ErrUnknownRun`, `ErrUnknownSubmission` (`ports.go:208,252-253`).

#### Types

| Type | Meaning |
|---|---|
| `Ticket` (19) | repo, number, title, body, labels, `Closed`, `CreatedAt`, comments, `BlockedBy []int` (same-repo open blockers) |
| `Comment` (13) | `Author`, `Body` |
| `Run` (160) | one attempt; fields map to DB columns below |
| `Submission` (243) | `ID`, `RunID`, `Head` (pushed commit), `PullRequestURL` |
| `PullRequest` (97) | repo, number, URL, head branch, title, body, draft |
| `CheckResult` (90) | name, state `pending/passed/failed`, `LogTail` |
| `TurnStatus` (141) | state + error |

### Run states

| State | Entered by | Left by | Active? (`RunState.Active`, line 204) | Counts toward cap (`ActiveRuns`) |
|---|---|---|---|---|
| `claimed` | `claim` -> `CreateRun` | `startRun` | yes (accepts tool calls) | yes |
| `implementing` | `SetImplementing` (first Turn sent), `StartCIRound` | `AwaitCI`, `FinishRun` | yes | yes |
| `awaiting-ci` | `AwaitCI` (done reported) | `StartCIRound`, `FinishRun` | **no** (tools reply "finished or is waiting on CI") | yes |
| `succeeded` | `ciPassed` | - | no | no |
| `needs-info` | `reportResult` needs_info | - | no | no |
| `handed-off` | any `handOff` | - | no | no |
| `cancelled` | operator stop, or claim cancelled early | - | no | no |

Transitions with trigger and code:

| From -> To | Trigger | Code |
|---|---|---|
| (new) -> claimed | Ticket from Frontier under the cap | `dispatcher.go:181` |
| claimed -> implementing | first Turn sent | `dispatcher.go:232` |
| claimed -> cancelled | Ticket gone/closed before Session started | `dispatcher.go:205-210` |
| claimed -> handed-off | Contract unusable; repo de-opted; `StartSession` failed | `dispatcher.go:224,230,310` |
| implementing -> awaiting-ci | `report_result` status done with valid Submission | `tools.go:202` |
| implementing -> needs-info | `report_result` needs_info | `tools.go:172-181` |
| implementing -> handed-off | `report_result` blocked; Turn ended / failed; active time exceeded | `tools.go:175`, `dispatcher.go:289-294` |
| implementing -> cancelled | `agent-running` removed or Ticket closed | `dispatcher.go:287-288` |
| awaiting-ci -> implementing | a required check failed and `CIRounds < limit` | `ci.go:92` |
| awaiting-ci -> succeeded | all required checks passed | `ci.go:59-73` |
| awaiting-ci -> handed-off | failed with CI Rounds used up; CI Round Turn not sent | `ci.go:82-89,95-97` |
| awaiting-ci -> cancelled | operator stop | `ci.go:22-24` |

`FinishRun` only updates a row still in `claimed/implementing/awaiting-ci`; otherwise it errors "unknown or already finished" (`postgres/store.go:200-211`).

### Run Artifacts (`artifacts.go`)

Key = `S3_PREFIX` (default `factory-local/`) + `runs/<owner>/<repo>/<ticket>/<runId>/` (`runPrefix`, line 10).

| Object | Written by | When |
|---|---|---|
| `transcript.txt` | `record` | every terminal transition (success, hand-off, cancel) |
| `result.json` | `record` | same. Fields: `status` (`done`, `needs_info`, `blocked`, `error`, `cancelled`), `summary`, `questions`, `submission_id`, `handoff_comment` |
| `submissions/<sub-id>.bundle` | `submit_changes` (`tools.go:72`) | before anything is pushed |
| `ci/after-round-<N>.json` | `storeCIEvidence` (`ci.go:102-108`) | when CI is conclusive (failed or passed); `N` = CI Rounds started so far |

| Function | Behaviour | Line |
|---|---|---|
| `finish(run, state, result)` | reads `Transcript` (error aborts, Run stays active and is retried), then `record` | 28-34 |
| `record(run, state, result, transcript)` | writes `transcript.txt`, then `result.json`, **then** `FinishRun`. A failed write leaves the Run active; repeating overwrites. This is why a Run is never finished without its audit trail. | 37-52 |

`finish` is used by `ciPassed`. Hand-offs and cancels call `record` directly with a placeholder transcript if the runtime cannot supply one (so a broken runtime cannot block a Hand-off). Tests: `TestRunDoesNotEndWithoutItsArtifacts` (705), `TestSucceededRunLeavesItsArtifactsUnderItsPrefix` (649).

Observation: `record` writes artifacts before the `FinishRun` guard, so if two code paths ever finish the same Run, the second overwrites `result.json` and then fails. Tool calls are not serialised with sweeps (only sweeps are, `dispatcher.go:78`).

### Session reaper (`reap.go`)

`reapSessions` runs every sweep (step 3 of `Sweep`).

| Condition | What happens | Line |
|---|---|---|
| `SessionRetention <= 0` | nothing (Sessions kept for ever) | 13-15 |
| otherwise | `store.RunsToReap(now - retention)`: terminal Runs, `session_id <> ''`, `session_deleted_at IS NULL`, `COALESCE(finished_at, created_at) < cutoff`, oldest first | 16 |
| `DeleteSession` fails | error collected, Run left for next sweep, others continue | 22-25 |
| deleted | `MarkSessionDeleted` sets `session_deleted_at = now()` | 26 |

The transcript in S3 is kept regardless. Tests: `TestAFinishedRunsSessionIsDeletedOnlyAfterTheRetention` (1861), `TestASessionThatCannotBeDeletedIsRetriedAndHoldsUpNothing` (1884), `TestZeroRetentionKeepsSessionsForEver` (1910). Never seen live (ran only in tests).

### Postgres: `runs` columns

Created by `schema` in `postgres/store.go:20-50` (columns added over time with `ALTER TABLE ... ADD COLUMN IF NOT EXISTS`).

| Column | Run field | Written by |
|---|---|---|
| `id` text PK | `ID` | `CreateRun` |
| `repo`, `ticket_number` | `Repo`, `TicketNumber` | `CreateRun` |
| `token` (unique) | `Token` | `CreateRun`; looked up by `RunByToken` |
| `base_commit` | `BaseCommit` | `CreateRun` |
| `branch` | `Branch` | `CreateRun` (empty for pre-naming Runs) |
| `session_id` | `SessionID` (empty until the Session starts) | `SetImplementing` |
| `state` | `State` | `CreateRun` (`claimed`), `SetImplementing`, `AwaitCI`, `StartCIRound`, `FinishRun` |
| `turn_started_at` | `TurnStartedAt` | `SetImplementing`, `StartCIRound` (NULL for pre-limit Runs = no limit) |
| `ci_rounds` | `CIRounds` | `StartCIRound` (+1) |
| `submission_id`, `summary` | `SubmissionID`, `Summary` (from the done Run Result) | `AwaitCI` |
| `created_at` | - | default `now()`; orders `ActiveRuns`, `LatestRun` |
| `finished_at` | - | `FinishRun`; drives the reaper |
| `session_deleted_at` | - | `MarkSessionDeleted` |

`submissions(id, run_id -> runs.id, head, pull_request_url, created_at)`: one row per accepted `submit_changes`.

Constraint that matters: a partial unique index allows **at most one Run per `(repo, ticket_number)` in `claimed`, `implementing` or `awaiting-ci`**.

Not stored in the database: the Ticket's labels and comments (the tracker is the source of truth), transcripts and bundles (S3), the Run's pull request number (found again by branch name).

## 4. Factory tools: `submit_changes` and `report_result`

The Dispatcher serves an MCP server (official Go SDK, streamable HTTP) at `/mcp` (`main.go:95`). kagent registers it for the Coder as a `RemoteMCPServer` named `factory-tools` (`deploy/factory-dispatcher/coder.yaml:19-29`). The Coder sees exactly two tools (test `TestCoderCanOnlySubmitAndReport`, `dispatcher_test.go:688`). The request body is capped at 32 MiB (`tools.go:15,34`), because a git bundle travels base64-encoded.

**Authority is the Run token**, not the network: the tool origin carries no credential (`coder.yaml:31-32`). Whoever knows a token of a `claimed` or `implementing` Run can call the tools for it. The token is given to the Coder in the first Turn ([first-Turn text](#first-turn-turngo): it is also in the stored transcript, and dead once the Run leaves `claimed`/`implementing`).

### Common gate: `activeRun` (`tools.go:114-134`)

Both tools call it first.

| Condition | Error text returned to the Coder |
|---|---|
| token unknown (`ErrUnknownRun`) | `unknown Run token` |
| store error | the error as is |
| Run state is not `claimed`/`implementing` (`RunState.Active`) | `this Run has finished or is waiting on CI, and accepts no more calls` |
| `GetTicket` fails | the error as is |
| Ticket closed or lacks `agent-running` | `the operator has stopped this Run and it accepts no more calls` |

So an `awaiting-ci` Run cannot submit; a CI Round puts it back to `implementing` before the Turn is sent so its calls work (`ci.go:90-94`). One GitHub read (`GetTicket`, plus comment and dependency calls inside the adapter) happens on every tool call.

### `submit_changes(run_token, base_commit, bundle)` (`tools.go:50-91`)

Input fields are all required (no `omitempty`): `run_token`, `base_commit`, `bundle` (base64 git bundle made with `git bundle create out HEAD ^<base>`). Missing fields are rejected by the MCP schema before the handler runs.

Checks, in order. The first failure returns and **nothing after it runs**.

| # | Check | Error text | Line |
|---|---|---|---|
| 1 | `activeRun` | see above | 51-54 |
| 2 | `base_commit` equals the Run's `BaseCommit` exactly | `base_commit "<x>" is not this Run's base commit <sha>` | 55-57 |
| 3 | bundle decodes as base64 and is non-empty | `bundle must be a non-empty base64-encoded git bundle` | 58-61 |
| 4 | Protected Paths ([below](#protected-path-check-checkprotectedpaths-toolsgo96-110)) | see below | 62-64 |
| 5 | `GetTicket` (for the PR title) | adapter error | 65-68 |
| 6 | `ArtifactStore.Put(submissions/<id>.bundle)` before any push | `store the bundle: <err>` | 72-74 |
| 7 | `Forge.PushSubmission(branch, bundle)`; non-forced, so an existing branch only fast-forwards | `could not apply the bundle to <branch>: <err>` | 75-79 |
| 8 | `Forge.UpsertPullRequest(Draft: true, body = Closes #n / Run / Session)` | adapter error | 80-85 |
| 9 | `store.AddSubmission(id, run, head, PR URL)` | store error | 86-89 |

Returns `{submission_id: "sub-<8 hex>", pull_request_url}`.

Things to know:
- The Submission ID is `"sub-" + 4 random bytes hex` (line 71).
- Step 6 before 7 means a failed S3 write leaves no branch or PR (test `TestRunDoesNotEndWithoutItsArtifacts` covers the related finish case).
- Step 7 followed by a failure in 8 or 9 leaves a pushed branch without a recorded Submission; the Coder retries and pushes again (a fast-forward of the same or newer commits).
- Every submit resets the PR to draft state with a body **without** the summary (`pullRequestBody(run, "")`); the summary is written back by `report_result`.
- Step 2 is strict. After a rerun the base commit is the existing branch head; a Coder must pass exactly the value from its Turn. A Coder that merges `main` into the branch produces a bundle that still builds on that base, but the Protected Path check then also sees paths changed on `main` (see below).
- `PushSubmission` cannot verify the bundle's own base equals the Run base (the port does not pass it; see the `Forge` port in [section 3](#forge-portsgo46-78)). Git only refuses if the bundle's prerequisites are missing from the repo.

#### Protected Path check (`checkProtectedPaths`, `tools.go:96-110`)

| Condition | Error text |
|---|---|
| `LoadContract` fails (missing, invalid, GitHub error) | `cannot check Protected Paths, so nothing was pushed: <err>` |
| `SubmissionPaths` fails | `could not read the paths in the bundle: <err>` |
| any changed path is protected | `the Submission touches Protected Paths, so nothing was pushed. Remove these changes, or report blocked if the Ticket needs them: <path>, <path>` (sorted, every refused path) |

The Contract is re-read from the default branch on every call, so a Contract that breaks mid-Run rejects the Submission. Matching rules, and which paths count as "changed" (any path touched by any commit in `base..bundle HEAD`; a path changed and later restored is still refused, and a merge of `main` brings in `main`'s changed paths): [factory-contract-and-protected-paths.md](#protected-paths-refusedpaths-contractgo79-98).

### `report_result(run_token, status, summary, questions?, submission_id?)` (`tools.go:161-206`)

Checks, in order:

| # | Check | Error text | Line |
|---|---|---|---|
| 1 | `activeRun` | see above | 162-165 |
| 2 | `validateReport` ([table](#validatereport-toolsgo209-227)) | see below | 166-168 |
| 3 | status `needs_info` or `blocked`: build the Hand-off and run it; return `{recorded: true}` | Hand-off errors surface to the Coder | 171-182 |
| 4 | status `done`: Submission must exist for this Run (`store.Submission`) | `submission_id "<id>" is not a Submission of this Run` | 183-186 |
| 5 | `GetTicket` | adapter error | 190-193 |
| 6 | `UpsertPullRequest(Draft: true, body includes "## Summary")` | adapter error | 194-199 |
| 7 | `store.AwaitCI(run, submission_id, summary)`: Run -> `awaiting-ci` | store error | 202-204 |

#### `validateReport` (`tools.go:209-227`)

| Condition | Error text |
|---|---|
| status `done` and `submission_id` empty | `status done requires submission_id: call submit_changes first and pass its submission_id` |
| status `needs_info` and `questions` empty | `status needs_info requires at least one entry in questions` |
| status `blocked` | accepted |
| any other status | `status "<x>" is invalid: use done, needs_info or blocked` |
| `summary` empty after trimming | `summary must not be empty` |

Status check comes first, then summary.

#### What each status does

| Status | Run -> | Ticket | Comment | Code |
|---|---|---|---|---|
| `done` | `awaiting-ci` | stays `agent-running`; PR stays draft | none yet | 183-205 |
| `needs_info` | `needs-info` | `agent-running` -> `needs-info` | "Run X needs more information before it can continue." + summary + numbered questions + how to resume | `handoff.go:21`, `tools.go:172-173` |
| `blocked` | `handed-off` | -> `ready-for-human` | "Run X has stopped and handed this Ticket back. The Coder reported it is blocked." + summary + branch note | `handoff.go:32`, `tools.go:174-175` |

Hand-off details: [section 5](#5-ci-rounds-and-hand-offs).

### Failure/edge behaviour worth knowing

| Situation | Result |
|---|---|
| Coder never calls `report_result`, Turn ends | next sweep hands off `ready-for-human` ("Its Turn ended without a valid Run Result.") |
| Coder calls `report_result` done twice | second call is refused (`awaiting-ci` is not active) |
| Coder calls `submit_changes` while `awaiting-ci` | refused until a CI Round starts |
| `report_result` done with a Submission from an earlier submit (not the latest) | accepted; CI watches that Submission's head (`run.SubmissionID`) |
| Late call after the operator stopped the Run | refused with the "operator has stopped" text, nothing pushed (test `TestToolCallsAfterTheOperatorStoppedTheRunAreRejected`, 1255) |

### Pull request body (`pullRequestBody`, `tools.go:137-147`)

```
Closes #<ticket>

Run: <run id>
Session: <session id>        (omitted if the Run has no Session id yet)

## Summary                    (omitted when summary is empty)

<summary>
```

Title = the Ticket title. The PR is authored by the GitHub App. `Closes #n` means merging the PR closes the Ticket.

Tests: `TestFirstSubmissionPushesTheBranchAndOpensADraftPullRequest` (443), `TestSecondSubmissionUpdatesTheSameBranchAndPullRequest` (489), `TestDoneResultPutsTheSummaryInThePullRequestAndStopsTakingCalls` (534), `TestInvalidResultsAreRejectedWithAnError` (570), `TestToolCallsWithUnknownTokensAreRejected` (608), `TestThePullRequestNamesTheSession` (1827).

## 5. CI Rounds and Hand-offs

### Awaiting CI

A Run reaches `awaiting-ci` when `report_result` says `done` ([section 4](#4-factory-tools-submit_changes-and-report_result)). The Coder's Turn is over, the Session is suspended by kagent, and every sweep calls `reconcileAwaitingCI(run)` for it (`dispatcher.go:268-273`). There is no active-time limit in this state.

```mermaid
flowchart TD
  A["reconcileAwaitingCI"] --> B{"Ticket closed or<br/>agent-running gone?"}
  B -->|yes| C["cancelByOperator:<br/>Run cancelled"]
  B -->|no| D["load Factory Contract,<br/>read Submission, CheckRuns<br/>on Submission head"]
  D --> E{"any required check failed?"}
  E -->|yes| F{"CIRounds >= limit?"}
  F -->|yes| G["Hand-off ready-for-human<br/>names failing checks"]
  F -->|no| H["StartCIRound, then SendTurn<br/>with log tails"]
  E -->|no| I{"any check pending<br/>or not reported?"}
  I -->|yes| J["do nothing,<br/>look again next sweep"]
  I -->|no| K["PR marked ready,<br/>Run succeeded"]
```

#### Decision table (`reconcileAwaitingCI`, `ci.go:17-56`)

| Condition | What happens | Line |
|---|---|---|
| `GetTicket` fails | error `read ticket: ...`, retried next sweep | 18-21 |
| Ticket closed or lacks `agent-running` | `cancelByOperator` | 22-24 |
| `LoadContract` fails | error `read the Factory Contract: ...`; **no Hand-off**, retried every sweep | 25-28 |
| `store.Submission(run.SubmissionID)` fails | error returned | 29-32 |
| `Forge.CheckRuns(sub.Head, contract.RequiredChecks)` fails | error `read checks: ...` | 33-36 |
| a check is `failed` | its log tail is trimmed and it joins `failing` | 41-43 |
| a check is `passed` | counted as passed | 44 |
| any other state (`pending`, absent) | `pending = true` | 45-46 |
| `failing` non-empty | `ciFailed` (even if other checks are still pending) | 50-51 |
| else `pending` | return; next sweep looks again | 52-53 |
| else (all passed) | `ciPassed` | 55 |

Which commit is checked: the head of the **Submission named in the done Run Result** (`sub.Head`), not the branch head. Required check names come from the Contract's `requiredChecks`, re-read from the default branch each sweep. A required check that never reports (for example a mistyped name) stays pending for ever: nothing times out in this state, and the Run keeps a concurrency slot.

#### `ciFailed` (`ci.go:77-99`)

| Condition | What happens | Line |
|---|---|---|
| always first | store `ci/after-round-<run.CIRounds>.json` with the failing results | 78-80 |
| `run.CIRounds >= Limits.CIRounds` (3) | `handOffError("Required checks are still failing after 3 CI Rounds: a, b.")` -> `ready-for-human` | 81-89 |
| else | `store.StartCIRound(run, now)`: state back to `implementing`, `ci_rounds + 1`, `turn_started_at = now` | 92-94 |
| `SendTurn(ciRoundTurn(run, CIRounds+1, limit, failing))` fails | `handOffError("The CI Round Turn could not be sent: <err>")` | 95-97 |

The Run goes back to `implementing` **before** the Turn is sent so the Coder's tool calls during that Turn are accepted. If the process dies between those two steps the Turn is never sent and the next sweep hands the Run off ("Turn ended without a valid Run Result"); it is not re-sent.

Limit semantics: 3 CI Rounds means up to 3 fix Turns; the fourth failure hands off (test `TestAFourthCIFailureHandsTheTicketToAHuman`, 1404).

#### `ciPassed` (`ci.go:59-73`)

1. store `ci/after-round-<CIRounds>.json` with all results.
2. `GetTicket` for the title.
3. `UpsertPullRequest(Draft: false, body with summary)` -> PR marked ready for review.
4. `finish(Run, succeeded, {status: done, summary, submission_id})`: read transcript, write `transcript.txt` + `result.json`, `FinishRun`.

If step 4 fails (for example the transcript cannot be read), the PR is already ready and the Run stays `awaiting-ci`; the next sweep repeats steps 1-4 (all idempotent). Test `TestRunDoesNotEndWithoutItsArtifacts` (705).

Nothing is written to the Ticket on success: no comment, no label change.

#### Log tail trimming (`trimLogTail`, `ci.go:112-124`)

| Step | Detail |
|---|---|
| adapter | keeps the last 16 KiB of the failed job's log (`github/forge.go:17,435-437`) |
| Dispatcher | if `len <= 4096` bytes: unchanged. Else take the last 4096 bytes, drop everything up to and including the first newline, drop leading UTF-8 continuation bytes, prefix `[earlier output trimmed]\n` |

Test: `TestCILogTailsAreTrimmedBeforeReachingTheCoder` (1456).

#### CI Round Turn text

`ciRoundTurn` (`turn.go:44-54`):

````
Run token: <token>
CI Round <n> of <limit>: required checks failed on the pull request.
Base commit: <run base>

Diagnose the failures below, fix them, run the Factory Contract checks, then call submit_changes with all your commits since the base commit and report_result again.

## Failing check: <name>

```
<trimmed log tail>
```
````

Sent into the **same Session** (the Coder keeps its workspace and context). The Coder must `submit_changes` with all commits since the original base, because `base_commit` must still equal the Run's base.

Tests: `TestFailingChecksSendACIRoundTurnInTheSameSession` (1320), `TestGreenChecksMarkThePullRequestReadyAndSucceedTheRun` (1346), `TestCIRoundsAreFixedAndGreenAfterwardsSucceeds` (1380), `TestTimeWaitingOnCIDoesNotCountAsActiveTime` (1430), `TestOperatorCanStopARunWaitingOnCI` (1475), `TestCIRoundTurnThatEndsWithoutAResultHandsTheTicketToAHuman` (1490).

### Hand-offs

A Hand-off gives the Ticket back to a human. The branch and draft PR stay where they are.

#### Causes

| Cause | Run state | Label | `why` text in the comment | Code |
|---|---|---|---|---|
| `report_result` needs_info | `needs-info` | `needs-info` | (own template, below) | `tools.go:172`, `handoff.go:21` |
| `report_result` blocked | `handed-off` | `ready-for-human` | "The Coder reported it is blocked." + Coder's summary | `tools.go:174-175` |
| Turn ended, no valid result | `handed-off` | `ready-for-human` | "Its Turn ended without a valid Run Result." | `dispatcher.go:291-292` |
| Turn failed | same | same | "Its Turn ended in an error: <err>" | `dispatcher.go:293-294` |
| Active time exceeded | same | same | "Its Turn passed the Run Limit of N minutes of active time and was cancelled." | `dispatcher.go:349` |
| CI Rounds used up | same | same | "Required checks are still failing after N CI Rounds: ..." | `ci.go:87` |
| CI Round Turn not sent | same | same | "The CI Round Turn could not be sent: <err>" | `ci.go:96` |
| Session could not start | same | same | "The Session could not be started: <err>" | `dispatcher.go:230` |
| Contract unusable at start | same | same | "The Factory Contract is not usable: <err>" | `dispatcher.go:224` |
| Repo de-opted | same | same | "Its repo is no longer opted in to the factory." | `dispatcher.go:310` |

`handOffError(run, why)` (`dispatcher.go:361`) is the shortcut for all `ready-for-human` causes without a Coder-supplied result: it stores `result.json` with status `error` and summary = `why`.

#### Comment templates

`needsInfoHandOff` (`handoff.go:21-29`):

```
Run <id> needs more information before it can continue.

<summary>

1. <question>
2. <question>

Answer here and re-label this Ticket `ready-for-agent`: a new Run will continue from branch `<branch>`.
```

`humanHandOff` (`handoff.go:32-40`):

```
Run <id> has stopped and handed this Ticket back. <why>

<summary>          (only if non-empty and different from why)

Any work so far stays on branch `<branch>` and its draft pull request.
```

#### `handOff` sequence (`handoff.go:46-76`)

| Step | Detail |
|---|---|
| 1 | `Transcript`; on error use text `transcript unavailable: <err>` (a failing runtime is itself a reason to hand off) |
| 2 | put the comment into `result.HandOffComment` |
| 3 | `record`: write `transcript.txt`, `result.json`, then `FinishRun`. Ending the Run first is what makes the comment exactly-once |
| 4 | `completeHandOff`: `GetTicket`; if it has `agent-running` -> `ReplaceLabel(agent-running, <label>)`; if no existing comment has exactly this body -> `Comment` |

Step 4 is idempotent, so it can be repeated after a crash.

#### Completing Hand-offs after a crash

`completeHandOffs` runs every sweep (`handoff.go:81-117`):

| Condition | What happens |
|---|---|
| for each repo: list Tickets labelled `agent-running`, `needs-info`, `ready-for-human` | list errors are collected per repo/label |
| `LatestRun` is `ErrUnknownRun` | skip (a human label on a Ticket the factory never ran) |
| latest Run is not `needs-info`/`handed-off` | skip |
| `handOffFinished`: Ticket lacks `agent-running` and has a comment starting `Run <id> needs more information` or `Run <id> has stopped` | skip (done) |
| else `storedHandOff`: read `result.json`; `handoff_comment` empty -> nothing to finish (Runs from before the field existed); else rebuild the Hand-off and `completeHandOff` | |

The replay uses the text saved in `result.json`, so it cannot drift from the original. Cost: one `LatestRun` query per labelled Ticket per sweep, plus the adapter's comment and dependency reads for each listed Ticket. Test: `TestFinishedHandOffsAreNotReadAgainOnLaterSweeps` (1776) checks that finished Hand-offs skip the artifact store.

#### Rerun after a Hand-off

The human answers in a comment and re-labels the Ticket `ready-for-agent`. The next sweep claims it as a **new Run** (new Session, new token) on the **same branch**, starting from its current head, with the whole comment thread in the first Turn (tests `TestRerunAfterNeedsInfoContinuesFromTheAgentBranchHead`, 876, and `TestNeedsInfoPostsTheQuestionsAndRelabelsTheTicket`, 767). ADR 0005 chose this over resuming the old Session. A stale `needs-info` or `ready-for-human` label is not removed by the Dispatcher (code never removes it).

Other Hand-off tests: `TestBlockedHandsTheTicketToAHumanAndLeavesTheBranchAndPullRequest` (791), `TestTurnEndingWithoutARunResultHandsTheTicketToAHuman` (816), `TestRunErrorHandsTheTicketToAHumanWithTheError` (836), `TestSessionThatCannotStartHandsTheTicketToAHuman` (848), `TestTurnStillWorkingIsNotHandedOff` (861), `TestCrashDuringAHandOffIsFinishedAfterARestartExactlyOnce` (1706), `TestCrashDuringANeedsInfoHandOffStillPostsTheQuestions` (1726).

## 6. Factory Contract and Protected Paths

A repo opts in to the factory by having `factory-contract.yaml` at the root of its **default branch**. No file, no work: Tickets there are never claimed.

### Schema (`Contract`, `contract.go:19-32`)

```yaml
version: 1                 # required, must be exactly 1
harness:
  image: ""                # parsed, but nothing in the Go code reads it
setup:                     # shown to the Coder in the first Turn
  - ./install.sh
checks:                    # shown to the Coder in the first Turn
  - ./test.sh
requiredChecks:            # REQUIRED, at least one; CI check names that must be green
  - ci-gate
protectedPaths:            # extra Protected Paths on top of the factory defaults
  - infra/
```

| Field | Used by | Line |
|---|---|---|
| `setup`, `checks` | first-Turn text | `turn.go:19-20` |
| `requiredChecks` | `Forge.CheckRuns` while `awaiting-ci` | `ci.go:33` |
| `protectedPaths` | `submit_changes` path check | `tools.go:105` |
| `harness.image` | **nothing in Go.** The Coder's image is set by the `Harness` manifest (`deploy/factory-dispatcher/coder.yaml`), not by the Contract. The sandbox template leaves it `""`. | - |

The sandbox template with comments: `deploy/factory-sandbox/factory-contract.yaml`.

### Parsing (`ParseContract`, `contract.go:42-61`)

| Condition | Result | Line |
|---|---|---|
| YAML invalid, **unknown field** (e.g. `protectedPath`), wrong types, empty file | `invalid factory-contract.yaml: <yaml error>` | 44-48 |
| `version != 1` | `invalid factory-contract.yaml: version must be 1, got N` | 49-51 |
| `requiredChecks` empty | `invalid factory-contract.yaml: requiredChecks must name at least one CI check, or a pull request is never gated on green CI` | 52-54 |
| a `protectedPaths` entry is a malformed glob (`path.Match(p, "")` errors, e.g. `infra[`) | `invalid factory-contract.yaml: protectedPaths entry "...": ...` | 55-59 |
| otherwise | parsed `Contract` | 60 |

Strict decoding (`KnownFields(true)`) exists so a typo cannot silently drop a protection.

Errors wrap the sentinel `ErrInvalidContract`; a missing file is `ErrNoContract` = `no factory-contract.yaml on the default branch` (`contract.go:35,38`). Callers use `errors.Is` to tell "the repo has not (validly) opted in" from "GitHub failed".

### `LoadContract` (`contract.go:65-74`) and where it is called

| Caller | When | If missing / invalid | If GitHub fails |
|---|---|---|---|
| `claim` (`dispatcher.go:160`) | before every claim | `refuseToClaim`: Ticket stays `ready-for-agent`, one comment `The factory will not work on this Ticket: <err>. Fix it on the default branch of <repo>.` (de-duplicated by exact text, so a changed parse error posts a new comment) | error, retried next sweep |
| `startRun` (`dispatcher.go:221`) | to build the first Turn | hand-off `ready-for-human` | error |
| `submit_changes` (`tools.go:97`) | every call | rejected, nothing pushed | rejected |
| `reconcileAwaitingCI` (`ci.go:25`) | every sweep while waiting | error each sweep, no Hand-off | error |

The file is re-read each time through `Forge.ReadFile` (default branch, whatever its name). A Contract that breaks while a Run is in flight therefore rejects `submit_changes` and stalls CI watching rather than ending the Run.

### Protected Paths (`refusedPaths`, `contract.go:79-98`)

Protected set = factory defaults (`Config.ProtectedPaths`: `factory-contract.yaml`, `.github/workflows/`, `.github/CODEOWNERS`) + the Contract's `protectedPaths`. The defaults protect the factory's own opt-in file, the CI gate that vets agent work, and CODEOWNERS (ADR 0010).

Normalising each protected entry: strip a leading `./`, strip a leading `/`, strip a trailing `/`; entries empty after that are dropped (so `/` alone protects nothing).

A changed path is **refused** if any protected entry `p` satisfies one of:

| Rule | Example (p -> path) |
|---|---|
| `path.Match(p, changed)` glob match (`*` matches within one directory level only; `?`, `[a-z]` work; there is **no `**`**) | `*.env` matches `a.env`, not `config/a.env` |
| `changed == p` | `secrets.env` -> `secrets.env` |
| `changed` starts with `p + "/"` (a directory protects everything beneath it) | `infra` or `infra/` -> `infra/a/b.yaml` |

Not refused: `infra/` vs `infrastructure.md` (prefix needs the slash). Matching is case-sensitive. Result is sorted and returned in full so the Coder sees every refused path.

Which "changed paths" are tested: every path touched by **any commit** in `base..bundle`, renames reported as both ends, paths added then removed still included, merge commits diffed against each parent (`github/forge.go:265-285`; fake in `dispatchertest/forge.go:205-237`). Consequence: a merge of `main` into the agent branch is also checked against what `main` changed since the base.

Gaps (from tickets 10 and 18):
- A glob like `secrets/*` covers one level only; write `secrets/` for everything beneath.
- The talos-homelab Contract (ticket 16) must list `bootstrap/`, `talos/` and the kagent, agentgateway, Cilium apps itself; they are not defaults.
- `Config.ProtectedPaths` defaults are not validated as globs (only the Contract's entries are), and cannot be changed by env var.

Tests: `TestSubmissionTouchingADefaultProtectedPathIsRejected` (1043), `TestSubmissionTouchingAContractProtectedPathIsRejected` (1067), `TestSubmissionModifyingAnExistingProtectedFileIsRejected` (1087), `TestSubmissionOutsideProtectedPathsIsStillAccepted` (1098), `TestContractWithAMalformedProtectedPathPatternIsInvalid` (1111), `TestContractWithoutRequiredChecksIsNeverClaimed` (1125), `TestSubmissionThatTouchesAProtectedPathThenPutsItBackIsRejected` (1140), `TestTicketOnARepoWithoutAFactoryContractIsNeverClaimed` (959), `TestTicketOnARepoWithAnInvalidFactoryContractIsNeverClaimed` (981), `TestFirstTurnIncludesTheFactoryContractChecks` (999).

## 7. Process wiring and configuration

### What `main` does (`main.go:40-118`)

| # | Step | On failure | Line |
|---|---|---|---|
| 1 | `loadSettings(os.Getenv)`: read and validate env | prints all problems at once, process exits 1 (`log.Fatal`) | 41-44 |
| 2 | root context cancelled on SIGINT/SIGTERM | - | 45 |
| 3 | read the GitHub App key file (`GITHUB_APP_KEY_FILE`) | exit | 48-51 |
| 4 | `github.New{AppID, PrivateKeyPEM, CacheDir}`: parses the RSA key | exit (key not PEM/RSA) | 52-55 |
| 5 | `pgxpool.New(DATABASE_URL)`, `postgres.Open` (runs the schema; this is the first real connection) | exit | 56-64 |
| 6 | `s3store.New{...}` (no network call) | exit (bucket empty, half a key pair) | 65-71 |
| 7 | `kagent.New{Addr, Namespace, CallbackBase, Issuer, Wake}` (lazy gRPC connect). `Wake` calls `d.Wake()` once `d` exists | exit if a required field is empty (defaults prevent that) | 75-88 |
| 8 | `dispatcher.DefaultConfig()` then override `Repos`, `SweepInterval`, `MaxConcurrentRuns`, `SessionRetention` | - | 89-91 |
| 9 | `dispatcher.New(cfg, forge, runtime, artifacts, store, realClock{})` | - | 92 |
| 10 | HTTP mux: `/mcp` -> factory tools, `/push/` -> kagent callback handler, `/healthz` -> 200 | - | 94-97 |
| 11 | `go ListenAndServe` and `go d.Serve(ctx)` | an error from either ends the process | 98-104 |
| 12 | wait for server error, sweep-loop error, or signal; then `srv.Shutdown` with a 20 s timeout | exit status 0 for signal/normal close; non-zero for other errors | 106-117 |

Notes:
- `/healthz` always answers 200; it does not check Postgres, GitHub or kagent. Both probes in the manifest use it.
- On shutdown the in-flight sweep is cancelled through the context. Anything half-done is finished by the first sweep of the next process ([recovery table](#restart-and-crash-recovery)).
- The listener is plain HTTP on `LISTEN_ADDR`; there is no TLS or authentication on `/mcp` or `/push/` (callbacks are authenticated by JWT, tools by Run token).
- The Run Limits (`ActiveTime` 60 min, `CIRounds` 3) and the default Protected Paths keep their `DefaultConfig` values; there is no env var for them.

### Environment variables (`settings.go:41-110`)

Error text for every problem is collected, so one start attempt reports all of them.

| Variable | Required | Default | Validation / error | Used for |
|---|---|---|---|---|
| `FACTORY_REPOS` | yes | - | `owner/name=agent[,owner/name=agent]`; blank -> `FACTORY_REPOS is required, as owner/name=agent[,...]`; malformed entry -> `FACTORY_REPOS entry "x" is not owner/name=agent`. Whitespace around entries is trimmed | opted-in repos and their kagent Agent name |
| `GITHUB_APP_ID` | yes | - | missing -> `GITHUB_APP_ID is required`; non-number or <= 0 -> `GITHUB_APP_ID "x" is not a positive number` | App JWT `iss` |
| `GITHUB_APP_KEY_FILE` | yes | - | `GITHUB_APP_KEY_FILE is required`; file read in `main` | path of the App private key |
| `DATABASE_URL` | yes | - | `DATABASE_URL is required` | Postgres |
| `S3_BUCKET` | yes | - | `S3_BUCKET is required` | Run Artifacts |
| `S3_PREFIX` | no | `factory-local/` | trailing `/` added by the store | key prefix |
| `AWS_REGION` | no | empty (SDK default chain) | - | S3 region |
| `S3_ENDPOINT` | no | empty (AWS) | non-empty enables path-style addressing | S3-compatible server |
| `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY` | no | empty | both or neither (error at `s3store.New`) | static IAM keys |
| `LISTEN_ADDR` | no | `:8080` | - | HTTP listen address |
| `SWEEP_INTERVAL` | no | `60s` | Go duration; unparsable or <= 0 -> `SWEEP_INTERVAL "x" is not a positive duration` | sweep period |
| `MAX_CONCURRENT_RUNS` | no | `1` | integer >= 1, else `MAX_CONCURRENT_RUNS "x" is not a positive number` | cap on unfinished Runs |
| `SESSION_RETENTION` | no | `168h` | Go duration >= 0; negative/invalid -> `SESSION_RETENTION "x" is not a duration of zero or more (0 keeps Sessions for ever)` | Session reaper |
| `GIT_CACHE_DIR` | no | `/var/cache/factory` (also `ENV` in the Dockerfile) | - | bare clones for bundles |
| `KAGENT_ADDR` | no | `kagent-controller.kagent.svc.cluster.local:8083` | - | A2A/Session gRPC |
| `KAGENT_NAMESPACE` | no | `kagent` | - | namespace of the Coder Agents (tenant = `ns/agent`) |
| `KAGENT_ISSUER` | no | `http://kagent-controller.kagent.svc.cluster.local:8083` | must match the JWT `iss` kagent signs | push JWT issuer; JWKS URL derived as `<issuer>/.well-known/jwks.json` |
| `CALLBACK_BASE` | no | `http://factory-dispatcher.factory.svc.cluster.local:8080` | the URL kagent can reach this process at, no trailing slash needed | push callback URL base; **must equal** what kagent can resolve, and the JWT `aud` is checked against `<CALLBACK_BASE>/push/<sessionId>` |

What the deployed manifest sets (`deploy/factory-dispatcher/dispatcher.yaml:45-66`): `FACTORY_REPOS` (filled by the deploy script, default `rkandru/factory-sandbox=coder`), `MAX_CONCURRENT_RUNS=3`, `SESSION_RETENTION=168h`, `GITHUB_APP_ID` from Secret `factory-github-app`, `GITHUB_APP_KEY_FILE=/secrets/github-app/private-key.pem`, `DATABASE_URL` from Secret `factory-dispatcher-db`, and `AWS_REGION`, `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `S3_BUCKET` from Secret `factory-s3` (`envFrom`). Everything else uses the defaults above.

`settings.go:83-89`: an invalid `SWEEP_INTERVAL` still assigns the parsed (zero) value, but the returned error stops the process before it matters.

### What happens with bad config

| Problem | Result |
|---|---|
| env var missing/invalid | process exits at start with every message; the pod crash-loops |
| key file missing or not RSA PEM | exit at start |
| Postgres unreachable or wrong password | exit at `postgres.Open` |
| bucket wrong/unreachable, wrong S3 keys | **no error at start**; the first artifact `Put` fails (Run stays active; a `submit_changes` fails with `store the bundle: ...`) |
| kagent unreachable | no error at start; sweeps log errors, Runs can't start (`StartSession` fails -> Hand-off `ready-for-human`) |
| `CALLBACK_BASE`/`KAGENT_ISSUER` wrong | callbacks refused (401, logged `refused: ...`) or never arrive; Runs still progress by polling, delayed up to one interval |
| repo removed from `FACTORY_REPOS` while a Run is active | the Run is handed off at the next recovery (`resumeClaim`) only if it had no Session yet; Runs with a Session continue but `completeHandOffs` and the Frontier ignore the repo |

### Tests (`settings_test.go`)

| Test (line) | Checks |
|---|---|
| `TestSettingsDefaultsAndRepos` (18) | two-repo parsing with spaces; retention a week; sweep 1 min; max runs 1; listen `:8080`; prefix `factory-local/` |
| `TestSettingsRejectBadInput` (34) | table: missing/bad app id, missing database, no repos, malformed repo, bad sweep, negative retention, zero concurrency each name the variable |

`main.go` itself has no tests; the wiring is exercised live.
