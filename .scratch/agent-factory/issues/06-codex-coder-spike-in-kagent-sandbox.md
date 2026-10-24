# 06: Codex Coder spike in a kagent sandbox

**What to build:** Prove on the real homelab that a Codex Coder works on kagent alpha16 (ADR 0002, ADR 0008). The pieces:
- **Harness image:** multi-arch (arm64 + amd64), built FROM kagent's codex harness image. It adds git, a pinned copy of the `implement`, `tdd`, `code-review` and `diagnosing-bugs` skills in Codex format, and the factory `AGENTS.md`. It is pushed to GHCR and pinned by digest.
- **Harness, AgentTemplate and ModelConfig:** OpenAI directly, Responses API format, key injected at egress.
- **EgressPolicy:** github.com, with the read-only GitHub token injected into a placeholder Authorization header that git sends; plus OpenAI and GHCR.

When invoked by hand with a Ticket-shaped message, the Coder clones `factory-sandbox`, runs its checks and commits under the durable workspace. The work survives a suspend and resume.

**Blocked by:** 01, 02

**Status:** done

- [x] The custom digest-pinned image is accepted by the codex Harness on alpha16
- [x] Inside the sandbox, `git clone` of the private `talos-homelab` works, and the token is not visible anywhere in the sandbox environment or filesystem
- [x] Egress to any host outside the EgressPolicy is refused
- [x] The model call goes over the Responses API, and the run completes
- [x] The Coder's commits survive a suspend/resume of the Session (Snapshot present in S3)
- [x] The toolchain runs under gVisor on the arm64 node within its memory
- [x] Findings that contradict the 1.x docs (written for alpha17) are recorded on this ticket

## Note from ticket 02 (2026-10-22)

`factory-sandbox` is public, so the clone check above now targets `talos-homelab`. The token is the operator's fine-grained read token, not a machine user's (ADR 0003 phase 1 note).

## Implementation notes (2026-10-23)

Built and validated offline; **not yet run live** (no GHCR push credential in the session):
- `deploy/factory-harness/` (Dockerfile FROM the alpha16 codex image digest, `AGENTS.md`, vendored skills via `scripts/vendor-factory-skills.sh`). The arm64 build succeeds locally; git, curl, yamllint, shellcheck and codex are present. The Matt Pocock skills already ship Codex format (`agents/openai.yaml`).
- `helm` and `kubeconform` are not in Alpine 3.22's repos, so the image lacks them; ticket 16 must fetch release binaries.
- Skills/AGENTS.md are baked at `/data/codex/` (and `/opt/factory/`); whether the harness reads that path is unverified, and `/data/codex` may be shadowed by a mounted volume.
- `deploy/factory-spike/coder-spike.yaml` (Harness, EgressPolicy, Agent) passes `kubectl apply --dry-run=server`. `scripts/factory-spike-coder.sh <image@digest>` runs the probes.

Next: `docker login ghcr.io` (PAT with write:packages), `scripts/build-factory-harness.sh`, make the package pullable, then the spike script; tick the criteria above from its output.

## Live run (2026-10-23)

Image `ghcr.io/rkandru/factory-harness@sha256:f5943fde258ddafbaa9b6b4d9a3c94fed615fb369af66f1380fa877b3ce41e34` (arm64 + amd64, public).

- **Custom digest-pinned image accepted: yes.** Agent `Ready` ("ActorTemplate golden snapshot is ready"). Note a Harness has no `Ready` condition; wait on the Agent.
- **Model call over Responses: yes.** Turns complete via `default-model-config` (`apiFormat: responses`).
- **Clone + commit under the durable workspace: yes.** Cloned `talos-homelab`, ran `yamllint`, committed. A fresh Session kept the commit across three Turns (each ends in a suspend/resume).
- **Egress outside the policy refused: yes**, as DNS failure (`curl: (6) Could not resolve host: example.com`).
- **Token not in env: yes** (0 env vars match). **Files: NOT established.** A grep for `github_pat_|ghp_|sk-` found 8 files, but the probe text itself contains those strings and Codex stores its transcript under `/data/codex`, so the matches are probably the prompt. The path listing timed out. Re-test with a probe that does not contain the literals. Also, `talos-homelab` is public, so a successful clone does not prove injection works; a private repo is needed (the read token covers only the two public repos).
- **Snapshot in S3: partly.** Objects exist under `factory-local/substrate/`; not tied to the resume check for the new Session.
- **gVisor memory: not measured** (no metrics API on the cluster; no OOM events seen).

Findings that contradict the 1.x docs / my assumptions:
1. `EgressPolicy` for `api.openai.com` conflicts with the grant kagent already makes for the ModelConfig (`EgressGrantConflict`, new grants held). Do not list it.
2. `/data/codex` is a mounted volume, so skills and `AGENTS.md` baked there are invisible. They are visible at `/opt/factory`. The skills root must be set another way (ticket 16/10).
3. The model refuses prompts that ask it to dump `env` or grep for secrets; probes must be phrased as counts.
4. One Session's suspend hit `DeadlineExceeded` (30s checkpoint) after the third Turn and the Session then refused input (`FailedPrecondition`). Not reproduced on a fresh Session; needs watching.
5. The repo is cloned at the path the Coder chooses; the prompt must fix it.

**Status stays `ready-for-human`** until the token-in-files, private-clone, S3-after-resume and memory checks are done.

## Follow-up: private clone and token visibility (2026-10-23)

- **Private clone with injection: yes.** `git -c http.extraHeader="Authorization: placeholder" clone https://github.com/rkandru/agentic-devops` works from the sandbox (a private repo).
- **Token not visible: yes for the places that matter.** Counts of 0 for: env vars matching token/authorization/bearer, token or Basic-credential patterns under the clone's `.git`, `http.extraHeader` config entries, and `x-access-token` in `.git`, `/root`, `/home`. (The earlier whole-filesystem grep was inconclusive, see above.)
- **New finding: git over HTTPS needs `Basic`, not `Bearer`.** `Authorization: Bearer <pat>` gets 401 on `info/refs` and git then asks for a username; `Basic base64("x-access-token:<pat>")` gets 200. The EgressPolicy therefore uses `prefix: "Basic "` and a `git-basic` key in `factory-github-read`, which `scripts/factory-secrets.sh` now derives from the token.
- A recreated EgressPolicy picks up Secret changes; I did not test whether an in-place Secret change alone is enough.
- Remaining open: S3 Snapshot tied to a resume, WorkerPool memory under load, the 30s suspend timeout seen once.

## Suspend timeout and memory, retried with metrics-server (2026-10-23)

- **Memory: fine.** After installing metrics-server by hand (v0.7.2 with `--kubelet-insecure-tls`; not in `talos-homelab` git yet), the WorkerPool pod peaked at ~390Mi during clone + `yamllint`, against a 2Gi limit. No OOM events. The `kagent-values.yaml` memory guess can stay.
- **The suspend timeout reproduced (2 of ~10 suspends) and is not memory.** atelet's checkpoint breakdown: the gVisor checkpoint takes ~0.2s, but the `persist` phase (upload of the Snapshot to S3) takes 11–20s normally and hit the 30s deadline in both failures (`persist` 29.7s, `error.type: Canceled`). The ate-api-server then returns `DeadlineExceeded` from `SuspendActor` and the Session refuses further input (`FailedPrecondition`) until it recovers.
- **Likely cause:** S3 latency. The bucket is in ap-southeast-2 and the objects are tiny, so the time is round trips, not bytes. No timeout setting found in the kagent or substrate charts.
- **Options (not done):** a bucket in a region near the homelab; or a run-level retry when a Turn is rejected with "retry after the session becomes available". Ticket 09 (restart recovery) and 11 (run limits) must treat a stuck Session as a Run error.
- **S3 Snapshot after resume:** still open. Snapshot objects are keyed by tag UUID, not Session id.

## Resume test with the Sydney bucket kept (2026-10-23)

The bucket stays in ap-southeast-2: an AWS Organizations SCP denies creating buckets in ap-south-1, and moving it needs IAM and bucket changes the operator has to run (`scripts/factory-s3-move.sh`, unused).

- **Commit survives suspend/resume, with the Snapshot in S3: yes.** A fresh Session ran four Turns (clone + commit, then three reads); the commit was present after every suspend/resume. Its actor's objects are under `factory-local/substrate/atespaces/kagent/actors/<actor-uid>/snapshots/<id>/`.
- **Correction to the note above:** the Snapshot is not tiny. It holds a ~51 MB `pages.img.zstd` (the sandbox memory image) plus ~195 KB of filesystem. The 11-20s `persist` time is therefore mostly upload volume to Sydney, not request round trips. A nearer region helps but does not remove the cost.
- **A failed suspend leaks the worker slot.** After a persist timeout the Session stays unsettled (it cannot be deleted either), and every new Session fails with `ResumeActor ... no worker has room for the actor` (`AssignWorker`). `kubectl rollout restart deploy/kagent-default` cleared it. The Dispatcher (tickets 09, 11) must treat this as a Run error and the runbook needs the restart.
- **Memory:** pod usage stayed under ~400Mi of the 2Gi limit.

## Other things that went wrong along the way (2026-10-23)

- **Hand-made cluster state not in git:** metrics-server (v0.7.2, `--kubelet-insecure-tls`) and the spike Harness, Agent and EgressPolicy. A rebuild will not bring them back; metrics-server belongs in `talos-homelab`.
- **Recovery from a wedged worker:** `kubectl -n kagent rollout restart deploy/kagent-default`. Deleting the stuck Sessions is refused while runtime work is unsettled.
- **The IAM policy is named `agnetic-factory-s3`** (typo). `scripts/factory-s3-move.sh` hard-codes that ARN, overridable with `FACTORY_IAM_POLICY_ARN`.
- **`scripts/factory-spike-coder.sh` first run failed** on two of its own bugs (waiting on the Harness, which has no `Ready` condition, and a Session-id regex that matched table borders). Both are fixed.
- **The unresolved whole-filesystem token grep** (8 matches, likely the prompt text in Codex's transcript) is still not explained.
- **Agent tooling blocked some actions** (reading `~/.secrets`, a write probe against GitHub, AWS bucket and IAM changes); those were left to the operator.

## Closed (2026-10-24)

Marked done by the operator. Accepted as-is, not resolved:
- The whole-filesystem token grep (8 matches) was never explained; the narrower checks (env, `.git`, `/root`, `/home`) were clean.
- The bucket stays in ap-southeast-2, so suspends can hit the 30s persist timeout and leak a worker slot (tickets 09 and 11 treat it as a Run error).
- metrics-server and the spike Harness, Agent and EgressPolicy are still hand-applied, not in git.
- The IAM policy is still named `agnetic-factory-s3`.
