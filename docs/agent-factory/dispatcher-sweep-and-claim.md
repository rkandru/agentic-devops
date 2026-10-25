# Sweep, Frontier, claim, recovery

Back to [README](README.md). Go terms: [go-primer.md](go-primer.md).

**Files covered** (all under `src/factory-dispatcher/dispatcher/`): `dispatcher.go`, `config.go`, `branch.go`, `turn.go` (their tests are indexed in [testing.md](testing.md)). (`ports.go`, `artifacts.go`, `reap.go` are in [run-lifecycle-and-store.md](run-lifecycle-and-store.md); `tools.go` in [factory-tools.md](factory-tools.md); `ci.go`, `handoff.go` in [ci-rounds-and-handoffs.md](ci-rounds-and-handoffs.md); `contract.go` in [factory-contract-and-protected-paths.md](factory-contract-and-protected-paths.md).)

## The loop (`Serve`, `Wake`, `Sweep`)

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

### Sweep order (`Sweep`, `dispatcher.go:77-104`)

| # | Step | If it errors |
|---|---|---|
| 1 | `reconcileRuns`: handle every unfinished Run (below) | error is collected, sweep continues |
| 2 | `completeHandOffs`: finish half-done Hand-offs ([ci-rounds-and-handoffs.md](ci-rounds-and-handoffs.md#completing-hand-offs-after-a-crash)) | collected |
| 3 | `reapSessions`: delete old finished Sessions ([run-lifecycle-and-store.md](run-lifecycle-and-store.md#session-reaper-reapgo)) | collected |
| 4 | `store.ActiveRuns`; `room = max(MaxConcurrentRuns, 1) - len(active)` | returns now with all errors |
| 5 | `room <= 0`: return (Frontier is not even listed) | - |
| 6 | `frontier`: build candidates | per-repo and per-Ticket errors collected |
| 7 | for each candidate in order, while `room > 0`: `claim`; `room--` only if it returned `claimed == true` | collected |

All errors are joined and returned together; steps 1-3 always run before claiming. `active` counts `claimed`, `implementing` **and** `awaiting-ci` Runs, so a Run waiting for CI holds a concurrency slot (`postgres/store.go:140-143`).

## Frontier and Blocking Edges

`frontier` (`dispatcher.go:113-141`):

| Condition | What happens | Where |
|---|---|---|
| For each repo in `Config.Repos` | `Forge.ListTickets(repo, "ready-for-agent")`; a list error skips that repo for this sweep | 116-121 |
| Ticket has `Closed` set | skipped | 123-125 |
| `blocked()` errors | Ticket skipped, error collected | 126-130 |
| `blocked()` true | Ticket skipped (waits) | 131 |
| otherwise | candidate | 132 |
| Ordering | `CreatedAt`, then `Number`, then `Repo` name (oldest first) | 136-139 |

`blocked` (`144-155`): for each number in `Ticket.BlockedBy`, `Forge.GetTicket`; the first blocker whose `Closed` is false means blocked. The GitHub adapter fills `BlockedBy` from the native `blocked_by` dependencies, already dropping closed ones; `blocked()` then re-checks each remaining blocker. A blocker in another repo makes the adapter return an error ([adapter-github.md](adapter-github.md#methods)).

A Ticket becomes claimable on the first sweep after its last blocker is closed (test `TestReadyTicketWithAnOpenBlockerWaitsAndStartsOnTheFirstSweepAfterItCloses`, `dispatcher_test.go:1510`).

## Claim (`claim`, `dispatcher.go:159-188`)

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

`ErrActiveRun` comes from the index `runs_one_unfinished_per_ticket` ([adapter-postgres-s3.md](adapter-postgres-s3.md)). It is the backstop: the sweep mutex already prevents double claims inside one process.

### `startRun`: the second half of a claim (`dispatcher.go:200-233`)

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

## Restart and crash recovery

`Serve` sweeps at start. Anything cut short is finished by the same code paths:

| Process died... | Left behind | Fixed by |
|---|---|---|
| after `CreateRun`, before relabel | Run `claimed`, no Session; Ticket `ready-for-agent` | sweep 1: `reconcileRuns` sees `SessionID == ""` -> `resumeClaim` -> `startRun` repeats steps 3-7 (`dispatcher.go:261-266`, `304-311`) |
| after relabel, before comment | `agent-running`, no pickup comment | `startRun` skips step 3, posts the comment |
| after comment, before `StartSession` | same | `startRun` calls `StartSession` |
| after `StartSession`, before `SetImplementing` | Session exists in kagent, Dispatcher forgot its id | `StartSession` is idempotent per Run id; kagent returns the existing Session without a second Turn ([adapter-kagent.md](adapter-kagent.md#startsession-idempotency-important-for-recovery)) |
| mid Turn | Run `implementing` in the DB | normal `TurnStatus` polling resumes |
| while `awaiting-ci` | Run `awaiting-ci` in the DB | `reconcileAwaitingCI` resumes |
| after `StartCIRound`, before `SendTurn` | Run `implementing` on a Turn nobody is working | `TurnStatus` shows the old task ended -> handed off "Turn ended without a valid Run Result" (not re-sent) |
| after `FinishRun`, before relabel/comment | Run finished, Ticket still `agent-running` | `completeHandOffs` |

`resumeClaim` also handles a repo that has since been removed from `FACTORY_REPOS`: `handOffError("Its repo is no longer opted in to the factory.")` (`dispatcher.go:310`).

Tests: `TestRunClaimedBeforeItsFirstTurnWasSentIsResumedAfterARestartWithoutDuplicates` (1604, four crash points), `TestRunInFlightWhenTheDispatcherRestartsCarriesOnToCompletionWithoutDuplicates` (1632), `TestRunWaitingOnCIIsWatchedAgainAfterARestart` (1675), `TestCrashBetweenStartingACIRoundAndSendingItsTurnDoesNotStrandTheRun` (1690).

## `reconcileRuns` (`dispatcher.go:253-301`)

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

### Operator stop and limits

| Function | Behaviour | Line |
|---|---|---|
| `operatorStopped` | `GetTicket`; true if `Closed` or no `agent-running` label | 315-321 |
| `cancelByOperator` | `CancelSession` (error aborts, retried next sweep); `Transcript` (on error stores text "transcript unavailable: ..."); `record(cancelled)` with `result.json` status `cancelled`. Writes **nothing** to the Ticket. | 325-334 |
| `overActiveTime` | true if `ActiveTime > 0`, `TurnStartedAt` set, and `now - TurnStartedAt > ActiveTime` (strictly greater) | 338-341 |
| `cancelOverLimit` | `CancelSession`, then `handOffError("Its Turn passed the Run Limit of N minutes of active time and was cancelled.")` | 345-351 |

Notes:
- Active time is per Turn, from when that Turn was sent. A CI Round resets it (`StartCIRound` sets `turn_started_at`); time in `awaiting-ci` is never counted.
- Re-labelling a running Ticket `ready-for-agent` counts as removing `agent-running`: the Run is cancelled, and in the same sweep the Ticket is claimed again as a fresh Run on the same branch (test at `dispatcher_test.go:349`).
- The first sweep that sees `agent-running` missing cancels. The GitHub adapter adds the new label before removing the old to avoid a false cancel ([adapter-github.md](adapter-github.md)).
- The spec's third Run Limit, spend, is not implemented anywhere in code (`RunLimits` has only `ActiveTime` and `CIRounds`, `config.go:22-25`).

## Branch naming (`branch.go`)

`<type>/kagent-<n>[-<slug>]` (`branchName`, line 15).

| Rule | Detail | Line |
|---|---|---|
| type | label `bug` -> `bugfix`; else `enhancement` -> `feat`; else `documentation` -> `docs`; else `chore` (first match in that order) | 23-33 |
| slug | lowercase title; only `a-z0-9` kept, any other run of characters becomes one `-`; leading/trailing dashes trimmed; empty slug means no suffix | 37-58 |
| slug length | max 40; if longer, cut at 40 and then back to the last `-` only if that dash is past position 20 | 9,50-56 |
| stored | named once at the first Run, saved in `runs.branch`; later Runs of the Ticket reuse it even if the title or labels change | `dispatcher.go:165-169` |
| legacy | Run with empty branch (before this feature) uses `agent/<n>` | 62-67 |

Tests: `TestBranchName`, `TestAgentBranchFallsBackForRunsFromBeforeNamedBranches` (`branch_test.go:5,27`), `TestRerunKeepsTheFirstRunsBranchWhenTheTicketIsRetitledAndRelabelled` (`dispatcher_test.go:917`).

## First Turn (`turn.go`)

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

- Comments include **all** comments, including the Dispatcher's own earlier ones (pickup, Hand-off, "will not work" comments). That is noise for the Coder ([roadmap](roadmap.md#b-known-gaps-in-the-code-and-live-runs)).
- The Run token is in the Turn text, so it is also in the stored transcript (`transcript.txt`). A token only works while its Run is `claimed` or `implementing` ([factory-tools.md](factory-tools.md)).
- `ciRoundTurn` (line 44) builds the CI Round message: see [ci-rounds-and-handoffs.md](ci-rounds-and-handoffs.md#ci-round-turn-text).
- Tests: `TestCoderGetsEverythingInTheFirstTurn` (228), `TestFirstTurnCarriesTheConfiguredRunLimits` (264), `TestFirstTurnIncludesTheFactoryContractChecks` (999).

## Config (`config.go`)

| Field | Default (`DefaultConfig`, line 46) | Settable from env? | Notes |
|---|---|---|---|
| `Repos []RepoConfig{Name, Agent}` | none | `FACTORY_REPOS` | `Agent` is the kagent Agent name in namespace `KAGENT_NAMESPACE` |
| `SweepInterval` | 60 s | `SWEEP_INTERVAL` | |
| `Limits.ActiveTime` | 60 min | **no** | change in code; 0 disables |
| `Limits.CIRounds` | 3 | **no** | change in code |
| `MaxConcurrentRuns` | 1 (manifest sets 3) | `MAX_CONCURRENT_RUNS` | below 1 is treated as 1 in `Sweep` |
| `SessionRetention` | 168 h | `SESSION_RETENTION` | 0 keeps Sessions for ever |
| `ProtectedPaths` | `factory-contract.yaml`, `.github/workflows/`, `.github/CODEOWNERS` | **no** | `ContractPath` constant in `contract.go:16` |

Labels (`config.go:6-11`): `ready-for-agent`, `agent-running`, `needs-info`, `ready-for-human`. Env wiring: [main-and-config.md](main-and-config.md).
