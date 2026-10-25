# Factory tools: `submit_changes` and `report_result`

Back to [README](README.md).

**Files covered:** `src/factory-dispatcher/dispatcher/tools.go`.

The Dispatcher serves an MCP server (official Go SDK, streamable HTTP) at `/mcp` (`main.go:95`). kagent registers it for the Coder as a `RemoteMCPServer` named `factory-tools` (`deploy/factory-dispatcher/coder.yaml:19-29`). The Coder sees exactly two tools (test `TestCoderCanOnlySubmitAndReport`, `dispatcher_test.go:688`). The request body is capped at 32 MiB (`tools.go:15,34`), because a git bundle travels base64-encoded.

**Authority is the Run token**, not the network: the tool origin carries no credential (`coder.yaml:31-32`). Whoever knows a token of a `claimed` or `implementing` Run can call the tools for it. The token is given to the Coder in the first Turn (so it is also in the stored transcript; it is dead once the Run leaves `claimed`/`implementing`).

## Common gate: `activeRun` (`tools.go:114-134`)

Both tools call it first.

| Condition | Error text returned to the Coder |
|---|---|
| token unknown (`ErrUnknownRun`) | `unknown Run token` |
| store error | the error as is |
| Run state is not `claimed`/`implementing` (`RunState.Active`) | `this Run has finished or is waiting on CI, and accepts no more calls` |
| `GetTicket` fails | the error as is |
| Ticket closed or lacks `agent-running` | `the operator has stopped this Run and it accepts no more calls` |

So an `awaiting-ci` Run cannot submit; a CI Round puts it back to `implementing` before the Turn is sent so its calls work (`ci.go:90-94`). One GitHub read (`GetTicket`, plus comment and dependency calls inside the adapter) happens on every tool call.

## `submit_changes(run_token, base_commit, bundle)` (`tools.go:50-91`)

Input fields are all required (no `omitempty`): `run_token`, `base_commit`, `bundle` (base64 git bundle made with `git bundle create out HEAD ^<base>`). Missing fields are rejected by the MCP schema before the handler runs.

Checks, in order. The first failure returns and **nothing after it runs**.

| # | Check | Error text | Line |
|---|---|---|---|
| 1 | `activeRun` | see above | 51-54 |
| 2 | `base_commit` equals the Run's `BaseCommit` exactly | `base_commit "<x>" is not this Run's base commit <sha>` | 55-57 |
| 3 | bundle decodes as base64 and is non-empty | `bundle must be a non-empty base64-encoded git bundle` | 58-61 |
| 4 | Protected Paths ([below](#protected-path-check)) | see below | 62-64 |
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
- `PushSubmission` cannot verify the bundle's own base equals the Run base (the port does not pass it). Git only refuses if the bundle's prerequisites are missing from the repo.

### Protected Path check (`checkProtectedPaths`, `tools.go:96-110`)

| Condition | Error text |
|---|---|
| `LoadContract` fails (missing, invalid, GitHub error) | `cannot check Protected Paths, so nothing was pushed: <err>` |
| `SubmissionPaths` fails | `could not read the paths in the bundle: <err>` |
| any changed path is protected | `the Submission touches Protected Paths, so nothing was pushed. Remove these changes, or report blocked if the Ticket needs them: <path>, <path>` (sorted, every refused path) |

The Contract is re-read from the default branch on every call, so a Contract that breaks mid-Run rejects the Submission. Matching rules: [factory-contract-and-protected-paths.md](factory-contract-and-protected-paths.md). "Changed paths" are every path touched by any commit in `base..bundle HEAD`, renames split, merge commits diffed against each parent: a path changed and later restored is still refused, and a merge of `main` brings in `main`'s changed paths.

## `report_result(run_token, status, summary, questions?, submission_id?)` (`tools.go:161-206`)

Checks, in order:

| # | Check | Error text | Line |
|---|---|---|---|
| 1 | `activeRun` | see above | 162-165 |
| 2 | `validateReport` ([table](#validatereport)) | see below | 166-168 |
| 3 | status `needs_info` or `blocked`: build the Hand-off and run it; return `{recorded: true}` | Hand-off errors surface to the Coder | 171-182 |
| 4 | status `done`: Submission must exist for this Run (`store.Submission`) | `submission_id "<id>" is not a Submission of this Run` | 183-186 |
| 5 | `GetTicket` | adapter error | 190-193 |
| 6 | `UpsertPullRequest(Draft: true, body includes "## Summary")` | adapter error | 194-199 |
| 7 | `store.AwaitCI(run, submission_id, summary)`: Run -> `awaiting-ci` | store error | 202-204 |

### `validateReport` (`tools.go:209-227`)

| Condition | Error text |
|---|---|
| status `done` and `submission_id` empty | `status done requires submission_id: call submit_changes first and pass its submission_id` |
| status `needs_info` and `questions` empty | `status needs_info requires at least one entry in questions` |
| status `blocked` | accepted |
| any other status | `status "<x>" is invalid: use done, needs_info or blocked` |
| `summary` empty after trimming | `summary must not be empty` |

Status check comes first, then summary.

### What each status does

| Status | Run -> | Ticket | Comment | Code |
|---|---|---|---|---|
| `done` | `awaiting-ci` | stays `agent-running`; PR stays draft | none yet | 183-205 |
| `needs_info` | `needs-info` | `agent-running` -> `needs-info` | "Run X needs more information before it can continue." + summary + numbered questions + how to resume | `handoff.go:21`, `tools.go:172-173` |
| `blocked` | `handed-off` | -> `ready-for-human` | "Run X has stopped and handed this Ticket back. The Coder reported it is blocked." + summary + branch note | `handoff.go:32`, `tools.go:174-175` |

Hand-off details: [ci-rounds-and-handoffs.md](ci-rounds-and-handoffs.md).

## Failure/edge behaviour worth knowing

| Situation | Result |
|---|---|
| Coder never calls `report_result`, Turn ends | next sweep hands off `ready-for-human` ("Its Turn ended without a valid Run Result.") |
| Coder calls `report_result` done twice | second call is refused (`awaiting-ci` is not active) |
| Coder calls `submit_changes` while `awaiting-ci` | refused until a CI Round starts |
| `report_result` done with a Submission from an earlier submit (not the latest) | accepted; CI watches that Submission's head (`run.SubmissionID`) |
| Late call after the operator stopped the Run | refused with the "operator has stopped" text, nothing pushed (test `TestToolCallsAfterTheOperatorStoppedTheRunAreRejected`, 1255) |

## Pull request body (`pullRequestBody`, `tools.go:137-147`)

```
Closes #<ticket>

Run: <run id>
Session: <session id>        (omitted if the Run has no Session id yet)

## Summary                    (omitted when summary is empty)

<summary>
```

Title = the Ticket title. The PR is authored by the GitHub App. `Closes #n` means merging the PR closes the Ticket.

Tests: `TestFirstSubmissionPushesTheBranchAndOpensADraftPullRequest` (443), `TestSecondSubmissionUpdatesTheSameBranchAndPullRequest` (489), `TestDoneResultPutsTheSummaryInThePullRequestAndStopsTakingCalls` (534), `TestInvalidResultsAreRejectedWithAnError` (570), `TestToolCallsWithUnknownTokensAreRejected` (608), `TestThePullRequestNamesTheSession` (1827).
