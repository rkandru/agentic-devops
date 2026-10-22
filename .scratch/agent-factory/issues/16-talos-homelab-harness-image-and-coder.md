# 16: talos-homelab Harness image, Factory Contract and Coder agent

**What to build:** The Pilot Repo is ready for the factory to work on. This needs:
- **A Harness image for `talos-homelab`:** multi-arch and digest-pinned, extending the image pattern from ticket 06 with helm, kubeconform, yamllint and shellcheck. It runs the same checks as the CI gate from ticket 03.
- **The repo's Factory Contract:** the image, setup, checks, the required CI check name, and the Protected Paths.
- **The kagent Coder agent for this repo:** its EgressPolicy also allows the Helm chart repositories that the Argo apps reference.

**Blocked by:** 03, 06, 10

**Status:** ready-for-agent

- [ ] Inside the Coder's sandbox, the Contract's checks run against `talos-homelab` and give the same result as CI
- [ ] `helm template` for every Argo app works through the EgressPolicy, and other hosts are refused
- [ ] The Factory Contract declares the same Protected Paths as CODEOWNERS
- [ ] The image is published for arm64 and amd64 and referenced by digest
