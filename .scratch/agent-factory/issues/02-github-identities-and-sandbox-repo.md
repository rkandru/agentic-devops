# 02: GitHub identities and sandbox repo

**What to build:** The factory has its two GitHub identities and a throwaway repo to prove itself on (ADR 0003, ADR 0010).
- **GitHub App** (the Dispatcher's identity): Contents and Pull requests write, Issues write, Checks and Actions read. Installed only on `talos-homelab` and `factory-sandbox`.
- **Read-only token** (the Coder's identity): a fine-grained, long-lived, read-only token for the same two repos. In phase 1 it is the operator's, not a machine user's (see the implementation notes).
- **`factory-sandbox`**: a minimal Factory Contract, one fast required CI check, and the triage labels.

**Blocked by:** None (can start immediately)

**Status:** ready-for-human

- [ ] The GitHub App exists with exactly the permissions above and is installed only on the two repos
- [ ] The read-only token has Contents read only, on only the two repos
- [ ] `factory-sandbox` has a required CI check on `main` that passes on the default branch
- [ ] `factory-sandbox` has the triage labels (`needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix`) plus `agent-running`
- [ ] `factory-sandbox` has a minimal Factory Contract (the image reference can be a placeholder until ticket 06)
- [ ] The App private key and the read-only token are available to the secrets script from ticket 01

## Implementation notes (2026-10-22)

- `scripts/factory-github-wizard.sh` walks the operator through all of this. It creates `factory-sandbox` from `deploy/factory-sandbox/` and registers the GitHub App from a manifest with exactly the permissions above. It also sets labels and protection (`scripts/factory-repo-setup.sh`), checks the read token's scope with harmless probes, and writes the values where `scripts/factory-secrets.sh` reads them.
- **Deviation: no machine user.** GitHub cannot give another personal account a fine-grained read-only token on `rkandru/*` repos. The read token is the operator's own fine-grained token (Contents: read, these two repos). See the ADR 0003 phase 1 note.
- **`factory-sandbox` is public**, so branch protection works on GitHub Free. Anyone can comment there, and comments reach the Coder's first Turn. Only triagers can add `ready-for-agent`.
- The Factory Contract is `factory-contract.yaml` at the repo root (draft schema; ticket 10 fixes it). Its image is empty until ticket 06.
