# Deploying the Agent Factory to a new environment

Part of the Agent Factory docs ([README](README.md) has the overview). This page is a runbook for standing the Factory up in a **different GitHub organisation, a different AWS account and a different Kubernetes environment** from the homelab it was built on, where **kagent is already running**.

**Status of this page:** written 2026-10-26 from the scripts and manifests in this repo. Every script here has so far run only on the homelab ([ops-and-findings.md section 2](ops-and-findings.md#2-live-findings-what-was-verified-what-broke-what-to-remember)). Steps marked **(untested)** have never been run anywhere. The code is the truth: where this page and a script disagree, the script wins.

## Contents

- [0. Assumptions and decisions](#0-assumptions-and-decisions)
- [1. Check the existing kagent first](#1-check-the-existing-kagent-first)
- [2. GitHub organisation](#2-github-organisation)
- [3. AWS account](#3-aws-account)
- [4. Images and registry](#4-images-and-registry)
- [5. Cluster preparation](#5-cluster-preparation)
- [6. Secrets](#6-secrets)
- [7. Point kagent's Snapshots at the new bucket](#7-point-kagents-snapshots-at-the-new-bucket)
- [8. Deploy the Dispatcher and the Coder](#8-deploy-the-dispatcher-and-the-coder)
- [9. Smoke test](#9-smoke-test)
- [10. Opt in a real repo](#10-opt-in-a-real-repo)
- [11. Go-live checklist, rollback and teardown](#11-go-live-checklist-rollback-and-teardown)
- [Appendix A: every value that is hardcoded to the homelab](#appendix-a-every-value-that-is-hardcoded-to-the-homelab)
- [Appendix B: what is untested](#appendix-b-what-is-untested)

## 0. Assumptions and decisions

### Assumptions

| # | Assumption | Why it matters |
|---|---|---|
| A1 | The Dispatcher, the Coder and kagent all run in the **same** Kubernetes cluster: the Talos cluster whose kagent UI is `kagent-talos.test.net` | The Dispatcher reaches kagent at `kagent-controller.kagent.svc.cluster.local:8083` (gRPC), kagent calls back to `http://factory-dispatcher.factory.svc.cluster.local:8080/push/<session>`, and the Coder's sandbox calls `…:8080/mcp`. All three are in-cluster Service names |
| A2 | The running kagent is **exactly `1.0.0-alpha16`** (you wrote "v1.16 alpha") | The adapter hand-writes the `SessionService` gRPC descriptors against alpha16 ([ADR 0002](../adr/0002-kagent-1x-alpha-pinned.md)). Another alpha can break it silently. Confirm in step 1 |
| A3 | The new org is on `github.com` (not GHES or data-residency) | The Forge adapter talks to `api.github.com` and `github.com` |
| A4 | You run the scripts from this repo checkout on your own machine | The scripts act on whatever `kubectl` context and `aws` profile are current |
| A5 | The cluster can reach `api.github.com`, `github.com`, the new S3 endpoints, `api.openai.com` and `artifactory.test.net` (nodes pull images from it) | See the egress rules in section 5 |

`kagent-talos.test.net` is only a way for humans to read Sessions. **Nothing in the Factory uses that hostname.** Do not configure it anywhere.

### If the Dispatcher must run in a different cluster from kagent

Not covered, not tested, and not recommended. Three paths would have to cross clusters: Dispatcher to the kagent controller (gRPC on `:8083`, not the UI), kagent back to the Dispatcher's `/push/` (JWT-checked), and the Coder sandbox to the Dispatcher's `/mcp` (authorised only by the Run token). The Dispatcher's CiliumNetworkPolicy and the Coder's `EgressPolicy` both name in-cluster Services. If you need this, treat it as a design task first.

### Decisions to make before you start

| # | Decision | Recommendation |
|---|---|---|
| D1 | Where does the Dispatcher's Postgres come from? The deploy script assumes a StatefulSet `postgres-0` in namespace `agentic` with a superuser role `litellm` | Provision the database yourself and bypass that part of the script (section 5.2). Back it up: it holds Run history and Run tokens |
| D2 | Image registry | **Decided:** `artifactory.test.net`, in a repository that allows anonymous pull and requires credentials to push. No pull secrets are needed. See section 4 for what must be true of that repository |
| D3 | Is the kagent UI authenticated? ADR 0009 phase 1 assumed "nothing exposed beyond port-forward". A hostname changes that | **Gate.** Anyone who can open the UI can chat with the Coder, which holds a read token on your repos. Put auth in front of it, or restrict it to a VPN/allow-list, before the first Run (roadmap item C1) |
| D4 | Which model account pays? The Coder uses kagent's `default-model-config` | A dedicated OpenAI project with a hard monthly spend limit. The Factory cannot enforce spend itself (Codex reports no usage) |

## 1. Check the existing kagent first

Run these against the target cluster. Confirm the context before anything else, because every script below acts on the **current** context.

```sh
kubectl config current-context          # must be the target cluster
kubectl get nodes -o wide
kagent version                          # CLI: expect "kagent_version": "1.0.0-alpha16"
helm list -A | grep -Ei 'kagent|substrate|podcert'
kubectl get crd | grep -E 'kagent|substrate'
kubectl -n kagent get agents,harnesses,workerpools,modelconfigs
kubectl api-resources --api-group=certificates.k8s.io | grep -i podcertificaterequest
kubectl get ns kagent ate-system --show-labels
kubectl get crd ciliumnetworkpolicies.cilium.io
curl -sI https://kagent-talos.test.net | head -5      # is there a login in front of it?
```

| Check | Expect | If not |
|---|---|---|
| kagent chart and Substrate versions | `1.0.0-alpha16` and `0.6.0-alpha3` (`deploy/kagent-install/cli-config.yaml`) | Stop. Align versions before continuing |
| CRD `Harness` at `api.kagent.dev/v1alpha3` | present | kagent is not alpha16 |
| WorkerPool `kagent-default` | present, pods Ready | `coder.yaml` references it by name. Edit `workerPoolRef` if yours differs |
| ModelConfig `default-model-config` | present, OpenAI, **Responses API** (`apiFormat: responses`), model `gpt-6-luna` | `gpt-6-luna` returns a bare 400 on Chat Completions. Fix with step 7 or edit `modelConfig.name` in `coder.yaml` |
| `PodCertificateRequest` served | listed | Substrate cannot work. Needs Kubernetes 1.36 with the feature gates from `talos-homelab/talos/patches/cluster.yaml` |
| Namespaces `kagent`, `ate-system` | label `pod-security.kubernetes.io/enforce=privileged` | Talos enforces `baseline`, which rejects the WorkerPool and atelet pods |
| Cilium CRDs | present | `dispatcher.yaml` contains a `CiliumNetworkPolicy`. Without Cilium it is rejected, and without a policy the Dispatcher pod has unrestricted egress. Replace it with an equivalent `NetworkPolicy` plus FQDN control (untested) |
| UI check | a login page or a refused connection | See D3 |

Read how the existing install is configured, so step 7 does not clobber it:

```sh
helm -n kagent get values kagent -a            # release names may differ: use `helm list -A`
helm -n ate-system get values substrate -a
```

Look for these specifically:

| Setting | Needed by the Factory | Where in this repo |
|---|---|---|
| `config.push.allowPrivateNetworks: true` and `allowHttp: true` | push callbacks to an in-cluster HTTP URL | `kagent-values.yaml` |
| `controller.push.signing.secretName` set to a Secret holding an Ed25519 key | signed callbacks | `kagent-values.yaml`, Secret from `factory-secrets.sh` |
| Substrate `atelet.storageBackend: s3`, `rustfs.enabled: false`, `objectStorePlugin` env from a Secret | Snapshots in S3 | `substrate-values.yaml` |

**If push callbacks are not configured, the Factory still works**: Runs advance by polling, up to one sweep interval (60 s) late. Callbacks are an optimisation, not a requirement.

## 2. GitHub organisation

Replace `<ORG>` throughout. Use lower-case for registry paths.

### 2.1 Org settings to confirm (an org owner does this)

| Setting | Why |
|---|---|
| Actions enabled for the repos | The required check (`ci-gate`) is a GitHub Actions job |
| Fine-grained personal access tokens allowed, and whether they need approval | The Coder's read token (step 2.5) |
| Issue dependencies ("blocked by") available on your plan | Blocking Edges are read from GitHub's native dependencies. Without them nothing blocks **(plan availability untested)** |
| Rulesets that restrict branch names or force PRs | The Dispatcher pushes branches named `<type>/kagent-<n>-<slug>` as a GitHub App |
| Branch protection on private repos | Needs a paid org plan. On Free the script stops with a 403 |

### 2.2 Create the repos

The sandbox repo is the throwaway place to prove the loop. The Pilot Repo is the real one ([ADR 0010](../adr/0010-talos-homelab-as-pilot-repo.md)). Do the sandbox first.

```sh
gh repo create <ORG>/factory-sandbox --public --description "Agent Factory smoke-test repo"
tmp="$(mktemp -d)" && cp -R deploy/factory-sandbox/. "$tmp" && cd "$tmp"
git init -b main && git add -A && git commit -m "Seed the factory sandbox"
git remote add origin https://github.com/<ORG>/factory-sandbox.git && git push -u origin main
cd - >/dev/null
gh run list -R <ORG>/factory-sandbox        # wait for ci-gate to go green once
```

Public means anyone can comment on its issues, and **comments reach the Coder**. Only people with triage rights can add `ready-for-agent`. A private sandbox is fine if your plan allows branch protection.

### 2.3 Labels and branch protection

`scripts/factory-repo-setup.sh` takes `OWNER/REPO` and works unchanged for any org:

```sh
./scripts/factory-repo-setup.sh <ORG>/factory-sandbox ci-gate
```

It creates `needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix`, `agent-running`, then requires `ci-gate` plus **one code-owner review** on the default branch. Admins are not bound. Add a `.github/CODEOWNERS` that names real org users or teams, otherwise the code-owner rule enforces nothing.

### 2.4 The Dispatcher's GitHub App (owned by the org)

The wizard `scripts/factory-github-wizard.sh` hardcodes `OWNER="rkandru"` and posts the App manifest to the **user** URL `https://github.com/settings/apps/new`. For an org either:

- **Edit the wizard:** set `OWNER`, `PILOT_REPO`, `SANDBOX_REPO`, and change the form action to `https://github.com/organizations/<ORG>/settings/apps/new`, or
- **Do it by hand** (below).

By hand: GitHub, then the org's Settings, Developer settings, GitHub Apps, New GitHub App.

| Field | Value |
|---|---|
| Name | unique across GitHub, for example `<org>-agent-factory` |
| Webhook | **Off** (phase 1 sweeps) |
| Repository permissions | Contents **write**, Pull requests **write**, Issues **write**, Checks **read**, Actions **read**, Metadata **read**. Nothing else |
| Where can it be installed | Only on this account |

Then: generate a private key (a `.pem` downloads), note the App ID, and **Install App** on the org with **Only select repositories**: exactly the sandbox and, later, the Pilot Repo. Verify what it can reach, as the App itself:

```sh
# list the installation's repositories (needs the App JWT flow; see app_jwt/app_api in the wizard)
```

Keep the `.pem` outside any repo (`~/.secrets/`, mode 600).

### 2.5 The Coder's read-only token

[ADR 0003](../adr/0003-coder-is-read-only-dispatcher-writes.md) says an org restores what a personal account could not: a distinct identity for the Coder.

1. Create a machine user, for example `<org>-factory-coder`, and add it to the org with only the **Read** role on the repos (via a team).
2. Signed in as that user: create a **fine-grained token**, resource owner **`<ORG>`**, repositories **only** the factory repos, permission **Contents: Read-only** and nothing else, longest expiry allowed. If the org requires approval, an owner approves it.
3. Prove it is read-only:

```sh
export T=github_pat_...            # do not paste into a shared shell history
curl -s -o /dev/null -w "read  %{http_code}\n" -H "Authorization: Bearer $T" https://api.github.com/repos/<ORG>/factory-sandbox/contents/README.md   # 200
curl -s -o /dev/null -w "write %{http_code}\n" -X PUT -H "Authorization: Bearer $T" https://api.github.com/repos/<ORG>/factory-sandbox/contents/x -d '{}'   # 403 or 404
```

Put a rotation reminder in a calendar. When the token expires every clone fails.

## 3. AWS account

### 3.1 Choose the region deliberately

The homelab bucket was in `ap-southeast-2`, far from the cluster. Snapshot persists took 11 to 20 seconds and sometimes passed kagent's 30-second suspend deadline, which leaks a worker slot ([ops-and-findings incidents 8 and 9](ops-and-findings.md#incidents-and-gotchas)). **Use the region closest to the cluster.** Also check your org's SCPs allow creating buckets there (an SCP blocked `ap-south-1` before).

### 3.2 Bucket, IAM user, lifecycle

Run with **admin** credentials (`AWS_PROFILE=<admin>`), not the factory user.

```sh
export B=<globally-unique-bucket> R=<region>
aws s3api create-bucket --bucket "$B" --region "$R" \
  $( [ "$R" = us-east-1 ] || echo --create-bucket-configuration LocationConstraint="$R" )
aws s3api put-public-access-block --bucket "$B" --public-access-block-configuration \
  BlockPublicAcls=true,IgnorePublicAcls=true,BlockPublicPolicy=true,RestrictPublicBuckets=true
aws s3api put-bucket-encryption --bucket "$B" --server-side-encryption-configuration \
  '{"Rules":[{"ApplyServerSideEncryptionByDefault":{"SSEAlgorithm":"AES256"}}]}'

sed "s/BUCKET/$B/g" deploy/kagent-install/iam-policy.json > /tmp/factory-iam-policy.json
aws iam create-policy --policy-name agent-factory-s3 --policy-document file:///tmp/factory-iam-policy.json
aws iam create-user --user-name agent-factory-s3
aws iam attach-user-policy --user-name agent-factory-s3 --policy-arn arn:aws:iam::<ACCOUNT_ID>:policy/agent-factory-s3
aws iam create-access-key --user-name agent-factory-s3       # save both values: shown once

FACTORY_S3_BUCKET=$B AWS_PROFILE=<admin> ./scripts/factory-s3-setup.sh   # lifecycle: 14 d Snapshots, 180 d Run Artifacts
```

Do **not** use `scripts/factory-s3-move.sh`: it hardcodes the homelab policy ARN (`agnetic-factory-s3`, a typo kept on purpose).

The policy allows list/get/put/delete only under `factory-local/`. If Snapshots later fail with 403 on `HeadBucket`, drop the prefix condition on the `ListBucket` statement ([kagent-install README, known gaps](../../deploy/kagent-install/README.md)).

### 3.3 Prove the boundary

```sh
export AWS_ACCESS_KEY_ID=… AWS_SECRET_ACCESS_KEY=…     # the factory user's, in a throwaway shell
echo ok | aws s3 cp - "s3://$B/factory-local/probe.txt"      # succeeds
echo no | aws s3 cp - "s3://$B/outside.txt"                  # AccessDenied
aws s3 rm "s3://$B/factory-local/probe.txt"
```

Static keys are the phase 1 choice (ADR 0009). Web identity is phase 2.

## 4. Images and registry

Images go to `artifactory.test.net` (D2). The deploy script requires **digest-pinned** references, so a tag alone will not do.

### 4.1 What the Artifactory repository must satisfy

| Requirement | Why | Check |
|---|---|---|
| A **Docker** repository (local), with anonymous **read** | Nodes pull the Dispatcher image and the Harness image with no credentials, and neither manifest carries an `imagePullSecret` | `curl -s -o /dev/null -w "%{http_code}\n" https://artifactory.test.net/v2/` returns 200 or 401 on the registry root, then pull a test image from a machine with no `docker login` |
| Push needs credentials | You asked for this | `docker push` without login fails |
| **Anonymous access enabled globally** in Artifactory, and a permission target granting `anonymous` Read on this repo | Both are required. Enabling only one still prompts for a password | Artifactory Admin, Security, Settings, "Allow Anonymous Access" |
| Multi-arch manifests (`linux/arm64,linux/amd64`) accepted | The build scripts push a manifest list | Check after the first push that the manifest list shows both platforms |
| Tags can be overwritten, or you use a fresh tag each build | `build-factory-harness.sh` defaults to the tag `spike`. Artifactory repos often forbid overwriting a tag | Pass an explicit tag per build, as below |
| The URL layout you use works | Artifactory serves Docker by repository path (`artifactory.test.net/<repo-key>/<image>`) or by subdomain/port, depending on setup | Use whatever `docker pull` works with. Substitute it below |
| **TLS the nodes trust** | `.test.net` is often an internal CA. containerd on every node must trust it, or pulls fail with `x509: certificate signed by unknown authority`. On Talos that is a machine-config change to the registry TLS settings, which is outside this repo | `talosctl -n <node> image pull artifactory.test.net/<repo-key>/<test-image>` or the equivalent from a node |
| DNS resolves `artifactory.test.net` **from the nodes** | Kubelet and containerd resolve it, not CoreDNS | Same pull test |

### 4.2 Build and push

Anything pushed here becomes the code that runs with your GitHub App key and your S3 keys, so keep the push credential narrow: an Artifactory user or token with deploy rights on this one repository.

```sh
export REG=artifactory.test.net/<repo-key>            # adjust to your layout
docker login artifactory.test.net -u <user>            # prompts for the password or token
export FACTORY_DISPATCHER_IMAGE=$REG/factory-dispatcher
export FACTORY_HARNESS_IMAGE=$REG/factory-harness
./scripts/build-factory-dispatcher.sh                  # tag defaults to the short git SHA
./scripts/build-factory-harness.sh "$(git rev-parse --short HEAD)"    # explicit tag, not "spike"
```

Each script prints `<image>@sha256:<digest>`. Note both references: they are the `DISPATCHER` and `FACTORY_HARNESS_IMAGE` values in section 8. The build uses `docker buildx` and reads the digest from the build metadata, which any registry returns. The Dockerfiles pull their base images from public registries at build time (`golang`, `alpine`, and `ghcr.io/kagent-dev/kagent/codex-harness`), so the **build machine** needs internet access to those even though the cluster does not.

### 4.3 Prove anonymous pull from the cluster before deploying

```sh
kubectl create namespace factory --dry-run=client -o yaml | kubectl apply -f -
kubectl -n factory run pull-test --restart=Never --image="<dispatcher image@sha256:digest>" --command -- true
kubectl -n factory get pod pull-test -w          # expect Completed, not ImagePullBackOff
kubectl -n factory delete pod pull-test
```

Do the same for the harness image (any namespace; use a `--command -- true` pod). Whether Substrate pulls the harness image the same way a normal pod does is **(untested)**; if the Coder never reaches Ready while this pod test passes, look at how Substrate resolves images.

### 4.4 The Coder's `EgressPolicy` and the registry

`coder.yaml` lets the **sandbox** reach `https://ghcr.io`. The docs do not record why (it came from the ticket 06 spike policy), and the sandbox does not need it to run `git`. With Artifactory:

- Start with the policy unchanged. If the sandbox does not pull anything, nothing more is needed.
- If the Coder fails to start with a pull error that comes from the sandbox side, add `- origin: https://artifactory.test.net` under `destinations` in `coder.yaml` **(untested)**.
- Do not add credentials to that rule. Anonymous read is the design.

The Dispatcher needs no registry egress at all: its pod image is pulled by the kubelet, not by the Dispatcher process.

## 5. Cluster preparation

Confirm `kubectl config current-context` once more.

### 5.1 Namespaces

`scripts/lib/factory-env.sh` creates `kagent` and `ate-system` (privileged) and `factory` (restricted) if missing and **relabels them** every run. It is called by `factory-secrets.sh`, so you normally do not call it yourself.

### 5.2 Postgres for the Dispatcher (decision D1)

The deploy script runs `kubectl -n agentic exec -i postgres-0 -- psql -U litellm -d litellm` and writes `DATABASE_URL=postgres://…@postgres.agentic.svc.cluster.local:5432/…?sslmode=disable`. If you have no such Postgres:

1. Provision a database `factory_dispatcher` and a role `factory_dispatcher` that owns it (managed Postgres, an operator, or a StatefulSet). The Dispatcher creates its own tables on start (`CREATE … IF NOT EXISTS`, additive only).
2. Create the Secret yourself, in namespace `factory`:

```sh
kubectl create namespace factory --dry-run=client -o yaml | kubectl apply -f -
kubectl -n factory create secret generic factory-dispatcher-db \
  --from-literal=PASSWORD='<password>' \
  --from-literal=DATABASE_URL='postgres://factory_dispatcher:<password>@<host>:5432/factory_dispatcher?sslmode=<disable|require>'
```

Use `sslmode=require` (or stronger) for anything not in-cluster.
3. Edit the Postgres egress rule in `deploy/factory-dispatcher/dispatcher.yaml` to match where it lives. In-cluster: change the `k8s:io.kubernetes.pod.namespace: agentic` and `app: postgres` labels. External: replace that rule with a `toFQDNs` or `toCIDR` rule on port 5432.
4. If the Postgres namespace has its own default-deny policy, add an **ingress** rule allowing `namespace factory`, `app: factory-dispatcher` on 5432. Both sides must allow it, as on the homelab.
5. Skip the script's database block (section 8 gives the manual apply).

### 5.3 Network policy

`dispatcher.yaml` allows, from the Dispatcher: DNS, kagent controller `:8083`, Postgres `:5432`, and 443 to exactly `api.github.com`, `github.com`, `<bucket>.s3.<region>.amazonaws.com` and `s3.<region>.amazonaws.com`. Ingress is allowed only from namespaces `kagent` and `ate-system` and the node.

- If your DNS service is not `kube-system` / `k8s-app: kube-dns`, edit the DNS rule.
- If something else (Argo CD, Flux) owns policies in `factory`, commit the policy there too, or it is reverted.
- Cilium's `*` wildcard matches **one** DNS label, so S3 hosts must be listed exactly, which the script does from `FACTORY_S3_BUCKET` and `FACTORY_S3_REGION`.
- If egress to the internet goes through a proxy or firewall, allow those same hosts there.

### 5.4 Pull secrets

None needed with anonymous pull from Artifactory (section 4). The Dispatcher Deployment has no `imagePullSecrets` and `coder.yaml` has no pull-secret field, so if you later make the repository authenticated you must add them to both, which is **(untested)**.

## 6. Secrets

Write `~/.secrets/factory.env` (mode 600; the scripts warn if it is not), using the **new** values:

```sh
OPENAI_API_KEY=sk-...                    # dedicated project, hard spend limit (D4)
FACTORY_S3_BUCKET=<bucket>
FACTORY_S3_REGION=<region>
FACTORY_S3_ACCESS_KEY_ID=AKIA...         # the agent-factory-s3 user
FACTORY_S3_SECRET_ACCESS_KEY=...
FACTORY_GITHUB_APP_ID=<app id>
FACTORY_GITHUB_APP_PRIVATE_KEY_FILE=~/.secrets/<org>-factory-app.pem
FACTORY_GITHUB_READ_TOKEN=github_pat_... # the machine user's token
```

Use a **separate** file per environment, for example `~/.secrets/factory-<org>.env`, and select it with `FACTORY_ENV_FILE=…`. Values in the file override your shell environment.

**Before running `factory-secrets.sh`, look at what it will overwrite on a cluster that already runs kagent:**

```sh
kubectl -n ate-system get secret factory-s3 -o jsonpath='{.metadata.creationTimestamp}{"\n"}' 2>&1
kubectl -n kagent get secret kagent-push-signing kagent-openai 2>&1
```

`factory-secrets.sh` applies `factory-s3` in **both** `ate-system` and `factory`, `factory-openai`, `factory-github-app` and `factory-github-read`, and creates `kagent-push-signing` only if absent. Re-applying `ate-system/factory-s3` **changes the credentials Substrate uses for every agent's Snapshots**. See section 7.

```sh
export FACTORY_ENV_FILE=~/.secrets/factory-<org>.env
kubectl config current-context           # last look
./scripts/factory-secrets.sh             # non-zero exit names anything skipped
```

## 7. Point kagent's Snapshots at the new bucket

Substrate's object-store plugins hold **one** credential set for the whole cluster (`ate-system/factory-s3`). Each Harness chooses only its own `snapshotPolicy.location`. So the new AWS account's keys must serve every agent that snapshots. Snapshots are disposable (14-day expiry), so moving them loses nothing durable.

| Existing Substrate config | Do this |
|---|---|
| Already `storageBackend: s3` with `objectStorePlugin` env from `ate-system/factory-s3` | `factory-secrets.sh` already swapped the keys. Restart the Substrate API server and atelet pods so they re-read them: `kubectl -n ate-system rollout restart deploy,ds` |
| Bundled RustFS, or a different Secret name | Upgrade Substrate with `deploy/kagent-install/substrate-values.yaml` (`rustfs.enabled: false`, `atelet.storageBackend: s3`, `objectStorePlugin.extraEnv` from `factory-s3`) |
| Other agents on this cluster depend on the old store | Stop here and decide. Do not mix two accounts through one credential set |

If you must change the install, **do not run `scripts/install-kagent.sh` as is**. It applies this repo's values over yours, including telemetry endpoints pointing at `monitoring-alloy-receiver.monitoring.svc:4317` (which will not exist) and WorkerPool sizing guessed for a 4.5 GiB homelab node. Make an environment copy first:

```sh
cp -R deploy/kagent-install deploy/kagent-install-<env>
# edit in the copy: remove or repoint both telemetry blocks, set WorkerPool requests/limits
# for your nodes, keep the push/signing and S3 settings, and keep versions pinned
kagent --config deploy/kagent-install-<env>/cli-config.yaml install --namespace kagent   # CLI must be alpha16
```

Keep `config.push.*`, `controller.push.signing.secretName` and the `providers.openAI` block (`model: gpt-6-luna`, `apiFormat: responses`) unless you know your model account differs.

**Verify Snapshots reach S3** (from `deploy/kagent-install/README.md`):

```sh
kubectl port-forward -n kagent svc/kagent-controller 8083:8083 &
sed "s/FACTORY_S3_BUCKET/${FACTORY_S3_BUCKET}/" deploy/kagent-install/snapshot-check.yaml | kubectl apply -f -
kagent agent session create --agent snapshot-check -n kagent       # note the session id
kagent agent invoke --session <SESSION_ID> --task ping -n kagent   # expect "pong"
aws s3 ls "s3://${FACTORY_S3_BUCKET}/factory-local/substrate/" --recursive | head   # objects appear
kubectl delete -f deploy/kagent-install/snapshot-check.yaml
```

Do not continue until this passes. A Coder Run depends on suspend and resume working.

## 8. Deploy the Dispatcher and the Coder

```sh
export FACTORY_ENV_FILE=~/.secrets/factory-<org>.env
export FACTORY_REPOS="<ORG>/factory-sandbox=coder"
export FACTORY_HARNESS_IMAGE=artifactory.test.net/<repo-key>/factory-harness@sha256:<digest>
DISPATCHER=artifactory.test.net/<repo-key>/factory-dispatcher@sha256:<digest>
```

### 8.1 If you have the homelab-style Postgres

```sh
./scripts/factory-dispatcher-deploy.sh "$DISPATCHER"
```

### 8.2 If you provisioned Postgres yourself (section 5.2)

This is exactly what the script's `render` and apply steps do, minus the database block:

```sh
render() {
  sed -e "s|__DISPATCHER_IMAGE__|${DISPATCHER}|" -e "s|__FACTORY_REPOS__|${FACTORY_REPOS}|" \
      -e "s|__HARNESS_IMAGE__|${FACTORY_HARNESS_IMAGE}|" -e "s|__FACTORY_S3_BUCKET__|${FACTORY_S3_BUCKET}|" \
      -e "s|__S3_BUCKET_HOST__|${FACTORY_S3_BUCKET}.s3.${FACTORY_S3_REGION}.amazonaws.com|" \
      -e "s|__S3_REGION_HOST__|s3.${FACTORY_S3_REGION}.amazonaws.com|" "$1"
}
render deploy/factory-dispatcher/dispatcher.yaml | kubectl apply -f -
kubectl -n factory rollout status deploy/factory-dispatcher --timeout=180s
render deploy/factory-dispatcher/coder.yaml | kubectl apply -f -
kubectl -n kagent wait --for=condition=Ready agent.api.kagent.dev/coder --timeout=300s
```

(`FACTORY_S3_BUCKET` and `FACTORY_S3_REGION` must be set; export them from the env file.)

### 8.3 Settings you may want to change

Set in `dispatcher.yaml`; the table is from [dispatcher.md section 7](dispatcher.md#7-process-wiring-and-configuration).

| Variable | Manifest value | Note |
|---|---|---|
| `MAX_CONCURRENT_RUNS` | `3` | The code default is 1. Three sandboxes share the WorkerPool's memory (2 Gi limit on the homelab), so size it to your nodes |
| `CI_WAIT_LIMIT` | `30m` | How long a done Run waits for required checks to report |
| `SESSION_RETENTION` | `168h` | Finished Sessions stay readable in the kagent UI this long |
| `SWEEP_INTERVAL` | default `60s` | Not in the manifest |
| Run Limits (60 min active, 3 CI Rounds) | code only | No env var. Change `DefaultConfig` and rebuild |

## 9. Smoke test

1. **Dispatcher up:** `kubectl -n factory logs deploy/factory-dispatcher --tail=50` shows sweeps with no `sweep:` errors. `kubectl -n factory port-forward svc/factory-dispatcher 8080 &` then `curl -i localhost:8080/healthz` returns 200 (this does not check Postgres, GitHub or kagent).
2. **Coder ready:** `kubectl -n kagent get agent coder` is Ready.
3. **Create a Ticket** in `<ORG>/factory-sandbox` (a small change to `greet.sh` plus its test) and add the label `ready-for-agent`.
4. **Within a minute** the Ticket gains `agent-running` and a comment `Run run-… has picked up this Ticket.`
5. **In the kagent UI** (`https://kagent-talos.test.net`) find the Session named `<ORG>/factory-sandbox#<n> run-…`.
6. **A draft PR** authored by the App appears, with `Closes #<n>`, the Run id and the Session id.
7. **`ci-gate`** runs on the PR. When green, the PR is marked ready and the Run ends `succeeded`.
8. **Run Artifacts:** `aws s3 ls s3://$FACTORY_S3_BUCKET/factory-local/runs/<ORG>/factory-sandbox/<n>/ --recursive` shows `transcript.txt`, `result.json`, `submissions/*.bundle`.
9. **Database:** `select id, state, ci_rounds from runs order by created_at desc limit 5;`

Things that have **never been seen live** and are worth forcing once, each in the sandbox ([ops-and-findings pending checks](ops-and-findings.md#pending-live-checks-suggested-from-the-gaps-above)): a failing check driving CI Rounds 1 to 3, a `needs_info` answer, cancelling a Run by removing `agent-running`, killing the Dispatcher pod mid-Run, and a dropped callback recovered by polling.

Common failures on a fresh environment:

| Symptom | Likely cause |
|---|---|
| Pod `CrashLoopBackOff`, log lists config problems | A required env var is missing: `FACTORY_REPOS`, `GITHUB_APP_ID`, `GITHUB_APP_KEY_FILE`, `DATABASE_URL`, `S3_BUCKET` |
| Crash at start on the key file | The App key is not RSA PEM, or the mount is unreadable (`fsGroup: 10001`, mode `0440` are already in the manifest) |
| Crash at start on Postgres | Wrong URL, password or `sslmode`, or a missing network policy on either side |
| Ticket stays `ready-for-agent`, one comment says "will not work" | The repo has no valid `factory-contract.yaml` on its default branch |
| Ticket stays `ready-for-agent`, nothing else | Repo not in `FACTORY_REPOS`, cap full, an open Blocking Edge, or `sweep:` errors in the log |
| `ImagePullBackOff` | Anonymous read not enabled on the Artifactory repo, `artifactory.test.net` does not resolve or its certificate is not trusted from the nodes, or the digest is wrong (section 4.3) |
| Coder reports `submit_changes` fails | S3 writes timing out (host rule or region), a Protected Path, wrong `base_commit`, or the Run is no longer active |
| `ResumeActor … no worker has room for the actor` for every new Session | A leaked worker slot after a failed suspend: `kubectl -n kagent rollout restart deploy/kagent-default` |
| Clone fails inside the sandbox | The read token expired, lacks the repo, or the org needs to approve it |

## 10. Opt in a real repo

A repo is opted in by three things together: a valid `factory-contract.yaml` on its default branch, the App installed on it, and an entry in `FACTORY_REPOS`.

1. **CI gate first.** Required check, plus branch protection and CODEOWNERS, before any agent PR can land ([ADR 0010](../adr/0010-talos-homelab-as-pilot-repo.md) did this for `talos-homelab`).
2. **Contract**, based on `deploy/factory-sandbox/factory-contract.yaml`:

```yaml
version: 1
setup: []                     # commands the Coder runs after cloning
checks: [./test.sh]           # commands it must pass before submitting
requiredChecks: [ci-gate]     # names of CI checks that must be green; at least one
protectedPaths:               # on top of the defaults (the contract, .github/workflows/, .github/CODEOWNERS)
  - bootstrap/
  - infra/
```

Unknown fields reject the whole file. `*` stays within one directory level and there is no `**`: write `dir/` to protect everything beneath it. List everything that must never be edited by an agent (CI gate, deployment config, anything that controls the factory itself).
3. **Install the App** on the repo (Only select repositories), add it to the Coder token's repository list, and give the machine user Read.
4. **Labels and protection:** `./scripts/factory-repo-setup.sh <ORG>/<repo> <check-name>`.
5. **Add to `FACTORY_REPOS`** (`org/a=coder,org/b=coder`) and re-run section 8. Each repo names the kagent Agent that serves it. `coder` is the only one that exists.
6. **Toolchain.** The harness image has no `helm`, `kubeconform` or `ripgrep`. A repo whose checks need them needs a custom harness (ticket 16, not built).

Pilot success is measured per ADR 0010: at least 50% of PRs merged without humans changing code, median cost per merged PR, label-to-PR time and the `needs-info` rate. Spend per Run has no source today.

## 11. Go-live checklist, rollback and teardown

### Before the first real Ticket

- [ ] Context and account re-checked: `kubectl config current-context`, `aws sts get-caller-identity`, `gh auth status`
- [ ] **kagent UI is authenticated or network-restricted** (D3)
- [ ] OpenAI key is a dedicated project with a hard spend limit (D4)
- [ ] App installed on **only** the factory repos; Coder token is Contents: Read on only those repos
- [ ] Protected Paths cover everything that controls CI, deployment or the factory
- [ ] Branch protection requires the check and a code-owner review on every opted-in repo
- [ ] Postgres is backed up
- [ ] Snapshot check passed (section 7); S3 region is near the cluster
- [ ] Calendar entries: Coder token expiry, App key rotation, IAM key rotation, `kagent-push-signing` (rotating it invalidates in-flight callbacks)
- [ ] You know how to stop a Run: remove `agent-running` or close the Ticket (silent)

### Known gaps that matter more in a shared environment

From [status-and-roadmap.md](status-and-roadmap.md): C1 (no auth on the kagent UI/API), C3 (secrets are static Kubernetes Secrets), C5 (no Postgres backups or migrations), C4 (one Dispatcher replica only; do not scale it), B1 (a Ticket keeps `agent-running` after success), B2 (one Ticket with an open blocker in another repo hides the whole repo's listing), B9 (no spend limit in the Factory).

### Update and roll back

Rebuild, then re-run section 8 with the new digest. The Deployment is `Recreate`, so there are a few seconds with no Dispatcher; the first sweep of the new pod finishes anything cut short. Roll back by running section 8 with the previous digest. Schema changes are additive only.

### Teardown

```sh
kubectl -n kagent delete agent/coder harness/coder remoteMCPServer/factory-tools egresspolicy/coder
kubectl delete namespace factory                        # Dispatcher, its Secrets and policy
kubectl -n kagent delete secret factory-github-read factory-openai
# leave kagent-push-signing, ate-system/factory-s3 and the namespaces if other agents use them
```

Then uninstall the GitHub App from the org, revoke the Coder token, delete the IAM access key and user, and empty or delete the bucket. Run Artifacts under `factory-local/runs/` are the audit record: export them first if you need them. Drop the database only after exporting what you want to keep.

## Appendix A: every value that is hardcoded to the homelab

| Where | Value | Change to |
|---|---|---|
| `scripts/factory-github-wizard.sh` | `OWNER="rkandru"`, repo names, App manifest URL `github.com/settings/apps/new`, token instructions for a personal account | Your org, and the organisation URL (section 2.4). Or skip the wizard |
| `scripts/factory-dispatcher-deploy.sh` | default `FACTORY_REPOS=rkandru/factory-sandbox=coder`; default harness image `ghcr.io/rkandru/factory-harness@sha256:…`; `kubectl -n agentic exec postgres-0 … -U litellm -d litellm`; `DATABASE_URL` host `postgres.agentic.svc.cluster.local` and `sslmode=disable` | Set `FACTORY_REPOS` and `FACTORY_HARNESS_IMAGE`; replace the database block (section 5.2 / 8.2) |
| `scripts/build-factory-dispatcher.sh` | default `ghcr.io/rkandru/factory-dispatcher` | `FACTORY_DISPATCHER_IMAGE=artifactory.test.net/<repo-key>/factory-dispatcher`. The script's header still says `docker login ghcr.io` |
| `scripts/build-factory-harness.sh` | default `ghcr.io/rkandru/factory-harness`, default tag `spike` | `FACTORY_HARNESS_IMAGE=artifactory.test.net/<repo-key>/factory-harness`, pass a tag |
| `scripts/factory-s3-move.sh` | policy ARN `agnetic-factory-s3` | Do not use |
| `scripts/install-kagent.sh` | applies `deploy/kagent-install/` as is | Use an environment copy (section 7) |
| `deploy/factory-dispatcher/dispatcher.yaml` | Postgres egress to namespace `agentic`, `app: postgres`; DNS rule `kube-system`/`k8s-app: kube-dns`; ingress from `kagent` and `ate-system`; Cilium as the CNI | Match your cluster (sections 5.2, 5.3) |
| `deploy/factory-dispatcher/coder.yaml` | `workerPoolRef: kagent-default`; `modelConfig: default-model-config`; Dispatcher URL `factory-dispatcher.factory.svc.cluster.local:8080`; egress to `github.com`, `ghcr.io` | Match what step 1 found; see section 4.4 for the registry. Leave the Service URL alone if you keep namespace `factory` |
| `deploy/kagent-install/kagent-values.yaml` | telemetry to `monitoring-alloy-receiver.monitoring.svc:4317`; model `gpt-6-luna`; WorkerPool 1 Gi / 2 Gi | Remove or repoint telemetry; size for your nodes |
| `deploy/kagent-install/substrate-values.yaml` | same telemetry endpoint | Same |
| `deploy/kagent-install/iam-policy.json` | `BUCKET` placeholder | Substituted by `sed` (section 3.2) |
| `deploy/factory-sandbox/factory-contract.yaml` | `ci-gate`, `.github/` protected | Your check names and paths |
| Go module path `github.com/rkandru/agentic-devops/src/factory-dispatcher` | | Nothing. It is an import path, not a runtime setting |

## Appendix B: what is untested

- Any script or manifest here in an environment other than the homelab
- A GitHub App registered through an **organisation** manifest, and a machine-user fine-grained token on an org
- Artifactory as the registry: anonymous pull by the kubelet and by Substrate, an internal CA trusted by the nodes, and whether the sandbox's `EgressPolicy` needs the registry origin
- A managed or external Postgres with `sslmode=require`
- Cilium replaced by plain `NetworkPolicy`
- Native issue dependencies on your org's plan
- Substrate switching from RustFS or another bucket to S3 on a cluster that already has agents
- A kagent UI exposed on a hostname (ADR 0009 assumed port-forward only)
- The Dispatcher running in a different cluster from kagent
- The Run behaviours already listed as untested in [ops-and-findings.md](ops-and-findings.md#verified-live-vs-only-by-tests): CI Rounds on a real failing check, `needs_info` and `blocked` from a real Coder, active-time cancellation, cancelling a working task, callback recovery by polling, the Session reaper, and restart recovery
