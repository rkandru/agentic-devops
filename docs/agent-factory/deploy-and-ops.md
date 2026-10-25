# Deploy and operate

Back to [README](README.md).

**Files covered:** `src/factory-dispatcher/Dockerfile`, `deploy/factory-dispatcher/{dispatcher,coder}.yaml`, `deploy/factory-harness/` (Dockerfile, AGENTS.md, skills), `deploy/factory-sandbox/`, `deploy/factory-spike/coder-spike.yaml`, `deploy/kagent-install/`, `deploy/manifests/netpol-agentic.yaml`, `scripts/*factory*`, `scripts/install-kagent.sh`, `scripts/lib/factory-env.sh`, `scripts/vendor-factory-skills.sh`. (Other `deploy/` folders belong to the earlier Holmes platform; see `docs/PLATFORM-BUILD-NOTES.md`.)

Nothing here is delivered by GitOps. Scripts are rerunnable and the operator runs them. Only `deploy/manifests/netpol-agentic.yaml` is synced by Argo CD.

## What lives where

| Thing | Namespace | Created by |
|---|---|---|
| Dispatcher Deployment (1 replica, strategy `Recreate`), Service (ClusterIP :8080), ServiceAccount, CiliumNetworkPolicy | `factory` (Pod Security `restricted`) | `scripts/factory-dispatcher-deploy.sh` from `deploy/factory-dispatcher/dispatcher.yaml` |
| Coder: `Harness coder`, `RemoteMCPServer factory-tools`, `EgressPolicy coder`, `Agent coder` | `kagent` (`privileged`) | same script, `coder.yaml` |
| kagent controller, WorkerPool `kagent-default` (the gVisor sandboxes), kagent's own Postgres use | `kagent` | `scripts/install-kagent.sh` |
| Substrate (atelet, ate-api-server), Snapshots plugin | `ate-system` (`privileged`) | same |
| Shared Postgres StatefulSet `postgres-0`; database `factory_dispatcher`, role `factory_dispatcher` | `agentic` | postgres from Argo (`deploy/manifests/`), database by the deploy script |
| S3 bucket (live: `rkandru-agent-factory`, `ap-southeast-2`) prefixes `factory-local/runs/` (180 d) and `factory-local/substrate/` (14 d) | AWS | operator, `scripts/factory-s3-setup.sh` |
| GitHub App `rkandru-agent-factory`, repos `factory-sandbox`, `talos-homelab` | GitHub | `scripts/factory-github-wizard.sh` |

## Images

| Image | Build | Notes |
|---|---|---|
| Dispatcher `ghcr.io/rkandru/factory-dispatcher` | `scripts/build-factory-dispatcher.sh [tag]` (buildx, `linux/arm64,linux/amd64`, push, prints `name@sha256:digest`) from `src/factory-dispatcher/Dockerfile` | multi-stage: `golang:1.27.3-alpine@sha256:...` builds a static binary (`CGO_ENABLED=0 -trimpath`); runtime `alpine:3.22@sha256:...` + `git` + `ca-certificates`; user 10001; `ENV GIT_CACHE_DIR=/var/cache/factory`; port 8080. `git` is needed to apply bundles. The deploy script refuses a ref without `@sha256:`. Needs `docker login ghcr.io` (token with `write:packages`). |
| Coder harness `ghcr.io/rkandru/factory-harness` | `scripts/build-factory-harness.sh [tag]` from `deploy/factory-harness/Dockerfile` | `FROM ghcr.io/kagent-dev/kagent/codex-harness@sha256:852fd1...`; `apk add git curl yamllint shellcheck helm kubeconform || apk add git curl yamllint shellcheck` (helm and kubeconform are not in Alpine 3.22, so the fallback applies; ticket 16 must fetch release binaries). No `ripgrep`. Copies `skills/` and `AGENTS.md` to `/data/codex/` (a mounted volume hides it) and `/opt/factory/` (the one that works). Default deploy digest `sha256:f5943f...` (arm64+amd64). Skills vendored by `scripts/vendor-factory-skills.sh` (`implement`, `tdd`, `code-review`, `diagnosing-bugs` from the Matt Pocock plugin; `VERSION` file records the source). |

Both packages must be **public** on GHCR: the cluster pulls anonymously.

A change to `deploy/factory-harness/AGENTS.md` or skills only takes effect after rebuilding the image and passing its new digest as `FACTORY_HARNESS_IMAGE`. The Coder's system prompt (`coder.yaml`) takes effect on the next deploy run.

## Scripts

| Script | Purpose | Run by / needs |
|---|---|---|
| `scripts/lib/factory-env.sh` | `load_factory_env` reads `~/.secrets/factory.env` (`FACTORY_ENV_FILE`; warns unless mode 600/400); `ensure_factory_namespaces` creates `kagent`, `ate-system` (`privileged`) and `factory` (`restricted`) | sourced by the others |
| `scripts/factory-github-wizard.sh` | 8-stage interactive wizard: create public `factory-sandbox` from `deploy/factory-sandbox/`, wait for its `ci-gate`, register the GitHub App from a manifest with exactly the ticket-02 permissions, install on the two repos only, check the read token with harmless probes, write values to the env file | operator, `gh` signed in as the repo owner |
| `scripts/factory-repo-setup.sh OWNER/REPO CHECK` | create/update the labels (`needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix`, `agent-running`) and PUT branch protection (required check + code-owner review, admins not bound) | operator via `gh` |
| `scripts/factory-s3-setup.sh` | merge the two lifecycle rules into the bucket's config (by rule ID), print the IAM policy | operator with AWS admin creds (`AWS_PROFILE`), not the factory user |
| `scripts/factory-s3-move.sh <bucket> [region]` | create a bucket elsewhere, add a new default version to the IAM policy, apply lifecycle. **Never run** (an SCP denies `ap-south-1` bucket creation). Policy ARN default is hard-coded (`agnetic-factory-s3`, a typo kept), override with `FACTORY_IAM_POLICY_ARN` | operator |
| `scripts/factory-secrets.sh` | create all Secrets from the env file (see table below); exits non-zero naming anything skipped; creates the Ed25519 push-signing key once | operator |
| `scripts/install-kagent.sh` | checks `kagent` CLI is alpha16 and the cluster serves `PodCertificateRequest`, then `kagent --config deploy/kagent-install/cli-config.yaml install --namespace kagent` and waits for the controller | operator |
| `scripts/build-factory-dispatcher.sh`, `build-factory-harness.sh` | build and push images, print digest refs | operator |
| `scripts/factory-dispatcher-deploy.sh <dispatcher@sha256:...>` | see below | operator |
| `scripts/factory-spike-coder.sh <harness@sha256:...>` | ticket 06 probes against `coder-spike`; not part of normal operation | operator |
| `scripts/bootstrap-secrets.sh`, `mint-holmes-key.sh` | Holmes-era platform secrets, unrelated to the factory | - |

### `factory-dispatcher-deploy.sh` step by step

1. Source the env file; require `FACTORY_S3_BUCKET`, `FACTORY_S3_REGION`; require digest-pinned dispatcher and harness refs.
2. `ensure_factory_namespaces`; require Secrets `factory/factory-github-app`, `factory/factory-s3`, `kagent/factory-github-read`.
3. Database: reuse the password from Secret `factory-dispatcher-db` or generate `openssl rand -hex 24`; through `kubectl -n agentic exec -i postgres-0 -- psql -U litellm -d litellm` create the role if missing, set its password every run, create the database if missing; write Secret `factory-dispatcher-db` (`PASSWORD`, `DATABASE_URL=postgres://factory_dispatcher:<pw>@postgres.agentic.svc.cluster.local:5432/factory_dispatcher?sslmode=disable`).
4. Render `dispatcher.yaml` with `sed` (`__DISPATCHER_IMAGE__`, `__FACTORY_REPOS__`, `__S3_BUCKET_HOST__` = `<bucket>.s3.<region>.amazonaws.com`, `__S3_REGION_HOST__` = `s3.<region>.amazonaws.com`) and `kubectl apply`; wait for the rollout (180 s).
5. Render and apply `coder.yaml` (`__HARNESS_IMAGE__`, `__FACTORY_S3_BUCKET__`); wait for `agent.api.kagent.dev/coder` Ready (300 s).

Env: `FACTORY_REPOS` (default `rkandru/factory-sandbox=coder`), `FACTORY_HARNESS_IMAGE`. To opt in another repo: add it to `FACTORY_REPOS`, give the App an installation there, run the repo setup script, commit a valid Factory Contract, and create a Coder Agent that name refers to.

## Secrets

All created by `scripts/factory-secrets.sh` from the env file unless noted. Never pass through chat or git.

| Secret | Namespace | Keys | Used by |
|---|---|---|---|
| `factory-github-app` | factory | `app-id`, `private-key.pem` | Dispatcher (env + file mount, mode 0440, `fsGroup 10001`) |
| `factory-s3` | factory **and** ate-system | `AWS_REGION`, `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `S3_BUCKET` | Dispatcher (`envFrom`); Substrate object-store plugins |
| `factory-github-read` | kagent | `token`, `git-basic` (= base64 of `x-access-token:<token>`) | Coder `EgressPolicy`: replaces the placeholder `Authorization` header for `github.com`; never mounted in the sandbox |
| `factory-openai` | kagent | OpenAI key | intended as the Coder's egress credential per the script comment (the committed `EgressPolicy coder` does not reference it; kagent grants OpenAI itself for the ModelConfig); `install-kagent.sh` separately passes the key to `kagent install`, whose chart owns `kagent-openai` (so it ends up in the Helm release record) |
| `kagent-push-signing` | kagent | Ed25519 PKCS#8 `private-key.pem` | kagent controller signs push callbacks; generated once, rotating invalidates in-flight callbacks |
| `factory-dispatcher-db` | factory | `PASSWORD`, `DATABASE_URL` | Dispatcher; created by the deploy script |

## Network policy

Two layers: **Cilium** (pod level, Dispatcher and Postgres) and **kagent `EgressPolicy`** (inside the sandbox).

| Policy | Allows |
|---|---|
| `CiliumNetworkPolicy factory-dispatcher` (`dispatcher.yaml:115-165`) | **in:** TCP 8080 from namespaces `kagent` and `ate-system`, and from `host`/`remote-node` (kubelet probes, port-forward); **out:** DNS to kube-dns, `kagent` controller pods :8083, Postgres pods (`agentic`, `app: postgres`) :5432, FQDNs `api.github.com`, `github.com`, the exact bucket host and regional S3 host on 443 |
| `CiliumNetworkPolicy postgres` in `deploy/manifests/netpol-agentic.yaml:79-117` | **in** :5432 from `keycloak`, `kagent`, the `factory-dispatcher` pods (`namespace factory`, `app: factory-dispatcher`), `postgres-bootstrap`, host; egress DNS only |
| `EgressPolicy coder` (`coder.yaml:36-48`) | `https://github.com` with the injected Basic header from `factory-github-read`; `https://ghcr.io`; `http://factory-dispatcher.factory.svc.cluster.local:8080`. `api.openai.com` is deliberately absent: kagent already grants it for the ModelConfig and a second grant conflicts (`EgressGrantConflict`) |

Rules that bit us (details in [live-findings.md](live-findings.md)): a Cilium `matchPattern: "*.amazonaws.com"` matches **one** DNS label only, so exact hosts are listed; an endpoint that no policy selects keeps unrestricted egress; Argo CD owns `netpol-agentic.yaml` (self-heal on), so edits must be pushed to `main`, a live `kubectl patch` is reverted; the Dispatcher's :8080 serves `/mcp` and `/push/` to anything in `kagent`/`ate-system` — there is no further authentication on `/mcp` besides the Run token.

## Pod security of the Dispatcher

`runAsNonRoot` uid 10001, `fsGroup` 10001, seccomp `RuntimeDefault`, no privilege escalation, all capabilities dropped, read-only root filesystem with `emptyDir` at `/tmp` and `/var/cache/factory`, `automountServiceAccountToken: false`, requests 50m CPU/128Mi, limit 512Mi memory, readiness and liveness on `/healthz`. The git cache is lost with the pod.

## kagent install (summary; full detail in `deploy/kagent-install/README.md`)

Pinned: kagent `1.0.0-alpha16`, Substrate and podcert `0.6.0-alpha3`, bundled Postgres image digest (`cli-config.yaml`). Values: push callbacks allowed to private networks and plain HTTP (integrity from the JWT), controller push signing from `kagent-push-signing`, metrics (only) to Alloy with `captureContent: false`, default model `gpt-6-luna` with `apiFormat: responses`, WorkerPool pod 1 Gi request / 2 Gi limit, grafana-mcp and kagent-tools off, Substrate Snapshots to S3 (RustFS off) with the `factory-s3` keys. IAM policy: list only `factory-local/*`, get/put/delete objects under `factory-local/*`.

## First-time order

1. AWS: bucket, IAM user with `iam-policy.json`, access key; `AWS_PROFILE=<admin> scripts/factory-s3-setup.sh`.
2. `scripts/factory-github-wizard.sh` (GitHub App, read token, sandbox repo; writes env file values).
3. Fill `~/.secrets/factory.env` (variables listed in `scripts/lib/factory-env.sh`), `chmod 600`.
4. `scripts/factory-secrets.sh`, then `scripts/install-kagent.sh`.
5. Push `deploy/manifests/netpol-agentic.yaml` to `main` so Argo lets the Dispatcher reach Postgres.
6. `scripts/build-factory-harness.sh`, `scripts/build-factory-dispatcher.sh`; make both GHCR packages public.
7. `scripts/factory-dispatcher-deploy.sh <dispatcher digest>`.
8. Label a `factory-sandbox` Ticket `ready-for-agent`.

Update the Dispatcher: rebuild, rerun step 7 with the new digest (Recreate: a few seconds without a Dispatcher; the first sweep of the new pod recovers anything cut short). Roll back: run with the old digest.

## Debugging a stuck Run

Typical commands (not recorded as run in the repo; adapt names):

```sh
kubectl -n factory logs deploy/factory-dispatcher --tail=200      # "sweep: ...", "push callback ...", "... not claimed: ..."
kubectl -n agentic exec -it postgres-0 -- psql -U litellm -d factory_dispatcher \
  -c "select id, repo, ticket_number, state, session_id, ci_rounds, turn_started_at, finished_at from runs order by created_at desc limit 10"
gh issue view <n> -R rkandru/factory-sandbox --comments            # labels and the Dispatcher's comments
aws s3 ls s3://$FACTORY_S3_BUCKET/factory-local/runs/rkandru/factory-sandbox/<n>/ --recursive
kubectl -n kagent get agents,harnesses,workerpools,pods
kubectl -n kagent port-forward svc/kagent-controller 8083:8083     # then use the kagent UI/CLI to read the Session
```

| Symptom | Likely cause | Check |
|---|---|---|
| Ticket stays `ready-for-agent`, nothing happens | repo not in `FACTORY_REPOS`; cap full (`select count(*) from runs where state in ('claimed','implementing','awaiting-ci')`); open Blocking Edge; sweep erroring | logs `sweep:`; dependencies on the issue |
| `ready-for-agent` plus a "The factory will not work on this Ticket" comment | missing/invalid Contract or empty `requiredChecks` | comment text has the reason |
| `agent-running`, no Turn activity | `StartSession` failed (would Hand-off), or the Turn is queued; worker slot leaked (`ResumeActor ... no worker has room for the actor`) | Session in kagent UI; `kubectl -n kagent rollout restart deploy/kagent-default` clears a leaked slot (ticket 06) |
| Coder says `submit_changes` fails | S3 write timing out (Cilium FQDN list or region), Protected Path, wrong `base_commit`, Run no longer active | Dispatcher log; transcript |
| `awaiting-ci` for ever | required check name never reports on the Submission head, or CI not running | `requiredChecks` vs the PR's checks; nothing times out |
| Callbacks never logged | `CALLBACK_BASE` unreachable from kagent, policy, or JWT refused (log says `refused: ...`) | Runs still advance by polling, up to one interval late |
| Run needs to be stopped | remove `agent-running` or close the Ticket (cancel on the next sweep, silent) | - |
| Run record must be forced closed (last resort, not in any script, bypasses artifacts) | `update runs set state='cancelled', finished_at=now() where id='<run>'` frees the slot; the Ticket's labels must be fixed by hand | verify the Run has no live Session first |

The Run id appears in the pickup comment (`Run run-xxxxxxxxxxxx has picked up this Ticket.`); it is the key for the DB and the S3 prefix. The token is only in the Turn text and the stored transcript.
