# 03: CI gate and CODEOWNERS on talos-homelab

**What to build:** Green CI on the Pilot Repo has to mean something, and its host-critical paths need an owner (ADR 0010). Pull requests to `talos-homelab` run a required GitHub Actions check: yamllint, kubeconform, `helm template` of each Argo app, and shellcheck. CODEOWNERS assigns the Protected Paths to the operator:
- the factory, kagent, agentgateway and Cilium apps
- `bootstrap/`
- `talos/`

The repo also gets the triage labels. (The work happens in `talos-homelab`; the ticket is tracked here.)

**Blocked by:** None (can start immediately)

**Status:** ready-for-human

- [ ] A PR with an invalid manifest, a broken Helm values file or a shellcheck error fails the check
- [ ] The current `main` passes the check
- [ ] The check is required on `main`
- [x] CODEOWNERS covers every Protected Path listed above
- [ ] The triage labels plus `agent-running` exist on the repo

## Implementation notes (2026-10-22)

- `scripts/ci/check.sh` (yamllint, kubeconform, helm template, shellcheck) runs as the `ci-gate` job. `scripts/ci/test-check.sh` proves each kind of breakage fails the gate and that clean `main` passes, so far only locally.
- CODEOWNERS also covers `.github/` and `scripts/ci/`, so the factory cannot switch its own gate off.
- **Blocked on a plan:** branch protection on a private repo needs GitHub Pro. `factory-repo-setup.sh rkandru/talos-homelab ci-gate` sets the labels and then fails clearly on the protection step until then.
