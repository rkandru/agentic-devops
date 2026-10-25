# Adapters and tests

Part of the Agent Factory docs ([README](README.md) has the overview). The adapters implement the Dispatcher's ports (defined in [dispatcher.md section 3](dispatcher.md#3-run-lifecycle-ports-and-store)) against GitHub, kagent, Postgres and S3. Section 4 explains how every behaviour is tested.

**Files covered** (under `src/factory-dispatcher/`; each file is in exactly one section):
- Section 1: `github/app.go`, `github/client.go`, `github/git.go`, `github/forge.go`, `github/forge_test.go`
- Section 2: `kagent/runtime.go`, `kagent/sessions.go`, `kagent/push.go`, `kagent/transcript.go`, `kagent/runtime_test.go`, `kagent/transcript_test.go`, `kagent/live_test.go`
- Section 3: `postgres/store.go`, `s3store/store.go`, `s3store/store_test.go`
- Section 4: `dispatchertest/clock.go`, `dispatchertest/coder.go`, `dispatchertest/forge.go`, `dispatchertest/tools.go`, `dispatchertest/postgres.go`, `dispatchertest/s3.go`, `dispatchertest/artifacts.go`; `dispatcher/dispatcher_test.go`, `dispatcher/branch_test.go`

The tests of `cmd/factory-dispatcher` are in [dispatcher.md section 7](dispatcher.md#tests-settings_testgo).

## Contents

- [1. GitHub adapter (Forge)](#1-github-adapter-forge): [Authentication (`app.go`)](#authentication-appgo) · [HTTP client (`client.go`)](#http-client-clientgo) · [Methods](#methods) · [Git work (`git.go`)](#git-work-gitgo) · [Cost per sweep](#cost-per-sweep) · [Tests (`forge_test.go`, no network; fake API server plus real local git remotes)](#tests-forge_testgo-no-network-fake-api-server-plus-real-local-git-remotes)
- [2. kagent adapter (AgentRuntime)](#2-kagent-adapter-agentruntime): [What kagent alpha16 actually serves](#what-kagent-alpha16-actually-serves) · [Methods (`runtime.go`)](#methods-runtimego) · [Push callbacks (`push.go`)](#push-callbacks-pushgo) · [Sessions (`sessions.go`)](#sessions-sessionsgo) · [Transcript renderer (`transcript.go`)](#transcript-renderer-transcriptgo) · [Tests and the live test](#tests-and-the-live-test)
- [3. Postgres Store and S3 ArtifactStore](#3-postgres-store-and-s3-artifactstore): [Postgres Store (`postgres/store.go`)](#postgres-store-postgresstorego) · [S3 ArtifactStore (`s3store/store.go`)](#s3-artifactstore-s3storestorego)
- [4. Testing: Seam 1, the fakes, and the test index](#4-testing-seam-1-the-fakes-and-the-test-index): [Principle](#principle) · [The fakes (`dispatchertest/`)](#the-fakes-dispatchertest) · [The `world` helper (`dispatcher_test.go:38-206`)](#the-world-helper-dispatcher_testgo38-206) · [Add a test](#add-a-test) · [Running](#running) · [Test index by behaviour (`dispatcher_test.go`; line numbers)](#test-index-by-behaviour-dispatcher_testgo-line-numbers) · [Coverage gaps worth knowing](#coverage-gaps-worth-knowing)

## 1. GitHub adapter (Forge)

The Dispatcher acts as a **GitHub App** (`rkandru-agent-factory`), installed only on the opted-in repos. Permissions (ticket 02): Contents and Pull requests write, Issues write, Checks and Actions read, plus implicit Metadata read. It is the only writer to GitHub (ADR 0003).

### Authentication (`app.go`)

```mermaid
sequenceDiagram
  participant F as Forge call
  participant A as appAuth
  participant G as api.github.com
  F->>A: token(repo)
  alt cached and more than 5 min left
    A-->>F: cached installation token
  else
    A->>A: sign App JWT (RS256, iat now-1m, exp now+9m, iss appId)
    A->>G: GET /repos/repo/installation (Bearer App JWT)
    A->>G: POST /app/installations/id/access_tokens
    A-->>F: token (cached per repo until expiry)
  end
```

| Detail | Behaviour | Line |
|---|---|---|
| private key | PEM, PKCS#1 or PKCS#8 RSA; anything else is an error at startup | `app.go:49-66` |
| token cache | one installation token **per repo**; renewed when less than 5 min remain | 23,93 |
| lock | one mutex around the whole lookup including the two network calls, so a slow mint delays token lookups for other repos | 91-92 |
| failures | `find the App's installation on <repo>: ...` (App not installed there) or `mint an installation token for <repo>: ...` | 104,111 |

### HTTP client (`client.go`)

| Item | Behaviour | Line |
|---|---|---|
| headers | `Accept: application/vnd.github+json` (override for raw file reads), `X-GitHub-Api-Version: 2022-11-28`, `Authorization: Bearer <token>` | 59-64 |
| non-2xx | `*APIError{Method, Path, Status, Body}`, body cut at 512 bytes; `isNotFound` tests for 404 | 25-38,77-83 |
| pagination | `getAll` follows `Link: rel="next"` until none | 104-122 |
| timeout | 60 s per request (`newHTTPClient`) | 129 |
| retries / rate limits | none. A 403/429 is just an error and the sweep tries again next interval | - |

### Methods

| Port method | GitHub calls | Conditions / notes | Line |
|---|---|---|---|
| `ListTickets(repo, label)` | `GET /repos/{r}/issues?state=open&labels=<label>&sort=created&direction=asc&per_page=100` (paged); then per issue: comments (paged) and `dependencies/blocked_by` (paged) | issues that are pull requests are skipped (`pull_request` present). **Any error on any one issue aborts the whole list** (returns `nil, err`). | 149-171 |
| `GetTicket(repo, n)` | `GET /repos/{r}/issues/{n}` then the same comments and dependencies reads | open or closed (`Closed = state == "closed"`) | 174-180 |
| ticket assembly (`ticket`) | comments -> `Comment{Author: login, Body}`; labels -> names | **all comments**, including the Dispatcher's own | 98-146 |
| Blocking Edges | each `blocked_by` entry: `closed` -> dropped; `open` and `repository_url` ends with `/repos/<repo>` -> `BlockedBy` gets its number; `open` in another repo -> **error** `... is blocked by #N in another repository (...), which the factory does not support` | 132-145 |
| `ReplaceLabel(remove, add)` | `POST .../issues/{n}/labels {labels:[add]}` first, then `DELETE .../labels/{remove}` (404 ignored) | add before remove so a Ticket never has neither (the Dispatcher cancels a Run the first time it sees `agent-running` missing); the two calls are not atomic | 185-195 |
| `Comment` | `POST .../issues/{n}/comments` | | 198 |
| `DefaultBranchHead` | `GET /repos/{r}` for `default_branch`, then `BranchHead` | error if the branch is missing | 203-216 |
| `BranchHead(repo, branch)` | `GET /repos/{r}/git/ref/heads/{branch}` | 404 -> `ok=false`, no error | 229-243 |
| `ReadFile(repo, path)` | `GET /repos/{r}/contents/{path}` with `Accept: application/vnd.github.raw+json`, no `ref` (so the default branch, whatever its name) | 404 -> `ok=false` | 247-260 |
| `SubmissionPaths` | git (below): fetch bundle into a scratch ref, `git log --format= --name-only --no-renames -m -z <base>..<ref>` | NUL-separated paths; scratch ref deleted afterwards | 265-285 |
| `PushSubmission` | git: fetch bundle, `git push -q <remote> <sha>:refs/heads/<branch>` | **not forced**: existing branch must fast-forward; pushing the same commit twice is a no-op | 290-305 |
| `UpsertPullRequest` | see below | | 316-359 |
| `CheckRuns` | see below | | 377-424 |

#### Pull requests (`UpsertPullRequest`)

| Condition | What happens | Line |
|---|---|---|
| `GET /repos/{r}/pulls?state=open&head=<owner>:<branch>` finds none | `GET /repos/{r}` for the default branch, then `POST /pulls` with title, body, head, base, `draft` as requested | 322-338 |
| one exists | `PATCH /pulls/{n}` with title and body (always), and if its `draft` differs from the request: GraphQL `markPullRequestReadyForReview` or `convertPullRequestToDraft` on its `node_id` (REST cannot change draft state) | 339-356 |
| GraphQL returns `errors` | error `github graphql: <first message>` | 361-374 |
| result | `Number` and `URL` filled in | 357-358 |

Only **open** PRs are matched: after a merge or close, the next Submission on that branch opens a new PR. The PR is "authored by the App" simply because the installation token creates it.

#### Check runs (`CheckRuns`)

`GET /repos/{r}/commits/{sha}/check-runs?per_page=100` (paged). For each requested name, take the run with the **highest id** having that name:

| Latest run for the name | Result |
|---|---|
| none, or `status != completed` | `pending` |
| `completed` and conclusion `success`, `neutral` or `skipped` | `passed` |
| `completed`, any other conclusion (`failure`, `cancelled`, `timed_out`, `action_required`, ...) | `failed`, with `LogTail` |

`logTail`: `GET /repos/{r}/actions/jobs/{id}/logs` (for Actions the check run id is the job id); if that errors or is blank, falls back to the check's own `output.title/summary/text`; then keeps the last 16 KiB and trims whitespace. The Dispatcher trims to 4 KiB later ([dispatcher.md section 5](dispatcher.md#5-ci-rounds-and-hand-offs)).

### Git work (`git.go`)

Bundles are "thin" (`HEAD ^base`): applying one needs the base commit's objects. So the Forge keeps one **bare clone per repo** under `GIT_CACHE_DIR` (`/var/cache/factory`, an `emptyDir` in the pod) as `<owner>__<repo>.git`.

| Step (`withRepo`, `git.go:39-71`) | Detail |
|---|---|
| lock | one mutex per repo; two operations on the same repo run one at a time |
| init | `git init --bare` if the directory does not exist |
| credentials | installation token as `Authorization: Basic base64("x-access-token:<token>")` via `GIT_CONFIG_COUNT/KEY_0/VALUE_0=http.extraheader` in the environment, not on a command line |
| refresh | `git fetch -q --no-tags <remote> +refs/heads/*:refs/remotes/origin/*` before every use |
| `fetchBundle` | writes the bundle to a temp file, `git fetch -q --no-tags <file> HEAD:refs/submissions/<rand>`; error text `read the bundle (does it build on a commit of the repo?): ...` if prerequisites are missing; returns the ref and its SHA |

`PushSubmission` does not know the Run's base commit: it only needs the bundle's prerequisites to exist in the cache. A bundle built on some other commit of the repo (for example current `main`) would be accepted and pushed if it is a fast-forward of the branch or the branch does not exist yet.

The cache is lost on pod restart and rebuilt on first use (full fetch).

### Cost per sweep

Per sweep and repo: 1 list call + (2 reads per listed Ticket) for `ready-for-agent`; the same for each of the three Hand-off labels; 1 `GetTicket` (+2 reads) per unfinished Run and per blocker; check-run reads per `awaiting-ci` Run. The installation token is cached. There is no conditional-request caching or backoff, and tool calls add a `GetTicket` each. See [roadmap](status-and-roadmap.md#2-roadmap-pending-work-known-gaps-production-grade-items) (rate limits).

### Tests (`forge_test.go`, no network; fake API server plus real local git remotes)

| Test (line) | Checks |
|---|---|
| `TestTicketsCarryOpenBlockingEdgesAndComments` (109) | open blocker kept, closed dropped, PRs skipped, comments carried; a blocker in another repo fails `GetTicket` |
| `TestGetTicketReturnsClosedTickets` (144) | `Closed` set |
| `TestReplaceLabelAddsBeforeRemoving` (155) | POST before DELETE; 404 on delete tolerated |
| `TestReadFileUsesTheDefaultBranch` (172) | no `ref` parameter; missing file is `ok=false` |
| `TestSubmissionPathsAndPush` (190) | renames show both ends; added-then-removed path still listed; push; repeat push no-op; bundle on unknown base refused |
| `TestUpsertPullRequestCreatesThenMarksReady` (249) | create draft on default branch; then GraphQL ready mutation |
| `TestCheckRuns` (292) | failed with log tail, passed, in-progress and unreported both pending |
| `TestInstallationTokenIsCachedAndAuthenticatesAsTheApp` (318) | one mint for three calls; JWT has three parts |

Not covered by tests: pagination across pages, GraphQL `convertPullRequestToDraft`, `DefaultBranchHead` error paths, the log fallback.

## 2. kagent adapter (AgentRuntime)

### What kagent alpha16 actually serves

Facts the code encodes (checked live on kagent 1.0.0-alpha16 unless noted):

| Fact | Consequence in code |
|---|---|
| The controller (`kagent-controller.kagent.svc:8083`) serves **A2A 1.0 over gRPC**, not JSON-RPC, plaintext, no auth in phase 1 | `grpc.NewClient(addr, insecure)`; transport from `a2agrpc.NewGRPCTransport` (`runtime.go:77-83`) |
| Routing: `SendMessageRequest.Tenant = "<namespace>/<agent>"`, `Message.ContextID = <Session id>` | `send` (`runtime.go:140-155`) |
| A **Session must exist first**, created through `kagent.api.v1.SessionService/CreateSession`. Its `request_id` is the Run id, which makes creation idempotent. Unknown `contextId` gives "task not found" | `createSession` (`sessions.go:99`) |
| Each Turn is a **new A2A task** in the same Session. Task ids are time-ordered (UUIDv7), so sorting ids sorts by time | `tasks` sorts by id; `newestTask` = last (`runtime.go:258,262-272`) |
| kagent's `SessionService` proto is not published as a Go module | field numbers are hand-written as dynamic protobuf descriptors (`sessions.go:27-66`), read from `kagent/api/v1/sessions.proto` of the alpha16 CLI; unused fields are skipped on decode |
| Completion is pushed: kagent POSTs the task update to the registered URL | `PushConfig{URL: <CALLBACK_BASE>/push/<sessionId>}` (`runtime.go:148`). A `token` field in the push config is refused by kagent, so none is sent |
| Output is streamed as one artifact per token fragment plus separate Data artifacts for tool calls/results, ordered by metadata `kagent.dev/a2a/timeline-position` | transcript renderer |
| Codex tasks report no token usage | no usage on the port; spend limits cannot be enforced from kagent |

### Methods (`runtime.go`)

| Method | Steps | Failure behaviour | Line |
|---|---|---|---|
| `New` | requires `Addr`, `Namespace`, `CallbackBase`, `Issuer` (else error); JWKS URL defaults to `Issuer + /.well-known/jwks.json`; connection is lazy (an unreachable controller shows on first call) | startup error | 64-88 |
| `StartSession(agent, runID, name, firstTurn)` | 1 `createSession(request_id = runID, name)`; 2 remember tenant `namespace/agent`; 3 `ListTasks` for the Session; 4 **if any task exists, return the id without sending**; 5 else `send` the first Turn | any error returned to the Dispatcher, which hands the Run off ("The Session could not be started") | 98-116 |
| `send` | A2A `SendMessage` with `ReturnImmediately: true` and the push URL; does not wait for the Coder | `send turn to session <id>: ...` | 140-155 |
| `SendTurn` | resolve tenant, `send` | error | 130-136 |
| `TurnStatus` | newest task of the Session: none yet -> `working`; `completed`, `input-required`, `auth-required` -> `ended`; `failed`, `rejected`, `canceled` -> `failed` with the task's status message (or the lower-cased state name); anything else (`submitted`, `working`) -> `working` | list error returned | 159-178 |
| `CancelSession` | newest task; if none or already terminal -> nothing to do; else `CancelTask`; if cancel errors but a re-read shows the task terminal, treat as success | `cancel task <id>: ...` | 182-199 |
| `Transcript` | `ListTasks` with artifacts, `renderTranscript` | error | 203-213 |
| `DeleteSession` | `SessionService/DeleteSession`; gRPC `NotFound` is success; forget the tenant | other errors returned | 119-127 |

#### Tenant resolution (`tenant`, `runtime.go:223-240`)

The process remembers `sessionID -> "namespace/agent"` in a map. After a restart the map is empty, so it asks kagent (`GetSession`) and rebuilds it from the Session's agent reference; a Session with no agent name is an error. Test: `TestARestartedDispatcherFindsTheAgentOfAnExistingSession`.

#### `StartSession` idempotency (important for recovery)

`request_id = Run id` makes `CreateSession` return the same Session on repeat. The "tasks already exist" check (step 4) stops a second first-Turn. If the process died after `CreateSession` but before `send`, the repeat sends it. Test: `TestStartSessionSendsOnceAndRegistersACallback` (254).

#### Things to watch

- `TurnStatus` treats "no task yet" as `working`; a Session with a Turn that never started therefore never ends on its own, only by the active-time limit.
- After `SendTurn` returns (it does not wait), the new task might not yet be listed; if a sweep ran in that window it would read the previous task, which is `completed`, and would read the Turn as ended without a result. Not observed, not tested (the fake creates the task synchronously).
- There are no per-call deadlines on gRPC calls: a hung controller blocks the sweep (which holds the sweep mutex).

### Push callbacks (`push.go`)

kagent signs every callback with an Ed25519 JWT. The Dispatcher does not trust the network; it verifies each one.

```mermaid
flowchart TD
  P["POST /push/{session}"] --> A{"Authorization: Bearer ..."}
  A -->|missing| R401["401 missing bearer token"]
  A -->|present| V["verify JWT"]
  V -->|fails| L["log refused: reason"] --> R401b["401 unauthorized"]
  V -->|ok| B{"body JSON parses<br/>(max 1 MiB)?"}
  B -->|no| R400["400 bad body"]
  B -->|yes| S["state = statusUpdate.status.state<br/>or task.status.state"]
  S --> LG["log: push callback for session X: STATE"]
  LG --> Q{"stopped state?"}
  Q -->|yes| W["Wake the Dispatcher"] --> OK["200"]
  Q -->|no| OK
```

JWT verification (`verify`, `push.go:58-106`), in this order:

| # | Check | Failure message (logged, client sees 401) |
|---|---|---|
| 1 | three dot-separated parts | `not a JWT` |
| 2 | header decodes and `alg == "EdDSA"` (so `none` and RS256 are rejected) | `unsupported JWT algorithm "..."` |
| 3 | signature decodes | `bad JWT signature` |
| 4 | public key for header `kid`: from cache, else fetch JWKS (only OKP/Ed25519 keys with 32-byte `x`); an unknown `kid` re-fetches at most once per 30 s | `unknown JWT key`, `fetch JWKS: ...` |
| 5 | `ed25519.Verify` over `header.payload` | `JWT signature does not verify` |
| 6 | claims decode | `bad JWT claims` |
| 7 | `iss` equals configured issuer (the controller URL) | `JWT issuer "..." is not "..."` |
| 8 | `aud` (string or list) contains the **exact callback URL** for this session | `JWT audience [...] does not include ...` |
| 9 | `exp` present and now is not after `exp + 30 s` | `JWT has expired` |
| 10 | `nbf`, if present, is not more than 30 s ahead | `JWT is not valid yet` |

The `taskId` claim is parsed but not compared to anything. Stopped states that wake the sweep (`push.go:209-216`): `COMPLETED`, `FAILED`, `CANCELED`, `REJECTED`, `INPUT_REQUIRED`, `AUTH_REQUIRED`. A `WORKING` callback is logged and ignored.

**The callback is only a latency hint.** It never changes Run state; the woken sweep reads the real state by polling `TurnStatus`. So a lost or refused callback delays a Run by up to one sweep interval and never strands it. The log line `push callback for session <id>: <state>` (added after the first live Run) is the way to see callbacks actually arrive; a dropped-callback recovery has not been observed live.

Tests: `TestPushCallbacksAreVerified` (`runtime_test.go:380`, table: valid completed, valid working, no token, wrong audience, wrong issuer, expired, alg none, unknown key, tampered), `TestAcceptedPushCallbacksAreLogged` (366). The token verifier was also run against the real JWKS with a captured callback token (`live_test.go`, see below).

### Sessions (`sessions.go`)

| Function | Wire call | Notes |
|---|---|---|
| `createSession` | `/kagent.api.v1.SessionService/CreateSession` with `request_id`, `name` (`<repo>#<n> <runId>`), `agent{namespace,name}` | returns session id, context id, agent ref |
| `getSession` | `.../GetSession` | used to find a Session's agent after restart |
| `deleteSession` | `.../DeleteSession` | `codes.NotFound` -> nil |

Messages are `dynamicpb` messages built from `descriptorpb` descriptors defined in code, so no generated `.pb.go` is needed. If kagent changes field numbers in a later alpha, this file breaks silently at the wire level (fields decode as empty), which is why the pinned version matters (ADR 0002).

### Transcript renderer (`transcript.go`)

Output per Task (Turn):

```
## Turn <i> (task <id>, TASK_STATE_<x>)

### user          <- each history message, role lower-cased
<text>

### agent         <- artifacts in timeline order
<prose paragraph joined from fragments>

$ <command>                       <- tool call with a "command" arg (<= 2 args)
→ <tool name> <args as short JSON> <- any other call
← exit <code>\n<output>           <- result (head 2400 + tail 600 chars if > 3000)
### status        <- the task's final status message, if any
```

| Rule | Detail | Line |
|---|---|---|
| order | stable sort by metadata `kagent.dev/a2a/timeline-position` (RFC3339Nano); if either lacks it, keep the given order | 44-52,78-82 |
| text fragments | concatenated until a Data artifact appears, then flushed as one paragraph | 56-75 |
| tool call | Data part with `args` or `arguments`: if `args.command` is a string and there are at most 2 args -> `$ cmd`, else `→ name {json}` | 86-99 |
| tool result | Data part with `response`: `exit N` if `result.exitCode` present, else `error` if `isError`, else `ok`; plus `result.output` clipped | 100-101,117-140 |
| clip | output over 3000 chars keeps first 2400 and last 600 with `… [N characters left out] …` | 18-19,143-149 |
| long strings in JSON args | strings over 200 chars cut with `… [N characters]` (so a base64 bundle does not fill the file) | 22,161-179 |
| other data | `· <short json>` | 103 |

The Run token appears in the transcript (first user message and `submit_changes`/`report_result` args). Tests: the three `TestTranscript*` in `transcript_test.go` (15, 66, 77).

### Tests and the live test

| Test (line) | Checks |
|---|---|
| `TestStartSessionSendsOnceAndRegistersACallback` (254) | idempotent start; tenant `kagent/coder`; `ReturnImmediately`; callback URL |
| `TestTurnStatusFollowsTheNewestTask` (277) | working -> ended -> new Turn working -> failed with reason |
| `TestCancelTargetsTheCurrentTurnsTask` (311) | cancels only the newest task; cancel with nothing running is a no-op |
| `TestARestartedDispatcherFindsTheAgentOfAnExistingSession` (334) | tenant recovered via `GetSession` |
| `TestTranscriptHasEveryTurn` (349) | both Turns present |
| `TestAcceptedPushCallbacksAreLogged` (366), `TestPushCallbacksAreVerified` (380) | see above |
| `TestDeleteSessionRemovesItAndToleratesOneThatIsGone` (418) | |
| `TestStartSessionNamesTheSession` (433) | Session name passed through |
| `TestLive` (`live_test.go:21`) | skipped unless `KAGENT_LIVE_ADDR` and `KAGENT_LIVE_AGENT` are set; drives a real kagent: start (twice, idempotent), wait for ended, `SendTurn`, transcript has "Turn 2", cancel of a finished Turn is fine; optionally verifies a real callback token (`KAGENT_LIVE_PUSH_TOKEN`, `KAGENT_LIVE_PUSH_AUDIENCE`) |

Run live: `kubectl -n kagent port-forward svc/kagent-controller 18083:8083 &` then `KAGENT_LIVE_ADDR=localhost:18083 KAGENT_LIVE_AGENT=snapshot-check go test ./kagent -run Live -v` (from `live_test.go` header). The unit tests use an in-process fake gRPC kagent (`fakeKagent`, `runtime_test.go`).

## 3. Postgres Store and S3 ArtifactStore

### Postgres Store (`postgres/store.go`)

The Dispatcher has its own database `factory_dispatcher` (role `factory_dispatcher`) on the shared Postgres in namespace `agentic`, separate from kagent's. Created by `scripts/factory-dispatcher-deploy.sh` ([ops-and-findings.md section 1](ops-and-findings.md#1-deploy-and-operate)). Connection: `pgxpool` from `DATABASE_URL`.

#### Schema management (`schema`, lines 20-50; `Open`, line 56)

There is no migration tool. At every startup `Open` runs the whole `schema` string in one `Exec`:

- `CREATE TABLE IF NOT EXISTS runs` / `submissions`
- `ALTER TABLE runs ADD COLUMN IF NOT EXISTS ...` for columns added later (`turn_started_at`, `ci_rounds`, `submission_id`, `summary`, `branch`, `finished_at`, `session_deleted_at`)
- `CREATE UNIQUE INDEX IF NOT EXISTS runs_token ON runs (token)`
- `DROP INDEX IF EXISTS runs_one_active_per_ticket` (old index) then `CREATE UNIQUE INDEX IF NOT EXISTS runs_one_unfinished_per_ticket ON runs (repo, ticket_number) WHERE state IN ('claimed','implementing','awaiting-ci')`

To add a column: append another `ALTER TABLE ... ADD COLUMN IF NOT EXISTS` line (with a default if `NOT NULL`), add it to `runColumns` and `scanRun` if the Dispatcher reads it. Dropping or renaming columns needs a manual step. Startup fails (`apply schema: ...`) if the database is unreachable.

#### Methods and their SQL guards

State strings used in SQL: `claimed`, `implementing`, `awaiting-ci`; the "unfinished" set is those three.

| Method (line) | SQL effect | Guard / error |
|---|---|---|
| `CreateRun` (64) | `INSERT` with state `claimed` | unique violation (code 23505) from either index -> `dispatcher.ErrActiveRun` |
| `SetImplementing` (77) | `UPDATE ... SET session_id, turn_started_at, state = CASE WHEN state='claimed' THEN 'implementing' ELSE state END WHERE id` | the CASE means a Run that finished (or moved to awaiting-ci) meanwhile keeps its state but still gets the Session id; `RowsAffected != 1` -> `no run <id>` |
| `AwaitCI` (110) | state `awaiting-ci`, `submission_id`, `summary` `WHERE state IN ('claimed','implementing')` | else error `run <id> is unknown or not on a Turn` |
| `StartCIRound` (125) | state `implementing`, `ci_rounds+1`, `turn_started_at` `WHERE state='awaiting-ci'` | else `run <id> is unknown or not awaiting CI` |
| `ActiveRuns` (140) | `SELECT` unfinished, `ORDER BY created_at` | - |
| `LatestRun` (160) | newest by `created_at DESC, id DESC` for repo+ticket | no row -> `ErrUnknownRun` |
| `RunByToken` (171) | by `token` | no row -> `ErrUnknownRun` |
| `AddSubmission` (180) / `Submission` (188) | insert / select by `run_id` and `id` | no row -> `ErrUnknownSubmission` |
| `FinishRun` (200) | state, `finished_at` `WHERE id AND state IN (unfinished)` | else `run <id> is unknown or already finished` |
| `RunsToReap` (215) | terminal Runs with `session_id <> ''`, `session_deleted_at IS NULL`, `COALESCE(finished_at, created_at) < cutoff`, oldest first | Runs finished before `finished_at` existed count as finished at creation |
| `MarkSessionDeleted` (238) | `session_deleted_at = now()` | `RowsAffected != 1` -> error |

Why the guards: each transition is a conditional `UPDATE`, so concurrent callers (a tool call and a sweep) cannot both move a Run; the loser gets an error instead of corrupting state. `scanRun` (94) maps NULL `turn_started_at` to the zero time, which disables the active-time limit for that Run.

Pool settings, retries and SSL are defaults; the deploy script's URL uses `sslmode=disable` (in-cluster).

### S3 ArtifactStore (`s3store/store.go`)

| Item | Behaviour | Line |
|---|---|---|
| `Config` | `Bucket` (required), `Prefix`, `Region`, `Endpoint` (S3-compatible servers; also switches to path-style addressing), `AccessKeyID`/`SecretAccessKey` | 18-29 |
| `New` validation | bucket empty -> error `s3store: bucket is required`; exactly one of the two keys set -> `set both AccessKeyID and SecretAccessKey, or neither`; both empty means the AWS SDK default credential chain | 40-45 |
| prefix | a non-empty prefix gets a trailing `/` added | 46-49 |
| connection | `New` makes no request, so a wrong bucket or credentials show up on the first `Put` | 38 |
| `Put(key, data)` | `PutObject` at `prefix + key`; error `put <key>: ...` | 69-77 |
| `Get(key)` | `GetObject`, read all; error `get <key>: ...` (a missing key is an error, not `nil`) | 80-87 |

Effective key example: `factory-local/runs/rkandru/factory-sandbox/3/run-ab12cd34ef56/result.json`.

No retries beyond the SDK defaults, no per-call timeout (other than the caller's context), no overwrite protection (`finish` is meant to overwrite). Region matters: the live bucket is in `ap-southeast-2`, far from the homelab (writes slow; see [ops-and-findings.md section 2](ops-and-findings.md#2-live-findings-what-was-verified-what-broke-what-to-remember)). The IAM user is limited to `factory-local/*` (`deploy/kagent-install/iam-policy.json`); lifecycle: `runs/` 180 days, `substrate/` 14 days.

#### Tests (`s3store_test`, needs Docker; SeaweedFS container `chrislusf/seaweedfs:latest`, unpinned, via `dispatchertest.StartS3`)

| Test (line) | Checks |
|---|---|
| `TestPutWritesToTheConfiguredBucketAndPrefix` (75) | object lands at `prefix + key` |
| `TestGetReturnsWhatPutStoredAndFailsForAMissingKey` (106) | round trip; missing key errors |
| `TestPrefixWithoutATrailingSlashStillSeparatesTheKey` (123) | slash added |
| `TestHalfAPairOfKeysIsAConfigError` (141) | config validation |

## 4. Testing: Seam 1, the fakes, and the test index

### Principle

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

### The fakes (`dispatchertest/`)

| Fake | Replaces | Behaviour and knobs |
|---|---|---|
| `FakeForge` (`forge.go:19`) | `Forge` | Tickets, labels, comments, PRs, checks in memory; each repo is a **real git repository** in a temp dir, so bundles are really applied and fast-forward rules are real. `AddRepo`, `CommitToMain` (adds the Contract), `AddTicket`, `Ticket`, `Posted` (comments the Dispatcher posted), `Answer` (a human comment), `RemoveLabel`/`AddLabel`/`Retitle`/`Close` (act as the operator), `Bundle(base, commits...)` (plays the Coder: clones, commits, makes a bundle, fixed commit dates so rebuilt history stays fast-forwardable), `SetChecks(ref, results...)` (CI results; unreported = pending), `PullRequests`/`PullRequest`, `BranchSubjects`. Default branch is hard-wired to `main`. `ReplaceLabel` removes then adds. `ListTickets` filters by label and open itself, so the "label guard" proves the fake as much as the Dispatcher (ticket 04 note). |
| `ScriptedCoder` (`coder.go:32`) | `AgentRuntime` | Records every Turn (`Turns()`), runs `Script(ctx, turn)` synchronously inside `StartSession`/`SendTurn` (the Script makes real tool calls). Knobs: `SetWorking(true)` (Turn reports `working`), `Failure` (Turn reports `failed` with text), `StartError`, `SendError`, `DeleteError`. Records `Cancelled()` and `Deleted()`. `StartSession` is idempotent per Run id (as the real adapter must be). Session ids `session-N`. `Turn.Token()` parses `Run token:` from the Turn text. |
| `ToolClient` (`tools.go`) | the Coder's MCP client | Real MCP streamable-HTTP client against `Dispatcher.Tools()`: `SubmitChanges`, `ReportResult(args)` (arbitrary args to send invalid ones), `ToolNames`. Tool errors come back in `ToolResult.Error`. |
| `FakeClock` (`clock.go`) | `Clock` | `Now()` fixed at 2026-10-23 12:00 UTC; `Advance(d)` moves time and fires tickers; `Tickers()` lets a test wait until `Serve` registered its ticker. |
| `MemStore` / `FailingStore` (`artifacts.go`) | `ArtifactStore` | map in memory; `Keys()`, `Gets()` (every read, to prove a path skips S3); `FailingStore.SetDown(true)` makes `Put` fail. |
| `Postgres` (`postgres.go`) | the database | **real** `postgres:18-alpine` in a container, started once per test binary (`TestMain`); `NewDatabase(t)` gives each test its own empty database. |
| `S3Server` (`s3.go`) | S3 | SeaweedFS container `chrislusf/seaweedfs:latest` (unpinned; ticket 07 asked to pin a tag), used only by `s3store` tests. |

### The `world` helper (`dispatcher_test.go:38-206`)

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

### Add a test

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

### Running

```sh
cd src/factory-dispatcher
go test ./...                   # Docker needed for Postgres (dispatcher) and SeaweedFS (s3store)
go test ./github ./kagent ./cmd/...   # no Docker needed (kagent uses an in-process fake gRPC server)
go test ./dispatcher -run 'CIRound|Fourth' -v
KAGENT_LIVE_ADDR=localhost:18083 KAGENT_LIVE_AGENT=snapshot-check go test ./kagent -run Live -v
```

`git` must be installed (the fakes shell out to it). There is no CI pipeline for the Go code in this repo (see [roadmap](status-and-roadmap.md#2-roadmap-pending-work-known-gaps-production-grade-items)); tests run only when someone runs them. `go build ./...`, `go vet ./...` and `go test ./...` passed when the Dispatcher was last built (2026-10-25).

### Test index by behaviour (`dispatcher_test.go`; line numbers)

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

### Coverage gaps worth knowing

- The fakes behave better than reality in places: `ScriptedCoder` runs the Coder synchronously and its Turn is already `ended` when a sweep reads it; `FakeForge` has no pagination, rate limits or eventual consistency.
- Not covered by any automated test: `main.go` wiring, the manifests, Cilium policies, the real kagent behaviour beyond `TestLive` (manual), the Dockerfile, the shell scripts.
- Data race checking (`-race`) is not part of any documented command.
