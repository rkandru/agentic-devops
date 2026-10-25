# Live findings: what was verified, what broke, what to remember

Back to [README](README.md).

Sources: ticket notes in `.scratch/agent-factory/issues/` (cited as "ticket N") and the operator's account of live runs. Items marked **(operator)** are not recorded anywhere in the repo; everything else has a file to point at.

Environment: homelab on Talos-in-Docker (arm64, Kubernetes 1.36.1), kagent 1.0.0-alpha16, Substrate 0.6.0-alpha3, one kagent worker pod (2 Gi limit, observed peak about 400 Mi).

## Verified live vs only by tests

| Behaviour | Live? | Evidence |
|---|---|---|
| Label a `factory-sandbox` Ticket -> `agent-running`, pickup comment, Session, Coder works, factory tools over MCP, draft PR authored by the App, `ci-gate` green, PR marked ready, Run `succeeded` | **yes** | (operator); ticket 13 notes say "built, not yet run" and its status was never updated |
| S3 Run Artifacts written | yes | (operator) |
| Native GitHub issue dependencies as Blocking Edges: #5 blocked by #4 started automatically after #4's PR was merged | yes | (operator) |
| Three Runs in parallel (`MAX_CONCURRENT_RUNS=3`): #3 docs, #4 farewell.sh, #5 | yes | (operator); `dispatcher.yaml:51-52`, commit `4c0eaef` |
| Branch reuse, merge-conflict follow-up by comment + re-label `ready-for-agent`: new Run on the same branch from the old head; the Coder merged `main`, resolved conflicts, the Dispatcher accepted the merge commit | yes | (operator); ticket 18 cites Run `run-0ce98163f7c6` |
| `DeleteSession` | yes | (operator) |
| kagent push JWT verified against the real JWKS | yes | ticket 13 ("checked live against `snapshot-check`, including a real callback token"); `kagent/live_test.go` |
| Live Run `run-bd1421750376`: a person chatted with a finished Run in the kagent UI ("resolve the merge conflict"); the Coder fixed it locally but could not deliver (no Run token in the UI chat) | yes | ticket 18 |
| `CancelSession` on a still-working task | **no** | only against the fake |
| CI Rounds on a real failing check | no | tests only |
| `needs_info` / `blocked` from a real Coder | no | tests only |
| Run-limit (active time) cancellation | no | tests only |
| A dropped push callback recovered by polling | no | the log line `push callback for session <id>: <state>` (commit `e07df43`) exists to observe this; none seen yet |
| Dispatcher port unreachable from outside the cluster | no | Service is `ClusterIP` (`dispatcher.yaml:94-107`); not probed |
| Session reaper | no | has run only in tests |
| Restart recovery on the real cluster | no | tests only |

## Facts about kagent alpha16 (all in code comments or tickets)

| Fact | Where it shows |
|---|---|
| A2A 1.0 over **gRPC** on controller :8083, not JSON-RPC | `kagent/runtime.go`; ticket 13 |
| `Tenant = "<namespace>/<agent>"`, `Message.ContextID = Session id`; Session first via `SessionService/CreateSession`, `request_id` = Run id gives idempotent start; unknown contextId -> "task not found" | [adapter-kagent.md](adapter-kagent.md) |
| each Turn = a new task in the same Session; task ids are UUIDv7 (time-ordered) | `runtime.go:258` |
| push callbacks: Ed25519 JWT in `Authorization: Bearer`, claims `iss` (controller URL), `aud` (exact callback URL), `exp`/`nbf`, `taskId`; keys at `<issuer>/.well-known/jwks.json`; a `token` field in the push config is refused | `push.go` |
| the Coder's output arrives as many tiny artifacts plus Data artifacts for tool events, ordered by `kagent.dev/a2a/timeline-position` | `transcript.go` |
| Codex tasks report no token usage (usage metadata null), so spend limits cannot be enforced from kagent for Codex | (operator); the port has no usage method |
| a Harness has no `Ready` condition; wait on the Agent | ticket 06 |
| default model `gpt-6-luna` needs `apiFormat: responses` (bare 400 on Chat Completions) | ticket 01, `kagent-values.yaml` |
| `EgressPolicy` for `api.openai.com` conflicts with kagent's own grant (`EgressGrantConflict`) | ticket 06 |
| git over HTTPS needs `Basic base64("x-access-token:<pat>")`, not `Bearer` | ticket 06; `coder.yaml` |
| `/data/codex` is a mounted volume, so files baked there are invisible; `/opt/factory` works | ticket 06 |
| the model refuses prompts that dump `env` or grep for secrets; probes must be phrased as counts | ticket 06 |

## Incidents and gotchas

| # | What happened | Fix / current state | Evidence |
|---|---|---|---|
| 1 | The GHCR package is private by default; the cluster pulls anonymously, so pods could not pull the Dispatcher image | make the package public | (operator); `deploy-and-ops.md` |
| 2 | The Secret-mounted App key was unreadable by uid 10001 | `fsGroup: 10001` and `defaultMode: 0440` | `dispatcher.yaml:36,88`, commit `5336f8b` |
| 3 | Cilium `matchPattern` `*` matches **one** DNS label, so `*.amazonaws.com` did not cover `<bucket>.s3.<region>.amazonaws.com`. S3 writes timed out and the Coder saw `submit_changes` fail (the bundle is written to S3 first, `tools.go:72`) | exact `matchName` entries for the bucket host and regional host | `dispatcher.yaml:160-163`, commit `48d1f84` |
| 4 | Argo CD owns `deploy/manifests/netpol-agentic.yaml` with self-heal; a live `kubectl patch` of the Postgres CiliumNetworkPolicy was reverted | the change must be pushed to `main` | `netpol-agentic.yaml:94-98`; ticket 13 step 3 |
| 5 | An early prompt pointed at `/data/codex/AGENTS.md` | the coder Agent prompt now says `/opt/factory/AGENTS.md` and `/opt/factory/skills` | `coder.yaml:66-67`, ticket 06 |
| 6 | `rg` is not in the harness image; Coders waste a step | not fixed; image would need `ripgrep` | `deploy/factory-harness/Dockerfile` (apk list) |
| 7 | The Coder's first commit fails without a git identity | the prompt and `AGENTS.md` tell it to set `factory-coder` / `coder@factory.invalid` | `coder.yaml:69-71`, commit `48d1f84` |
| 8 | The bucket `rkandru-agent-factory` is in `ap-southeast-2`, far from the homelab. Snapshot persist took 11-20 s, sometimes passing kagent's 30 s suspend deadline; the Snapshot is not tiny (about 51 MB memory image) | `factory-s3-move.sh` exists, **not run** (an AWS SCP denies bucket creation in `ap-south-1`) | ticket 06 |
| 9 | A failed suspend (persist timeout) leaks the worker slot: the Session stays unsettled, cannot be deleted, and every new Session fails with `ResumeActor ... no worker has room for the actor` | `kubectl -n kagent rollout restart deploy/kagent-default` | ticket 06 |
| 10 | One kagent worker pod limited to 2 Gi; parallel sandboxes share it | accepted; with 3 Runs memory is the thing to watch | `kagent-values.yaml`, (operator) |
| 11 | Removing the kagent 0.9.12 Argo apps orphaned workloads and CRDs instead of pruning | deleted by hand | ticket 01 |
| 12 | metrics-server (v0.7.2, `--kubelet-insecure-tls`) and the spike Harness/Agent/EgressPolicy are hand-applied, not in git; a rebuild does not restore them | open | ticket 06 |
| 13 | IAM policy is named `agnetic-factory-s3` (typo) | kept; `factory-s3-move.sh` hard-codes the ARN | ticket 06 |
| 14 | The ticket-06 whole-filesystem grep for the token found 8 matches, probably the prompt text in Codex's transcript; never explained. Narrower checks (env, `.git`, `/root`, `/home`) were clean | accepted | ticket 06 |
| 15 | Talos baseline Pod Security rejects Substrate and WorkerPool pods | namespaces `kagent`, `ate-system` labelled `privileged` by the scripts; Substrate also needs pod-certificate feature gates | ticket 01, `factory-env.sh:36-54` |
| 16 | the bundled kagent PostgreSQL needed a default StorageClass | `deploy/manifests/local-path-storage.yaml` | ticket 01 |

## Behaviours to document precisely (checked against code)

| Behaviour | Detail |
|---|---|
| Blocking Edges | read from GitHub `dependencies/blocked_by`; closed blockers dropped; a blocker in **another repo** is an error, not ignored ([adapter-github.md](adapter-github.md)) |
| `ReplaceLabel` | add the new label, then remove the old one (not atomic, but never leaves neither). The Dispatcher cancels a Run the first time it sees `agent-running` missing |
| Branch names | `<type>/kagent-<n>[-<slug>]`, type from labels (bug -> bugfix, enhancement -> feat, documentation -> docs, else chore); stored on the Run and reused; pre-feature Runs used `agent/<n>` |
| Session names | `<repo>#<n> <runId>`; the PR body has `Session: <id>` |
| Session retention | finished Runs' Sessions are deleted after `SESSION_RETENTION` (168 h) by the sweep; the transcript is in S3 either way |
| Run Artifacts | S3 `factory-local/runs/<repo>/<ticket>/<runId>/`: `transcript.txt`, `result.json`, `submissions/*.bundle`, `ci/*.json` |
| After success | the Ticket **keeps** `agent-running`; nothing relabels it. Open question: remove it on success? |
| First Turn comments | the whole comment thread, including the Dispatcher's own earlier comments (pickup, Hand-off, refusal) |
| Rerun | comment on the Ticket + re-label `ready-for-agent` makes a new Run on the same branch from its current head; the old `needs-info`/`ready-for-human` label is not removed by the code |

## Pending live checks (suggested, from the gaps above)

Cancel a working Run by removing `agent-running`; make a real check fail and watch CI Rounds 1-3; have a Coder answer `needs_info`; set a short active-time limit in a test deploy; kill the Dispatcher pod mid-Run; drop the callback path with a policy and confirm polling recovers; run the reaper with a short retention; `curl` the Dispatcher Service from outside the cluster. These are the "NOT verified live" rows above and ticket 15's job once built.
