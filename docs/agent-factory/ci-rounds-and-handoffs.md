# CI Rounds and Hand-offs

Back to [README](README.md).

**Files covered:** `src/factory-dispatcher/dispatcher/ci.go`, `handoff.go`. (`ciRoundTurn` in `turn.go` is described here; `turn.go` itself is covered in [dispatcher-sweep-and-claim.md](dispatcher-sweep-and-claim.md#first-turn-turngo).)

## Awaiting CI

A Run reaches `awaiting-ci` when `report_result` says `done` ([factory-tools.md](factory-tools.md)). The Coder's Turn is over, the Session is suspended by kagent, and every sweep calls `reconcileAwaitingCI(run)` for it (`dispatcher.go:268-273`). There is no active-time limit in this state.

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

### Decision table (`reconcileAwaitingCI`, `ci.go:17-56`)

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

### `ciFailed` (`ci.go:77-99`)

| Condition | What happens | Line |
|---|---|---|
| always first | store `ci/after-round-<run.CIRounds>.json` with the failing results | 78-80 |
| `run.CIRounds >= Limits.CIRounds` (3) | `handOffError("Required checks are still failing after 3 CI Rounds: a, b.")` -> `ready-for-human` | 81-89 |
| else | `store.StartCIRound(run, now)`: state back to `implementing`, `ci_rounds + 1`, `turn_started_at = now` | 92-94 |
| `SendTurn(ciRoundTurn(run, CIRounds+1, limit, failing))` fails | `handOffError("The CI Round Turn could not be sent: <err>")` | 95-97 |

The Run goes back to `implementing` **before** the Turn is sent so the Coder's tool calls during that Turn are accepted. If the process dies between those two steps the Turn is never sent and the next sweep hands the Run off ("Turn ended without a valid Run Result"); it is not re-sent.

Limit semantics: 3 CI Rounds means up to 3 fix Turns; the fourth failure hands off (test `TestAFourthCIFailureHandsTheTicketToAHuman`, 1404).

### `ciPassed` (`ci.go:59-73`)

1. store `ci/after-round-<CIRounds>.json` with all results.
2. `GetTicket` for the title.
3. `UpsertPullRequest(Draft: false, body with summary)` -> PR marked ready for review.
4. `finish(Run, succeeded, {status: done, summary, submission_id})`: read transcript, write `transcript.txt` + `result.json`, `FinishRun`.

If step 4 fails (for example the transcript cannot be read), the PR is already ready and the Run stays `awaiting-ci`; the next sweep repeats steps 1-4 (all idempotent). Test `TestRunDoesNotEndWithoutItsArtifacts` (705).

Nothing is written to the Ticket on success: no comment, no label change.

### Log tail trimming (`trimLogTail`, `ci.go:112-124`)

| Step | Detail |
|---|---|
| adapter | keeps the last 16 KiB of the failed job's log (`github/forge.go:17,435-437`) |
| Dispatcher | if `len <= 4096` bytes: unchanged. Else take the last 4096 bytes, drop everything up to and including the first newline, drop leading UTF-8 continuation bytes, prefix `[earlier output trimmed]\n` |

Test: `TestCILogTailsAreTrimmedBeforeReachingTheCoder` (1456).

### CI Round Turn text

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

## Hand-offs

A Hand-off gives the Ticket back to a human. The branch and draft PR stay where they are.

### Causes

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

### Comment templates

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

### `handOff` sequence (`handoff.go:46-76`)

| Step | Detail |
|---|---|
| 1 | `Transcript`; on error use text `transcript unavailable: <err>` (a failing runtime is itself a reason to hand off) |
| 2 | put the comment into `result.HandOffComment` |
| 3 | `record`: write `transcript.txt`, `result.json`, then `FinishRun`. Ending the Run first is what makes the comment exactly-once |
| 4 | `completeHandOff`: `GetTicket`; if it has `agent-running` -> `ReplaceLabel(agent-running, <label>)`; if no existing comment has exactly this body -> `Comment` |

Step 4 is idempotent, so it can be repeated after a crash.

### Completing Hand-offs after a crash

`completeHandOffs` runs every sweep (`handoff.go:81-117`):

| Condition | What happens |
|---|---|
| for each repo: list Tickets labelled `agent-running`, `needs-info`, `ready-for-human` | list errors are collected per repo/label |
| `LatestRun` is `ErrUnknownRun` | skip (a human label on a Ticket the factory never ran) |
| latest Run is not `needs-info`/`handed-off` | skip |
| `handOffFinished`: Ticket lacks `agent-running` and has a comment starting `Run <id> needs more information` or `Run <id> has stopped` | skip (done) |
| else `storedHandOff`: read `result.json`; `handoff_comment` empty -> nothing to finish (Runs from before the field existed); else rebuild the Hand-off and `completeHandOff` | |

The replay uses the text saved in `result.json`, so it cannot drift from the original. Cost: one `LatestRun` query per labelled Ticket per sweep, plus the adapter's comment and dependency reads for each listed Ticket. Test: `TestFinishedHandOffsAreNotReadAgainOnLaterSweeps` (1776) checks that finished Hand-offs skip the artifact store.

### Rerun after a Hand-off

The human answers in a comment and re-labels the Ticket `ready-for-agent`. The next sweep claims it as a **new Run** (new Session, new token) on the **same branch**, starting from its current head, with the whole comment thread in the first Turn (tests `TestRerunAfterNeedsInfoContinuesFromTheAgentBranchHead`, 876, and `TestNeedsInfoPostsTheQuestionsAndRelabelsTheTicket`, 767). ADR 0005 chose this over resuming the old Session. A stale `needs-info` or `ready-for-human` label is not removed by the Dispatcher (code never removes it).

Other Hand-off tests: `TestBlockedHandsTheTicketToAHumanAndLeavesTheBranchAndPullRequest` (791), `TestTurnEndingWithoutARunResultHandsTheTicketToAHuman` (816), `TestRunErrorHandsTheTicketToAHumanWithTheError` (836), `TestSessionThatCannotStartHandsTheTicketToAHuman` (848), `TestTurnStillWorkingIsNotHandedOff` (861), `TestCrashDuringAHandOffIsFinishedAfterARestartExactlyOnce` (1706), `TestCrashDuringANeedsInfoHandOffStillPostsTheQuestions` (1726).
