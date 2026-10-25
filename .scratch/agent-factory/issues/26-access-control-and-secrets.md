# 26: Access control and secrets

**What to build:** Only the right people can steer the factory, and its credentials are managed rather than copied from a file.

From the roadmap: C1, C2, C3.

**Blocked by:** none

**Status:** ready-for-human (C1 needs a decision on who may do what)

- [ ] It is written down who may label `ready-for-agent`, comment to steer a Run, and open the kagent UI, and each is enforced (GitHub triage rights for labels; authentication in front of the kagent UI and API)
- [ ] Run tokens are redacted from `transcript.txt` and tool-call arguments before they are stored
- [ ] Credentials come from a secrets manager (External Secrets Operator or equivalent) with a rotation procedure, including the GitHub App key and the OpenAI key; no key sits in a Helm release record
- [ ] The GitHub App has only the permissions `scripts/factory-github-wizard.sh` registers (Contents, Pull requests, Issues write; Checks, Actions read), and the script or a check confirms it

Notes: phase 1 has no authentication on the kagent UI (ADR 0009), so anyone who can open it can chat with a Coder. Ticket 18 option B would make that a way to put code on a branch.
