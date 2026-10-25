# kagent adapter (AgentRuntime)

Back to [README](README.md). Port definition: [run-lifecycle-and-store.md](run-lifecycle-and-store.md).

**Files covered** (`src/factory-dispatcher/kagent/`): `runtime.go`, `sessions.go`, `push.go`, `transcript.go`, `runtime_test.go`, `transcript_test.go`, `live_test.go`.

## What kagent alpha16 actually serves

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

## Methods (`runtime.go`)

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

### Tenant resolution (`tenant`, `runtime.go:223-240`)

The process remembers `sessionID -> "namespace/agent"` in a map. After a restart the map is empty, so it asks kagent (`GetSession`) and rebuilds it from the Session's agent reference; a Session with no agent name is an error. Test: `TestARestartedDispatcherFindsTheAgentOfAnExistingSession`.

### `StartSession` idempotency (important for recovery)

`request_id = Run id` makes `CreateSession` return the same Session on repeat. The "tasks already exist" check (step 4) stops a second first-Turn. If the process died after `CreateSession` but before `send`, the repeat sends it. Test: `TestStartSessionSendsOnceAndRegistersACallback` (254).

### Things to watch

- `TurnStatus` treats "no task yet" as `working`; a Session with a Turn that never started therefore never ends on its own, only by the active-time limit.
- After `SendTurn` returns (it does not wait), the new task might not yet be listed; if a sweep ran in that window it would read the previous task, which is `completed`, and would read the Turn as ended without a result. Not observed, not tested (the fake creates the task synchronously).
- There are no per-call deadlines on gRPC calls: a hung controller blocks the sweep (which holds the sweep mutex).

## Push callbacks (`push.go`)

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

**The callback is only a latency hint.** It never changes Run state; the woken sweep reads the real state by polling `TurnStatus`. So a lost or refused callback delays a Run by up to one sweep interval and never strands it. The log line `push callback for session <id>: <state>` (added in `e07df43`) is the way to see callbacks actually arrive; a dropped-callback recovery has not been observed live.

Tests: `TestPushCallbacksAreVerified` (`runtime_test.go:380`, table: valid completed, valid working, no token, wrong audience, wrong issuer, expired, alg none, unknown key, tampered), `TestAcceptedPushCallbacksAreLogged` (366). The token verifier was also run against the real JWKS with a captured callback token (`live_test.go`, see below).

## Sessions (`sessions.go`)

| Function | Wire call | Notes |
|---|---|---|
| `createSession` | `/kagent.api.v1.SessionService/CreateSession` with `request_id`, `name` (`<repo>#<n> <runId>`), `agent{namespace,name}` | returns session id, context id, agent ref |
| `getSession` | `.../GetSession` | used to find a Session's agent after restart |
| `deleteSession` | `.../DeleteSession` | `codes.NotFound` -> nil |

Messages are `dynamicpb` messages built from `descriptorpb` descriptors defined in code, so no generated `.pb.go` is needed. If kagent changes field numbers in a later alpha, this file breaks silently at the wire level (fields decode as empty), which is why the pinned version matters (ADR 0002).

## Transcript renderer (`transcript.go`)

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

## Tests and the live test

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
