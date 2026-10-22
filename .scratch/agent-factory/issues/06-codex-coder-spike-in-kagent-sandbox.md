# 06: Codex Coder spike in a kagent sandbox

**What to build:** Prove on the real homelab that a Codex Coder works on kagent alpha16 (ADR 0002, ADR 0008). The pieces:
- **Harness image:** multi-arch (arm64 + amd64), built FROM kagent's codex harness image. It adds git, a pinned copy of the `implement`, `tdd`, `code-review` and `diagnosing-bugs` skills in Codex format, and the factory `AGENTS.md`. It is pushed to GHCR and pinned by digest.
- **Harness, AgentTemplate and ModelConfig:** OpenAI directly, Responses API format, key injected at egress.
- **EgressPolicy:** github.com, with the machine-user token injected into a placeholder Authorization header that git sends; plus OpenAI and GHCR.

When invoked by hand with a Ticket-shaped message, the Coder clones `factory-sandbox`, runs its checks and commits under the durable workspace. The work survives a suspend and resume.

**Blocked by:** 01, 02

**Status:** ready-for-human

- [ ] The custom digest-pinned image is accepted by the codex Harness on alpha16
- [ ] Inside the sandbox, `git clone` of the private `factory-sandbox` works, and the token is not visible anywhere in the sandbox environment or filesystem
- [ ] Egress to any host outside the EgressPolicy is refused
- [ ] The model call goes over the Responses API, and the run completes
- [ ] The Coder's commits survive a suspend/resume of the Session (Snapshot present in S3)
- [ ] The toolchain runs under gVisor on the arm64 node within its memory
- [ ] Findings that contradict the 1.x docs (written for alpha17) are recorded on this ticket

## Note from ticket 02 (2026-10-22)

`factory-sandbox` is public, so cloning it proves nothing about token injection. Prove the injected token against `talos-homelab`, which is private, instead. The token is the operator's fine-grained read token, not a machine user's (ADR 0003 phase 1 note).
