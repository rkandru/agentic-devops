# Build the factory on kagent 1.x alpha, pinned, behind a harness seam

kagent 0.x is the stable line but has no Codex or Claude harness. 1.x (in use: 1.0.0-alpha16) provides most of what the factory needs:
- Codex and Claude harnesses with custom images.
- gVisor sandboxes.
- Default-deny egress with credential injection.
- Snapshots to S3, suspend/resume.
- A2A push callbacks.

On greenfield, 1.x avoids rebuilding all of that on 0.x and then migrating across a clean API break anyway. We pin exact versions. Everything the factory owns only talks to kagent through a narrow AgentRuntime boundary ("start a Run, send a Turn, read its state"), so plain Kubernetes Jobs + kubernetes-sigs/agent-sandbox can replace kagent if 1.x churns.

This supersedes the earlier choice of kagent v0.9.12 for the Holmes-era platform.

## Consequences

- kagent runs as a single install per cluster, so upgrades must be rehearsed on a separate cluster (the local homelab serves as staging for the remote cluster).
- The 1.x docs require Kubernetes 1.37+. The clusters run 1.36.1, so moving past alpha16 likely means upgrading Kubernetes first.
- The docs describe alpha17. Behaviour on alpha16 must be checked by the first spike Tickets:
  - a custom harness image
  - git header injection
  - snapshots to S3
  - push callbacks
  - gVisor on arm64
