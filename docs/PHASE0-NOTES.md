# Phase 0 — Build Notes (running log)

Reverse-chronological summary at top, detailed steps below. Talos-repo procedures live in `../talos` (MONITORING.md/NOTES.md are authoritative for cluster/monitoring).

## Goal

Production-grade phase-0 spike per `docs/PLAN.md`: HolmesGPT + LiteLLM on the Talos homelab, reactive alert investigation for a 99.95%-SLO web app (podinfo), with cost governance (LiteLLM budgets/spend), agent observability (investigation transcripts + tool calls), and read-only security (RBAC, egress policy). Resolutions stored as a future RAG corpus.

## Decisions (2026-07-29)

- Cluster: restart existing Docker-provisioned `homelab` (containers had been stopped ~2 weeks).
- LLM creds: user's Anthropic API key, read from `~/.secrets/anthropic-api-key` into a K8s Secret (never in git/chat/logs).
- SLO workload: podinfo — already deployed via ArgoCD (`apps/podinfo.yaml` in talos repo, 2 replicas, `demo` ns) + Cilium network-policy example. Add annotation-based scrape of its HTTP metrics + allowlisted kube-state-metrics (series budget: 15k shared, see talos/MONITORING.md issue 7).
- Alerts: Grafana Cloud alert rules — SLO burn-rate (99.95% availability) + crashloop; created via API, exported to git.
- Governance: LiteLLM DB-backed with virtual key for Holmes (budget + rate caps, spend tracking in Postgres). Read-only no-secrets ClusterRole for Holmes; Cilium default-deny egress.

## Steps taken

### 2026-07-29 — cluster resurrection + recon
1. Docker Desktop was not running; launched it (`open -a Docker`).
2. `homelab-controlplane-1`/`homelab-worker-1` containers were `Exited (137)` (2 weeks); restarted with `talos/scripts/cluster-start.sh` (restart-in-place, state preserved).
3. Post-restart health: both nodes Ready, no non-Running pods, all 6 ArgoCD apps Synced/Healthy (argocd, cilium, monitoring, network-policies, podinfo, root).
4. Noted **Docker Desktop's built-in K8s is also running** (`desktop-*` nodes, 225d old) — its leftover k8s-monitoring v3.7.3 sender (Kepler+OpenCost) shares the 15k active-series limit; must check series headroom before enabling more metrics.
5. Tried measuring series usage via Grafana datasource proxy (`/api/datasources/proxy/uid/grafanacloud-prom/...`) with `~/.grafana-sa-token` → `DatasourceError`; debugging datasource UID next.

### 2026-07-29 — agentic stack build (GitOps)
6. Cluster healthy; Grafana Cloud stack was hibernating (`"Your instance is loading"`) — series-budget check deferred until it wakes.
7. Vendored **local-path-provisioner v0.0.31** (`deploy/manifests/local-path-storage.yaml`) — no CSI on Docker-provisioned Talos; namespace labeled PSA-privileged (baseline forbids its hostPath helper pods, same as monitoring ns).
8. Wrote `deploy/manifests/`: `namespace.yaml`, `postgres.yaml` (postgres:17.5-alpine StatefulSet, 2Gi local-path PVC, litellm DB), `litellm.yaml` (ghcr.io/berriai/litellm:main-v1.77.3-stable, DB-backed, claude-sonnet-5 + claude-haiku-4-5 via `os.environ/ANTHROPIC_API_KEY`), `netpol-agentic.yaml` (Cilium default-deny egress: LiteLLM→{postgres, api.anthropic.com}, Holmes→{K8s API, LiteLLM, Grafana Cloud FQDNs}, Postgres→DNS-only; port-forward ingress via `fromEntities: [host, remote-node]`).
9. Talos repo: `apps/agentic.yaml` (this repo's manifests) + `apps/holmes.yaml` (robusta/holmes **0.37.0** Helm app). Holmes hardening vs defaults: **bash/internet/robusta/connectivity_check toolsets disabled**, accounts-create off, CRD perms trimmed to Argo, LLM only via LiteLLM virtual key, prometheus toolset → Grafana datasource proxy w/ SA token, `cluster-context` custom skill (cluster label `talos-homelab`, GitOps-only remediation, untrusted-data rule). Chart's default ClusterRole verified read-only get/list/watch, **no secrets**, no write verbs (93 read entries, 0 write).
10. Validated with `helm template` before push (MONITORING.md lesson); confirmed rendered RBAC has no `secrets`, toolsets correctly disabled (false alarm on bash — alphabetical key sort), `envRef:` → `{{ env.* }}` rewriting works.
11. Imperative (never in git): cloned ArgoCD repo cred `repo-talos-homelab` → `repo-agentic-devops` **in-cluster** (token never left the cluster); created `agentic` ns + secrets: `postgres-credentials` (generated), `litellm-secrets` (generated master+salt key, DATABASE_URL), `holmes-env` (GRAFANA_SA_TOKEN from `~/.grafana-sa-token`, HOLMES_LLM_KEY=placeholder until the proxy is up and a budgeted virtual key is minted).

## Open items

- [ ] User to place Anthropic key at `~/.secrets/anthropic-api-key`
- [ ] Series-budget check before enabling KSM
- [ ] Rotations pending from earlier sessions (per talos memory/MONITORING.md): grafana-cloud-metrics write token; ArgoCD repo cred → fine-grained PAT
