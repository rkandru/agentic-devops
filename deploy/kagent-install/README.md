# kagent 1.0.0-alpha16 install (homelab)

The pinned, rerunnable kagent install for the Agent Factory's phase 1 homelab
(ADR 0002, ADR 0009). It replaces the kagent 0.9.12 Argo CD Applications that
`talos-homelab` used to carry. Those are gone, so a rebuilt cluster no longer
comes back with 0.x.

| File | What it is |
|---|---|
| `cli-config.yaml` | `kagent install` config: every chart version, pinned |
| `kagent-values.yaml` | kagent chart: push callbacks to in-cluster URLs, signed; telemetry to Alloy; WorkerPool sizing |
| `substrate-values.yaml` | Agent Substrate chart: Snapshots to real S3 (bundled RustFS off); telemetry to Alloy |
| `iam-policy.json` | the factory S3 user's policy: `factory-local/` only |
| `s3-lifecycle.json` | Snapshots expire after 14 days, Run Artifacts after 180 |
| `snapshot-check.yaml` | throwaway agent for the verification below |

## Rebuild order

From a fresh `talos-homelab` cluster (its README, "Bootstrap"):

1. **One-time AWS setup (you, with admin credentials).** Create the bucket,
   and an IAM user with only the policy that `scripts/factory-s3-setup.sh`
   prints. Give the user an access key. Then apply the lifecycle rules:
   `AWS_PROFILE=<admin> ./scripts/factory-s3-setup.sh`.
2. **Write `~/.secrets/factory.env`** (`chmod 600`), with the variables listed
   in `scripts/lib/factory-env.sh`. The OpenAI key should come from a
   dedicated project with a hard spend limit (spec, story 36). The GitHub
   values come from ticket 02: `./scripts/factory-github-wizard.sh` writes
   them, and they can be added later.
3. `./scripts/factory-secrets.sh`: creates the namespaces and every factory
   Secret. It exits non-zero and names anything it skipped.
4. `./scripts/install-kagent.sh`: checks the CLI version and the cluster's
   pod-certificate APIs, then runs `kagent install` with this config.

Steps 3 and 4 are safe to re-run at any time.

## Verify Snapshots reach S3

The ticket's last acceptance check: a trivial agent runs, idles, and its
Snapshot appears under `factory-local/substrate/`. kagent suspends a sandbox at
every Turn boundary, so a single Turn is enough.

```sh
kubectl port-forward -n kagent svc/kagent-controller 8083:8083 &
sed "s/FACTORY_S3_BUCKET/${FACTORY_S3_BUCKET}/" deploy/kagent-install/snapshot-check.yaml \
  | kubectl apply -f -
kagent agent session create --agent snapshot-check -n kagent        # note the session ID
kagent agent invoke --session <SESSION_ID> --task ping -n kagent    # expect "pong"
aws s3 ls "s3://${FACTORY_S3_BUCKET}/factory-local/substrate/" --recursive | head
# expect objects under .../atespaces/kagent/actors/<actor-uid>/snapshots/
kubectl delete -f deploy/kagent-install/snapshot-check.yaml
```

## Known gaps, to check on first install

These come from reading the alpha16 sources, not from running them:

- **Pod Security.** Talos enforces `baseline`. Atelet mounts host paths, so
  `ate-system` and `kagent` are labelled `privileged` by the scripts. If
  WorkerPool pods are still rejected, `kubectl -n kagent get events` says why.
- **IAM `ListBucket`** is limited to the `factory-local/` prefix. If Substrate
  turns out to call `HeadBucket` (which carries no prefix) and Snapshots fail
  with 403, drop the condition on that statement. That exposes object names
  only, not their contents.
- **WorkerPool memory** (`kagent-values.yaml`) is a first guess for a 4.5GiB
  worker node. Ticket 06 tunes it against the real Coder toolchain.
- **Telemetry is metrics only.** Traces and logs need a destination, plus a
  check that prompt content is not captured, which is ticket 14.
- **Leftovers from 0.x.** On a cluster that still has kagent 0.9.12, `kagent
  install` refuses to adopt the old CRDs. Remove them first (`kagent
  uninstall`, or delete the `*.kagent.dev` CRDs). `deploy/kagent/` in this repo
  is 0.x config and is no longer synced by anything.
