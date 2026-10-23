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
