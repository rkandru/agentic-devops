# 10: Factory Contract and Protected Paths

**What to build:** Repos opt in through a Factory Contract, and the factory cannot rewrite itself or its host (ADR 0010). At claim time the Dispatcher reads the Factory Contract from the repo's default branch. A repo without one is never worked on. `submit_changes` rejects any Submission that touches a Protected Path (from the Factory Contract or the factory-wide defaults) and returns the refused paths. The Contract's checks are passed to the Coder in the first Turn.

**Blocked by:** 05

**Status:** done

- [x] A Ready Ticket on a repo with no Factory Contract is never claimed, and the reason is visible to the operator
- [x] A Submission touching a default Protected Path is rejected, with every refused path listed, and nothing is pushed
- [x] A Submission touching a Contract-declared Protected Path is rejected the same way
- [x] The first Turn includes the Contract's checks

## Built

`dispatcher/contract.go` parses `factory-contract.yaml` (strict: unknown fields, a version other than 1, or a malformed Protected Path glob make the Contract invalid). `claim` reads it from the default branch and, if it is missing or invalid, leaves the Ticket `ready-for-agent` with one explaining comment. `submit_changes` checks every path any commit in the bundle touches (even one a later commit puts back) against `Config.ProtectedPaths` (`factory-contract.yaml`, `.github/workflows/`, `.github/CODEOWNERS`) plus the Contract's. The Forge port gains `ReadFile` and `SubmissionPaths`.

## Known gaps

- The talos-homelab Contract must itself list `bootstrap/`, `talos/` and the kagent, agentgateway and Cilium apps: they are not factory-wide defaults (ticket 03/17).
- A `*` glob matches one directory level; list a directory (`secrets/`) to protect everything beneath it. There is no `**`.
- `submit_changes` re-reads the Contract on every call, so a Contract that breaks mid-Run rejects the Submission.
- The "Contract missing" comment is de-duplicated by exact text against the Ticket's comments; a changed parse error posts a new comment.
- The real Forge adapter (ticket 13) must implement `ReadFile` (default branch, whatever its name) and `SubmissionPaths` (all commits after the base, renames off).
- A Contract must list at least one `requiredChecks` entry (added with ticket 12); without one it is invalid and the repo is never claimed. The talos-homelab Contract (ticket 16) needs it.
