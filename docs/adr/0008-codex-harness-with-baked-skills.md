# Start with one Codex Harness, with the Matt Pocock skills baked into its image

v1 ships one Harness, Codex, behind a harness-agnostic contract: a Ticket goes in, and a Submission, Run Result and Run Artifacts come out. A Claude Harness can then be added later and A/B tested on the same Tickets. Codex is paired only with OpenAI Responses-capable models, because translating protocols underneath a coding agent's tool loop causes subtle failures.

The Codex harness rejects Claude-format plugins, and kagent's `skills[]` support for codex is undocumented. So each repo's harness image is built FROM kagent's codex image, adding:
- the repo's toolchain
- a pinned copy of the `implement`, `tdd`, `code-review` and `diagnosing-bugs` skills as Codex skills
- a factory `AGENTS.md` that defines the workflow

The image is multi-arch (the homelab is arm64) and pinned by digest.

## Consequences

The skills were written for Claude Code, so the Codex harness may underperform them. The later Codex-vs-Claude A/B test is how we find out.
