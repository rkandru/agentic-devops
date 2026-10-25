# Ports, Run states, Run Artifacts, Postgres columns

Back to [README](README.md).

**Files covered** (`src/factory-dispatcher/dispatcher/`): `ports.go`, `artifacts.go`, `reap.go`. The SQL itself (`postgres/store.go`) is in [adapter-postgres-s3.md](adapter-postgres-s3.md); this page explains the columns and states it stores.

## Ports (`ports.go`)

The Dispatcher touches the outside world only through these interfaces ([go-primer.md](go-primer.md#ports-interfaces)).

### `Forge` (`ports.go:46-78`), real: [adapter-github.md](adapter-github.md)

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

### `AgentRuntime` (`ports.go:108-126`), real: [adapter-kagent.md](adapter-kagent.md)

| Method | Contract |
|---|---|
| `StartSession(agent, runID, name, firstTurn)` | create Session and send the first Turn; **idempotent per `runID`** (repeat returns the Session, sends nothing) |
| `TurnStatus(sessionID)` | `working`, `ended` (finished, with or without a Run Result), or `failed` (+ error text) |
| `SendTurn(sessionID, turn)` | later Turn into the same Session (CI Round) |
| `CancelSession(sessionID)` | cancel the current Turn's task |
| `Transcript(sessionID)` | conversation as text |
| `DeleteSession(sessionID)` | delete; an already-gone Session is not an error |

The spec also wanted "token usage" on this port. It is not there (see [roadmap](roadmap.md)).

### `ArtifactStore`, `Clock`, `Store`

| Port | Methods | Real |
|---|---|---|
| `ArtifactStore` (147) | `Put(key, data)`, `Get(key)`; only the Dispatcher writes | `s3store.Store` |
| `Clock` (153) | `Now()`, `NewTicker(d)` (channel + stop func) | `realClock` in `main.go` |
| `Store` (211-240) | `CreateRun`, `SetImplementing`, `AwaitCI`, `StartCIRound`, `ActiveRuns`, `LatestRun`, `RunByToken`, `AddSubmission`, `Submission`, `FinishRun`, `RunsToReap`, `MarkSessionDeleted` | `postgres.Store` |

Errors: `ErrActiveRun` (a second unfinished Run for a Ticket), `ErrUnknownRun`, `ErrUnknownSubmission` (`ports.go:208,252-253`).

### Types

| Type | Meaning |
|---|---|
| `Ticket` (19) | repo, number, title, body, labels, `Closed`, `CreatedAt`, comments, `BlockedBy []int` (same-repo open blockers) |
| `Comment` (13) | `Author`, `Body` |
| `Run` (160) | one attempt; fields map to DB columns below |
| `Submission` (243) | `ID`, `RunID`, `Head` (pushed commit), `PullRequestURL` |
| `PullRequest` (97) | repo, number, URL, head branch, title, body, draft |
| `CheckResult` (90) | name, state `pending/passed/failed`, `LogTail` |
| `TurnStatus` (141) | state + error |

## Run states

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

## Run Artifacts (`artifacts.go`)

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

## Session reaper (`reap.go`)

`reapSessions` runs every sweep (step 3 of `Sweep`).

| Condition | What happens | Line |
|---|---|---|
| `SessionRetention <= 0` | nothing (Sessions kept for ever) | 13-15 |
| otherwise | `store.RunsToReap(now - retention)`: terminal Runs, `session_id <> ''`, `session_deleted_at IS NULL`, `COALESCE(finished_at, created_at) < cutoff`, oldest first | 16 |
| `DeleteSession` fails | error collected, Run left for next sweep, others continue | 22-25 |
| deleted | `MarkSessionDeleted` sets `session_deleted_at = now()` | 26 |

The transcript in S3 is kept regardless. Tests: `TestAFinishedRunsSessionIsDeletedOnlyAfterTheRetention` (1861), `TestASessionThatCannotBeDeletedIsRetriedAndHoldsUpNothing` (1884), `TestZeroRetentionKeepsSessionsForEver` (1910). Never seen live (ran only in tests).

## Postgres: `runs` columns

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
