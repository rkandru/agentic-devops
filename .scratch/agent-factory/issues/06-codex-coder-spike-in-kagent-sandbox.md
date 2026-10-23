# 06: Codex Coder spike in a kagent sandbox

**What to build:** Prove on the real homelab that a Codex Coder works on kagent alpha16 (ADR 0002, ADR 0008). The pieces:
- **Harness image:** multi-arch (arm64 + amd64), built FROM kagent's codex harness image. It adds git, a pinned copy of the `implement`, `tdd`, `code-review` and `diagnosing-bugs` skills in Codex format, and the factory `AGENTS.md`. It is pushed to GHCR and pinned by digest.
- **Harness, AgentTemplate and ModelConfig:** OpenAI directly, Responses API format, key injected at egress.
- **EgressPolicy:** github.com, with the read-only GitHub token injected into a placeholder Authorization header that git sends; plus OpenAI and GHCR.

When invoked by hand with a Ticket-shaped message, the Coder clones `factory-sandbox`, runs its checks and commits under the durable workspace. The work survives a suspend and resume.

**Blocked by:** 01, 02

**Status:** ready-for-human

- [ ] The custom digest-pinned image is accepted by the codex Harness on alpha16
- [ ] Inside the sandbox, `git clone` of the private `talos-homelab` works, and the token is not visible anywhere in the sandbox environment or filesystem
- [ ] Egress to any host outside the EgressPolicy is refused
- [ ] The model call goes over the Responses API, and the run completes
- [ ] The Coder's commits survive a suspend/resume of the Session (Snapshot present in S3)
- [ ] The toolchain runs under gVisor on the arm64 node within its memory
- [ ] Findings that contradict the 1.x docs (written for alpha17) are recorded on this ticket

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
