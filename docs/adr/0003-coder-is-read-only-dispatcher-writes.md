# The Coder is read-only on GitHub; the Dispatcher performs every write

A Coder runs untrusted code (dependency install scripts, tests) and reads untrusted text (issues, comments), so it can be prompt-injected. GitHub cannot scope a token to branch patterns. A write token in the sandbox would therefore be the largest blast radius in the system.

The Coder gets a fine-grained, long-lived, read-only token from a machine user, injected at egress (never visible inside the sandbox). The Dispatcher acts as a GitHub App: it applies each Submission to `agent/<ticket>`, pushes, opens or updates the pull request, and writes comments and labels. Before pushing, the Dispatcher rejects any Submission that touches a Protected Path.

## Considered Options

- **A GitHub App installation token in the Coder:** rejected because of the write blast radius. It also depends on hourly rotation of a secret on kagent's egress gateway, which the docs disagree about.
- **A bot user with a write PAT for the Dispatcher:** rejected. A GitHub App gives a distinct, auditable bot identity, which is also what makes the "merged without human code changes" metric measurable.

## Phase 1 note (2026-10-22): the read token is the operator's, not a machine user's

Both factory repos live in a personal account. A fine-grained token can only
reach repositories owned by its own resource owner, and collaborators on
personal repositories always get write access. So no separate machine user can
hold a read-only token for them. In phase 1 the Coder's token is a
fine-grained token on the operator's account, limited to Contents: read on
`talos-homelab` and `factory-sandbox`. The read-only property and the blast
radius are unchanged. What is lost is a distinct identity for the Coder's clones
in the audit log. Moving the repos into an organization would restore it, with
a bot member holding a Read role.
