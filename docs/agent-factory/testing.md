# Testing: Seam 1, the fakes, and the test index

Back to [README](README.md). Go test basics: [go-primer.md](go-primer.md#tests).

**Files covered** (`src/factory-dispatcher/dispatchertest/`): `clock.go`, `coder.go`, `forge.go`, `tools.go`, `postgres.go`, `s3.go`, `artifacts.go`; and the Dispatcher test files `dispatcher/dispatcher_test.go`, `dispatcher/branch_test.go`. (Tests for the adapters are covered in their own docs: [adapter-github.md](adapter-github.md), [adapter-kagent.md](adapter-kagent.md), [adapter-postgres-s3.md](adapter-postgres-s3.md), [main-and-config.md](main-and-config.md).)

## Principle

Tests drive the Dispatcher only through its outside surface and assert only what an outsider can see: **labels and comments on the Ticket, branch contents and PR state, Run Artifacts, Turns the Coder received, cancellations sent to the runtime**. They never assert on tables, state names or call order (spec, "Testing Decisions"). Every Dispatcher behaviour is therefore tested through one seam ("Seam 1"), not through unit tests of the state machine.

```mermaid
flowchart LR
  T["test (world)"] -->|"AddTicket, Advance clock,<br/>SetChecks, SetWorking"| F
  subgraph F["fakes"]
    FF["FakeForge<br/>real git repos on disk"]
    SC["ScriptedCoder<br/>fake AgentRuntime"]
    AS["FailingStore / MemStore"]
    CL["FakeClock"]
  end
  D["real Dispatcher + real Postgres<br/>(testcontainer)"] --> FF
  D --> SC
  D --> AS
  D --> CL
  SC -->|"real MCP over HTTP"| TL["Dispatcher.Tools() on httptest server"]
  TL --> D
  T -->|"Sweep, Wake, Serve"| D
  T -->|"assert on Ticket, PRs,<br/>branches, artifacts, Turns"| F
```

## The fakes (`dispatchertest/`)

| Fake | Replaces | Behaviour and knobs |
|---|---|---|
| `FakeForge` (`forge.go:19`) | `Forge` | Tickets, labels, comments, PRs, checks in memory; each repo is a **real git repository** in a temp dir, so bundles are really applied and fast-forward rules are real. `AddRepo`, `CommitToMain` (adds the Contract), `AddTicket`, `Ticket`, `Posted` (comments the Dispatcher posted), `Answer` (a human comment), `RemoveLabel`/`AddLabel`/`Retitle`/`Close` (act as the operator), `Bundle(base, commits...)` (plays the Coder: clones, commits, makes a bundle, fixed commit dates so rebuilt history stays fast-forwardable), `SetChecks(ref, results...)` (CI results; unreported = pending), `PullRequests`/`PullRequest`, `BranchSubjects`. Default branch is hard-wired to `main`. `ReplaceLabel` removes then adds. `ListTickets` filters by label and open itself, so the "label guard" proves the fake as much as the Dispatcher (ticket 04 note). |
| `ScriptedCoder` (`coder.go:32`) | `AgentRuntime` | Records every Turn (`Turns()`), runs `Script(ctx, turn)` synchronously inside `StartSession`/`SendTurn` (the Script makes real tool calls). Knobs: `SetWorking(true)` (Turn reports `working`), `Failure` (Turn reports `failed` with text), `StartError`, `SendError`, `DeleteError`. Records `Cancelled()` and `Deleted()`. `StartSession` is idempotent per Run id (as the real adapter must be). Session ids `session-N`. `Turn.Token()` parses `Run token:` from the Turn text. |
| `ToolClient` (`tools.go`) | the Coder's MCP client | Real MCP streamable-HTTP client against `Dispatcher.Tools()`: `SubmitChanges`, `ReportResult(args)` (arbitrary args to send invalid ones), `ToolNames`. Tool errors come back in `ToolResult.Error`. |
| `FakeClock` (`clock.go`) | `Clock` | `Now()` fixed at 2026-10-23 12:00 UTC; `Advance(d)` moves time and fires tickers; `Tickers()` lets a test wait until `Serve` registered its ticker. |
| `MemStore` / `FailingStore` (`artifacts.go`) | `ArtifactStore` | map in memory; `Keys()`, `Gets()` (every read, to prove a path skips S3); `FailingStore.SetDown(true)` makes `Put` fail. |
| `Postgres` (`postgres.go`) | the database | **real** `postgres:18-alpine` in a container, started once per test binary (`TestMain`); `NewDatabase(t)` gives each test its own empty database. |
| `S3Server` (`s3.go`) | S3 | SeaweedFS container `chrislusf/seaweedfs:latest` (unpinned; ticket 07 asked to pin a tag), used only by `s3store` tests. |

## The `world` helper (`dispatcher_test.go:38-206`)

| Helper | Meaning |
|---|---|
| `newWorld(t, mutate...)` | all fakes + real DB + a repo whose default branch already has the Contract in `contractYAML` (`requiredChecks: [ci-gate]`, `protectedPaths: [infra/, secrets.env]`, checks, setup); `mutate` edits the `Config` |
| `newWorldWithoutContract` | same, no Contract |
| `readyTicket(n)` | Ticket #n "Add a greeting", label `ready-for-agent`, one human comment; branch becomes `chore/kagent-<n>-add-a-greeting` (`branch7` const) |
| `sweep`, `sweepTwice` | call `Sweep` once / twice, fail on error (two sweeps = claim, then reconcile) |
| `w.coderDoes(fn)` | set the Script: `fn` runs on each Turn with a connected `ToolClient` |
| `submitThen`, `coderSubmitsAndReportsDone`, `reports`, `submitFiles` | canned Coder behaviours |
| `handedOff(n, label)` | asserts label alone and exactly one Hand-off comment after the pickup, returns it |
| `cancelled(n)` | asserts cancel + only the pickup comment + `result.json` says cancelled |
| `artifact(key)`, `runPrefix(n)` | read an S3-key from the fake store; find the Run id from the pickup comment |
| `restart`, `crashAt(point)`, `sweepUntilCrash` | simulate the process dying at `relabel`, `comment`, `comment-error`, `start-session`, `after-start-session`, `send-turn` (a wrapper panics with `crashed`; `restart` builds a fresh Dispatcher on the same DB, forge and runtime) |
| `waitFor(cond)` | poll up to 5 s (for `Serve` goroutine tests) |

## Add a test

1. Pick the behaviour and write the observable outcome first (a label, a comment text, a Turn, a branch).
2. `w := newWorld(t, func(c *dispatcher.Config){ ... })` for any config change.
3. Arrange: `w.forge.AddTicket(readyTicket(7))`; script the Coder with `w.coderDoes(...)` or hold it with `w.coder.SetWorking(true)`; set CI with `w.forge.SetChecks(t, repo, branch7, failed("ci-gate", "log"))`.
4. Act: `sweepTwice(t, w)`; move time with `w.clock.Advance(...)`; simulate the operator with `w.forge.RemoveLabel/Close`.
5. Assert through the forge, coder and artifacts only (`w.forge.Ticket`, `w.forge.Posted`, `w.coder.Turns`, `w.coder.Cancelled`, `w.artifact`).
6. If you add a port method, add it to the real adapter, `FakeForge`/`ScriptedCoder`, and the adapter's own test.
7. Mutation-check: temporarily break the code and confirm the test fails (the repo did this for early guards, ticket 04).

```go
func TestMyBehaviour(t *testing.T) {
    w := newWorld(t)
    w.forge.AddTicket(readyTicket(7))
    w.coder.SetWorking(true)
    sweepTwice(t, w)
    // ... assert on w.forge.Ticket(repo, 7).Labels, w.coder.Turns(), w.forge.Posted(repo, 7)
}
```

## Running

```sh
cd src/factory-dispatcher
go test ./...                   # Docker needed for Postgres (dispatcher) and SeaweedFS (s3store)
go test ./github ./kagent ./cmd/...   # no Docker needed (kagent uses an in-process fake gRPC server)
go test ./dispatcher -run 'CIRound|Fourth' -v
KAGENT_LIVE_ADDR=localhost:18083 KAGENT_LIVE_AGENT=snapshot-check go test ./kagent -run Live -v
```

`git` must be installed (the fakes shell out to it). There is no CI pipeline for the Go code in this repo (see [roadmap](roadmap.md)); tests run only when someone runs them. `go build ./...` and `go vet ./...` pass at `e07df43`.

## Test index by behaviour (`dispatcher_test.go`; line numbers)

| Behaviour | Tests |
|---|---|
| Claim and pickup | `TestSweepClaimsAReadyTicket` 208; `TestTicketsThatAreNotReadyOnOptedInReposAreLeftAlone` 296; `TestSweepingAgainDoesNotStartASecondRun` 324; `TestTheSessionIsNamedAfterTheTicketAndTheRun` 1814 |
| First Turn | `TestCoderGetsEverythingInTheFirstTurn` 228; `TestFirstTurnCarriesTheConfiguredRunLimits` 264; `TestFirstTurnIncludesTheFactoryContractChecks` 999 |
| Serve / Wake | `TestServeSweepsAtStartAndThenOnTheConfiguredInterval` 372; `TestWakeSweepsWithoutWaitingForTheInterval` 399 |
| Submissions and PR | `TestFirstSubmissionPushesTheBranchAndOpensADraftPullRequest` 443; `TestSecondSubmissionUpdatesTheSameBranchAndPullRequest` 489; `TestDoneResultPutsTheSummaryInThePullRequestAndStopsTakingCalls` 534; `TestThePullRequestNamesTheSession` 1827 |
| Tool validation | `TestInvalidResultsAreRejectedWithAnError` 570; `TestToolCallsWithUnknownTokensAreRejected` 608; `TestCoderCanOnlySubmitAndReport` 688 |
| Run Artifacts | `TestSucceededRunLeavesItsArtifactsUnderItsPrefix` 649; `TestRunDoesNotEndWithoutItsArtifacts` 705 |
| Hand-offs | `TestNeedsInfoPostsTheQuestionsAndRelabelsTheTicket` 767; `TestBlockedHandsTheTicketToAHumanAndLeavesTheBranchAndPullRequest` 791; `TestTurnEndingWithoutARunResultHandsTheTicketToAHuman` 816; `TestRunErrorHandsTheTicketToAHumanWithTheError` 836; `TestSessionThatCannotStartHandsTheTicketToAHuman` 848; `TestTurnStillWorkingIsNotHandedOff` 861 |
| Reruns and branches | `TestRerunAfterNeedsInfoContinuesFromTheAgentBranchHead` 876; `TestRerunKeepsTheFirstRunsBranchWhenTheTicketIsRetitledAndRelabelled` 917; `branch_test.go`: `TestBranchName` 5, `TestAgentBranchFallsBack...` 27 |
| Factory Contract | `TestTicketOnARepoWithoutAFactoryContractIsNeverClaimed` 959; `...InvalidFactoryContract...` 981; `TestContractWithAMalformedProtectedPathPatternIsInvalid` 1111; `TestContractWithoutRequiredChecksIsNeverClaimed` 1125 |
| Protected Paths | `...DefaultProtectedPathIsRejected` 1043; `...ContractProtectedPathIsRejected` 1067; `...ModifyingAnExistingProtectedFileIsRejected` 1087; `...OutsideProtectedPathsIsStillAccepted` 1098; `...ThenPutsItBackIsRejected` 1140 |
| Limits and stopping | `TestTurnPastTheActiveTimeLimitIsCancelledAndHandedToAHuman` 1164; `TestRemovingAgentRunningCancelsTheRunAndChangesNoLabels` 1205; `TestClosingTheTicketCancelsTheRun` 1221; `TestCancelledTicketCanBeClaimedAgain` 1236; `TestToolCallsAfterTheOperatorStoppedTheRunAreRejected` 1255; `TestRelabellingARunningTicketReadyCancelsItsRunAndStartsAFreshOne` 349 |
| CI | `TestFailingChecksSendACIRoundTurnInTheSameSession` 1320; `TestGreenChecksMarkThePullRequestReadyAndSucceedTheRun` 1346; `TestCIRoundsAreFixedAndGreenAfterwardsSucceeds` 1380; `TestAFourthCIFailureHandsTheTicketToAHuman` 1404; `TestTimeWaitingOnCIDoesNotCountAsActiveTime` 1430; `TestCILogTailsAreTrimmedBeforeReachingTheCoder` 1456; `TestOperatorCanStopARunWaitingOnCI` 1475; `TestCIRoundTurnThatEndsWithoutAResultHandsTheTicketToAHuman` 1490 |
| Frontier and cap | `TestReadyTicketWithAnOpenBlockerWaitsAndStartsOnTheFirstSweepAfterItCloses` 1510; `TestWithTheCapAtOneOnlyTheOlderFrontierTicketRunsUntilItsRunEnds` 1537; `TestTheCapIsConfigurable` 1562; `TestConcurrentSweepsNeverCreateTwoRunsForOneTicketOrExceedTheCap` 1578; `TestOlderTicketsGoFirstByCreationTimeNotByNumber` 1757 |
| Restart and crash recovery | `TestRunClaimedBeforeItsFirstTurnWasSentIsResumed...` 1604; `TestRunInFlightWhenTheDispatcherRestarts...` 1632; `TestRunWaitingOnCIIsWatchedAgainAfterARestart` 1675; `TestCrashBetweenStartingACIRoundAndSendingItsTurnDoesNotStrandTheRun` 1690; `TestCrashDuringAHandOffIsFinishedAfterARestartExactlyOnce` 1706; `TestCrashDuringANeedsInfoHandOffStillPostsTheQuestions` 1726; `TestFinishedHandOffsAreNotReadAgainOnLaterSweeps` 1776; `TestClaimCancelledByTheOperatorBeforeItsSessionStartedKeepsAResult` 1794 |
| Session reaper | `TestAFinishedRunsSessionIsDeletedOnlyAfterTheRetention` 1861; `TestASessionThatCannotBeDeletedIsRetriedAndHoldsUpNothing` 1884; `TestZeroRetentionKeepsSessionsForEver` 1910 |

## Coverage gaps worth knowing

- The fakes behave better than reality in places: `ScriptedCoder` runs the Coder synchronously and its Turn is already `ended` when a sweep reads it; `FakeForge` has no pagination, rate limits or eventual consistency.
- Not covered by any automated test: `main.go` wiring, the manifests, Cilium policies, the real kagent behaviour beyond `TestLive` (manual), the Dockerfile, the shell scripts.
- Data race checking (`-race`) is not part of any documented command.
