# 01: Rebuildable kagent 1.0.0-alpha16 homelab

**What to build:** The homelab can be destroyed and rebuilt so that it comes back with kagent 1.0.0-alpha16, not the 0.9.12 that Argo currently restores. A rerunnable, pinned install configures:
- Snapshots to real S3, with static keys restricted to the `factory-local/` prefix
- push callbacks to in-cluster URLs, signed
- telemetry to Alloy

The operator runs a secrets script from their own environment to create the cluster Secrets (OpenAI key, S3 keys, GitHub App key, the Coder's read-only GitHub token). Secrets never pass through chat or git. See ADR 0002 and ADR 0009.

**Blocked by:** None (can start immediately)

**Status:** ready-for-human

- [ ] The kagent 0.9.12 Argo Applications are removed from `talos-homelab`, and a rebuild no longer restores 0.x
- [ ] A rerunnable install with pinned alpha16 values brings kagent up on a freshly rebuilt cluster
- [ ] The install configures an S3 object store (static keys), `push.allowPrivateNetworks` with push signing, and telemetry
- [ ] The secrets script reads only from the operator's environment or a gitignored file and creates every factory Secret
- [ ] S3 lifecycle rules expire `factory-local/substrate/` after 14 days and `factory-local/runs/` after 180 days
- [ ] Verified: a trivial kagent agent runs, idles, and its Snapshot appears under `factory-local/substrate/`

## Implementation notes (2026-10-22)

Built, not yet run on a live cluster (the homelab was stopped):
- `deploy/kagent-install/` (pinned `kagent install` config and values) and `scripts/install-kagent.sh`, `scripts/factory-secrets.sh`, `scripts/factory-s3-setup.sh`. Run order and the manual Snapshot check are in `deploy/kagent-install/README.md`.
- In `talos-homelab`: the three kagent 0.9.12 Applications are removed. The Talos patch now enables the pod-certificate feature gates that Substrate needs on Kubernetes 1.36, and Alloy gains an OTLP receiver.
- Found along the way: Substrate needs `ClusterTrustBundle`, `ClusterTrustBundleProjection`, `PodCertificateRequest` and `certificates.k8s.io/v1beta1`. Atelet needs a `privileged` namespace under Talos's `baseline` default. Neither was in git, so the live cluster was presumably changed by hand.
- Telemetry is metrics only until ticket 14.
