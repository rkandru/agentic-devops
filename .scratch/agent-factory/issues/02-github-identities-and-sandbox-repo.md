# 02: GitHub identities and sandbox repo

**What to build:** The factory has its two GitHub identities and a throwaway repo to prove itself on (ADR 0003, ADR 0010).
- **GitHub App** (the Dispatcher's identity): Contents and Pull requests write, Issues write, Checks and Actions read. Installed only on `talos-homelab` and `factory-sandbox`.
- **Machine user** (the Coder's identity): a fine-grained, long-lived, read-only token for the same two repos.
- **`factory-sandbox`**: a minimal Factory Contract, one fast required CI check, and the triage labels.

**Blocked by:** None (can start immediately)

**Status:** ready-for-human

- [ ] The GitHub App exists with exactly the permissions above and is installed only on the two repos
- [ ] The machine user's token has Contents read only, on only the two repos
- [ ] `factory-sandbox` has a required CI check on `main` that passes on the default branch
- [ ] `factory-sandbox` has the triage labels (`needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix`) plus `agent-running`
- [ ] `factory-sandbox` has a minimal Factory Contract (the image reference can be a placeholder until ticket 06)
- [ ] The App private key and the machine-user token are available to the secrets script from ticket 01
