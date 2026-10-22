# talos-homelab is the Pilot Repo, guarded by Protected Paths and a CI gate

The Pilot Repo is `talos-homelab`, the Argo CD app-of-apps for the cluster the factory itself runs on. A merged agent pull request is auto-synced onto the factory's own host. So before the factory works on it:
- the repo gets a GitHub Actions CI gate (yamllint, kubeconform, `helm template` of the Argo apps, shellcheck) as a required check on `main`
- the factory's, kagent's, agentgateway's and Cilium's apps, plus `bootstrap/` and `talos/`, are Protected Paths, backed by CODEOWNERS

Live smoke tests of the factory itself use a separate throwaway repo, so test pull requests never land on the Pilot Repo.

Success over 10–15 real Tickets is measured by:
- at least 50% of pull requests merged without humans changing the code
- median cost per merged pull request
- median time from label to pull request
- the `needs-info` rate (a high rate points at spec quality, not the agent)

## Consequences

Infrastructure YAML is a harsher test than application code with unit tests. A green CI gate says less about whether a change actually works, so human review carries more weight here.
