# Runbook: bring-your-own model keys

An agent runs on the platform's default model (`default-model-config`, the
platform's key) unless its Agent Spec names a model with the team's own key.
This runbook covers storing that key, pointing an agent at it, rotating it, and
what keeps one team away from another team's key.

| What | Where |
|---|---|
| Where a team's key lives | OpenBao (Vault at the company), KV v2 mount `secret`, path `agents/<team>/<name>`, property `apiKey` |
| Who can write it | the team's own identity: userpass `<team>-dev` on the homelab, SSO group → policy `team-<team>` at the company. Never root. |
| Scripts | `scripts/agent-key-put.sh TEAM NAME`, `scripts/agent-key-delete.sh TEAM NAME` |
| What the chart renders for `model` | `ExternalSecret` and `ModelConfig` `<team>-<agent>-model` in `kagent`; ESO makes the Secret `<team>-<agent>-model` with key `apiKey` |
| OpenBao/ESO operations | `docs/runbooks/openbao.md` |

## How the key travels

```mermaid
flowchart LR
  D["developer<br/>agent-key-put.sh demo anthropic"] -->|"team login, HTTPS"| B["OpenBao<br/>secret/agents/demo/anthropic<br/>property apiKey"]
  B -->|"ESO reads every 1m<br/>(read-only identity)"| S["Secret demo-byok-model<br/>key apiKey"]
  E["ExternalSecret demo-byok-model<br/>(rendered by the chart, synced by Argo)"] -.-> S
  M["ModelConfig demo-byok-model<br/>apiKeySecret: demo-byok-model"] -.-> S
  A["Agent demo-byok<br/>modelConfig: demo-byok-model"] --> M
  S -->|"credential provider reads the Secret<br/>(cache up to 5 min)"| G["Substrate egress gateway<br/>sets x-api-key on the way out"]
  G --> P["api.anthropic.com"]
```

- Git, the PR, CI and Argo CD only ever hold the **path** (`keyRef`).
- The agent's sandbox never holds the key either. kagent compiles the agent with
  a placeholder (`kagent-credential-injected`) where the SDK wants a key, plus a
  binding `ate-secret://k8s.io/default/kagent/<team>-<agent>-model/apiKey` for
  the provider's origin. Substrate's egress gateway swaps the placeholder for the
  Secret's current value on each outgoing request (kagent 1.0.0-alpha16,
  `go/core/internal/translator/credentials.go`, `docs/architecture/credential-injection.md`).

## 1. Store the key (developer)

Homelab, logged in as your team (the script reads the `<team>-dev` password from
`~/.secrets/openbao-users.json` itself and never prints it):

```sh
scripts/agent-key-put.sh demo anthropic                   # prompts; input hidden
pbpaste | scripts/agent-key-put.sh demo anthropic         # or from stdin
# logged in as demo-dev (policy team-demo)
# wrote secret/agents/demo/anthropic property apiKey: version 1, sha256 fbe44f541b76...
# Agent Spec: model.keyRef: agents/demo/anthropic
# team token revoked
```

- The key is never an argument, so it doesn't show in `ps` or shell history,
  and it is never echoed. The script refuses an empty key, one with whitespace
  or control characters, and one longer than 4096 characters.
- It talks to OpenBao's HTTP API through a temporary `kubectl port-forward` to
  `svc/openbao`, trusting the CA from ConfigMap `external-secrets/openbao-ca`.
  It needs no `kubectl exec` and no root token. The team token is revoked on exit.
- The `sha256` prefix is a fingerprint, not the key. Use it to check which key a
  Secret holds without reading it:
  `kubectl -n kagent get secret <team>-<agent>-model -o jsonpath='{.data.apiKey}' | base64 -d | shasum -a 256 | cut -c1-12`.
- A team can only write under its own folder: OpenBao answers 403 for
  `agents/<other-team>/...` and `platform/...` (policy `team-<team>`, tested by
  `scripts/openbao-smoke-test.sh`).

The same through the UI: `kubectl -n openbao port-forward svc/openbao 8200:8200`,
open `https://localhost:8200/ui`, method **Username**, user `demo-dev`. You see
only `secret/agents/demo/`. Create the secret `anthropic` with the key `apiKey`.

**At the company (Vault + SSO).** Log in with SSO, then run the same script against Vault:

```sh
export VAULT_ADDR=https://vault.<company>   # plus VAULT_CACERT if Vault uses the corporate CA
vault login -method=oidc                    # SSO; your group maps to policy team-<team>
export BAO_TOKEN="$(cat ~/.vault-token)"    # or VAULT_TOKEN
scripts/agent-key-put.sh <team> anthropic   # same path, same property; it doesn't revoke your token
# or with the Vault CLI alone:
vault kv put -mount=secret agents/<team>/anthropic apiKey=-    # paste the key, then Ctrl-D
```

Paths, property and Agent Specs are identical. Only the address and login differ.

## 2. Point the agent at it (PR)

```yaml
spec:
  model:
    provider: anthropic          # anthropic | openai | gemini | mistral
    name: claude-sonnet-4-5      # the provider's model name
    keyRef: agents/demo/anthropic
```

Merging it gives the agent `ExternalSecret`/`ModelConfig` `<team>-<agent>-model`,
and the Agent's `modelConfig` switches from `default-model-config` to it. Without
`model`, nothing changes: the agent stays on the default.

Check it on the cluster:

```sh
kubectl -n kagent get externalsecret demo-byok-model        # STATUS SecretSynced, READY True
kubectl -n kagent get secret demo-byok-model -o jsonpath='{.data}' | jq keys   # ["apiKey"]
kubectl -n kagent get modelconfig demo-byok-model -o json | jq '[.status.conditions[] | {type, status}]'   # Accepted, ResolvedRefs True
kubectl -n kagent get agent demo-byok                       # READY True
```

`Agent Ready` does not prove the key works: kagent never calls the provider to
build the agent. A wrong key shows up on the first session as the provider's 401.
Ticket 07's smoke check (`smoke.prompt`) catches that after sync.

## 3. Rotate (no PR)

Run `scripts/agent-key-put.sh <team> <name>` again with the new key. Nothing in
git changes. What happens next:

| Step | Takes | Measured 2026-12-13 |
|---|---|---|
| ESO re-reads the path (chart `platform.secretRefreshInterval: 1m`) and updates the Secret | up to about 1 min; longer while ESO is busy (it runs `--concurrent=1`) | 3 s, 11 s, 46 s, and once 80-125 s while other ExternalSecrets were being created |
| kagent sees the new Secret: `ModelConfig.status.secretHash` changes. The Agent's revision does **not** change (Secret values are not part of revision identity), so there is no rebuild, no restart and no new golden snapshot. | at once | `secretHash` changed with the Secret; `desiredRevision` unchanged |
| Substrate's credential provider re-reads the Secret for the gateway | up to 5 min (gateway cache) | re-resolved `demo-byok-model` 84 s after the write |
| Calls use the new key, **including from sessions already open** | | the next call in an already-open session used the new key (its error changed) |

So a rotation is live everywhere within about 6 minutes, with no rollout. A
checksum annotation or Reloader would only force needless agent rebuilds, so the
chart has neither.

- To skip the ESO wait (DevOps, or anyone with access to `kagent`):
  `kubectl -n kagent annotate externalsecret <team>-<agent>-model force-sync=$(date +%s) --overwrite`.
  The gateway cache can't be flushed from outside. It refreshes within 5 minutes.
- **Leaked key:** revoke it at the provider first. That takes effect at once,
  whatever the caches hold. Then store the new one.
- Why 1 minute: one OpenBao read per agent per minute is trivial (100 agents
  is fewer than 2 reads a second), and the gateway's 5 minutes dominates anyway.

## 4. Remove a key

1. Remove `model` from the Agent Spec, or delete the agent, in a PR. Argo prunes the
   `ExternalSecret` and `ModelConfig`, and the Secret goes with its ExternalSecret.
2. Then `scripts/agent-key-delete.sh <team> <name>` deletes every version.

Done the other way round, the ExternalSecret goes `SecretSyncedError`. The old
Secret stays (ESO's default `deletionPolicy: Retain`), so the agent keeps
working on the old key until step 1.

## What stops a team using another team's key

| Gate | Stops | Status |
|---|---|---|
| OpenBao policy `team-<team>` | writing or reading another team's path with your team login | enforced by OpenBao |
| `agentspec validate` in CI (`spec.KeyUnderTeam`) | a spec whose `keyRef` is not `agents/<its team>/<name>`, including `..`, `.` and empty segments | required check; a PR with `keyRef: agents/platform/anthropic` failed `agent-checks` (2026-12-13) |
| The chart (`templates/model.yaml`) | the same rule again, at render time in Argo CD, for a spec that skipped CI | `ComparisonError ... must be under agents/<team>/`, nothing applied |
| CODEOWNERS on `charts/` and the AppProject | a team changing the chart or rendering its own `ExternalSecret` | DevOps review |
| ESO | **nothing.** ESO has one identity (policy `platform-read`) that reads every `agents/*` path. An `ExternalSecret` in `kagent` naming another team's path gets that team's key. | known gap (ticket 06) |

Verified 2026-12-13 with throwaway objects, removed afterwards. Team `platform`
stored a dummy at `agents/platform/t10-probe` with its own login. A hand-applied
`ExternalSecret` labelled as team `demo` and pointing there went `SecretSynced`,
and its Secret held the platform team's value (fingerprints matched). OpenBao
also **normalises `..`**: `remoteRef.key: agents/demo/../platform/t10-probe`
fetched the same platform value. The chart's earlier check (prefix only) would
have let that through. It now checks segments the way `agentspec validate`
does, with tests in `src/agentspec/chart/golden_test.go`.

So inside the cluster, CI and the chart are the gate, not OpenBao. Closing this
needs a namespace per team, each with a namespaced `SecretStore` and a Kubernetes
auth role whose policy covers only `agents/<team>/*`. That is the ticket 06 follow-up.

## Where the key does not appear

Checked 2026-12-13 with fake keys (`sk-ant-test-not-a-real-key-...`) by
counting matches, never printing values. Everywhere it was 0:

- git: `git log -p --all`, and the working tree
- the PRs and CI: two throwaway PRs touching `agents/demo/byok` (#14 foreign
  `keyRef`, refused; #15 a description change, passed). Their bodies, comments
  and full `agents-ci` logs contain only the path.
- Argo CD: `kubectl -n argocd get application agent-demo-byok -o yaml`, and the
  manifest API (`argocd app manifests --source git` and `--source live`) list
  `Agent`, `ConfigMap`, `ExternalSecret` and `ModelConfig` only. The Secret is
  not an Argo-managed resource. ESO copies the ExternalSecret's
  `argocd.argoproj.io/tracking-id` annotation onto it, but the annotation names
  the ExternalSecret, so Argo does not adopt or prune it. The UI shows it as a
  child of the ExternalSecret. Argo CD masks Secret data in the UI and API; that
  was not checked by hand here.
- logs over 2 hours: every pod in `kagent` (controller, worker, UI, Postgres),
  `external-secrets`, `openbao` (the audit log HMACs values), `argocd` and
  `ate-system` (egress gateway, credential provider, which logs the Secret
  *name* only)
- kagent's database (`pg_dumpall`): neither the key nor the placeholder
- the session's error: Anthropic's `401 ... "invalid x-api-key"` names no key

## The demo/byok example (removed)

`agents/demo/byok` (team `demo`, `provider: anthropic`, `name: claude-sonnet-4-5`,
`keyRef: agents/demo/byok-anthropic`) was deployed on 2026-12-13 through a
hand-applied Application `agent-demo-byok`, exactly as the ApplicationSet
template renders it, and ran the checks above with fake keys. A session's
first call reached `https://api.anthropic.com/v1/messages` and got
`401 ... "invalid x-api-key"`. The platform default is OpenAI, so this proves
the team's key was used.

It was then removed: the folder, the Application (its resources finalizer
deleted the Agent, ConfigMap, ModelConfig and ExternalSecret, and the Secret
went with the ExternalSecret) and the OpenBao entry (`agent-key-delete.sh demo
byok-anthropic`). An agent whose key can never work would only fail sessions
and show up in Backstage. The rendered shape stays covered by the chart golden
`src/agentspec/testdata/golden/key-ref.yaml`.

To try it with a real key: restore the folder with
`git checkout 5a70b81 -- agents/demo/byok`, run
`scripts/agent-key-put.sh demo byok-anthropic`, then merge (or hand-apply the
Application as in `docs/runbooks/agents-argocd.md`).

## Troubleshooting

| Symptom | Cause | Fix |
|---|---|---|
| `agent-key-put.sh`: `HTTP 403 on POST /v1/secret/data/agents/...` | not your team's folder, or the wrong login | use your own team, check `catalog/teams.yaml` |
| `agent-key-put.sh`: `kubectl port-forward ... failed` | no access to `openbao` on this cluster | set `BAO_ADDR` (and `BAO_CACERT`) to an address you can reach |
| ExternalSecret `SecretSyncedError`, `could not get secret data from provider` | no key at `keyRef`, the property isn't `apiKey`, or OpenBao is sealed | store it with the script; `docs/runbooks/openbao.md` "Unseal" |
| ModelConfig `ResolvedRefs False`, `APIKeySecretKeyNotFound` | the Secret exists without key `apiKey` | as above; the property must be `apiKey` |
| Session fails `401 ... invalid x-api-key` (Anthropic) or `401 Unauthorized` (OpenAI) | the key is wrong or revoked | store the right key. It is live within about 6 minutes, with no PR. |
| Session input "not accepted; retry after the session becomes available" | the `kagent-default` worker (1 replica) has no room (`no worker has room for the actor` in `ate-api-server`). Idle sessions hold it. | delete finished sessions (`kagent agent session delete`) |
