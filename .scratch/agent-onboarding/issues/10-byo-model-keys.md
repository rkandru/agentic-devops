# 10: Bring-your-own model keys

**What to build:** An Agent Spec with `model.keyRef` renders an `ExternalSecret` (from `agents/<team>/…` in OpenBao) plus a per-agent `ModelConfig` whose `apiKeySecret` points at it. Without `keyRef`, the agent keeps `default-model-config`. CI rejects a `keyRef` outside the agent's team path.

**Blocked by:** 04, 06

**Status:** done. Verified live with fake keys only; no valid model key exists yet.

- [x] A team writes a key under its path, and an agent referencing it answers using that key. `demo-dev` stored the key with `scripts/agent-key-put.sh`, and the chain ExternalSecret → Secret → ModelConfig → Agent went Ready. A session's call reached `api.anthropic.com` with that key and got `401 "invalid x-api-key"` (the default is OpenAI). A real answer needs a real key.
- [x] An Agent Spec referencing another team's path fails `agentspec validate`: unit fixtures `ci/foreign-key` and `ci/key-escapes-team`, a CLI run, and real CI (PR #14, `agent-checks` failed). The chart refuses it too.
- [x] Rotating the key in OpenBao reaches the agent without a PR: the Secret updated in 3 s to about 2 min, and the next call in an *already open* session used the new key within about 3.5 min. No rebuild and no restart.
- [x] The key never appears in git, a PR, CI logs or Argo's rendered manifests. It also stays out of kagent, ESO, OpenBao, Argo and ate-system logs and kagent's database (all 0 matches).

## Built

- `scripts/agent-key-put.sh TEAM NAME`: logs in as userpass `TEAM-dev` (password piped from `~/.secrets/openbao-users.json` into curl through jq, never in a variable, argument or output). It writes `secret/agents/TEAM/NAME` property `apiKey` over OpenBao's HTTP API through a temporary port-forward (CA from ConfigMap `external-secrets/openbao-ca`), never root and never `kubectl exec`. The key comes from a hidden prompt or stdin. The script refuses empty keys, whitespace, non-printable characters and more than 4096 characters, prints the version and a 12-hex sha256 fingerprint, and revokes its token on exit. For the company: `BAO_ADDR`/`VAULT_ADDR` plus `BAO_TOKEN`/`VAULT_TOKEN` after `vault login -method=oidc`. `scripts/agent-key-delete.sh` removes the key; shared code is in `scripts/lib/agent-key.sh`.
- Chart: the `keyRef` check is now per segment (no empty, `.` or `..` segments), matching `spec.KeyUnderTeam`. `platform.secretRefreshInterval` went from 15m to **1m**. Goldens were updated, and 5 refusal cases were added to `chart/golden_test.go`.
- `docs/runbooks/model-keys.md`, with a pointer from `docs/runbooks/openbao.md`.
- `agents/demo/byok` (anthropic, `claude-sonnet-4-5`, `keyRef: agents/demo/byok-anthropic`) was deployed through a hand-applied `agent-demo-byok` (the ApplicationSet template output plus `platform.agentic/handover: ticket-10-manual`), then **removed**: folder, Application (resources finalizer, 0 objects left) and OpenBao entry. A fake-key agent would only fail sessions and show up in Backstage. The runbook says how to restore it with a real key.

## Findings

- **Rotation needs no reloader.** kagent never gives the agent the key. It compiles a placeholder (`kagent-credential-injected`) plus a binding `ate-secret://k8s.io/default/kagent/<team>-<agent>-model/apiKey`, and Substrate's egress gateway sets `x-api-key` from the *current* Secret (credential provider cache ≤ 5 min). Secret values are not part of revision identity. Measured: `ModelConfig.status.secretHash` changed and the Agent `desiredRevision` didn't. The credential provider re-resolved 84 s after the write, and the open session's next call used the new key. Worst case is about 1 min (ESO) + 5 min (gateway). A checksum annotation or Reloader would only force rebuilds.
- **OpenBao normalises `..`.** An ExternalSecret with `agents/demo/../platform/t10-probe` fetched the platform team's value. The old chart check (`hasPrefix`) would have passed `agents/demo/../platform/x`, so the chart is now fixed. CI already refused it.
- **ESO reads every team's path** (gap from ticket 06, now proven): a hand-applied ExternalSecret labelled team `demo` fetched `agents/platform/t10-probe` (written by `platform-dev`). CI, the chart and CODEOWNERS are the gate. The fix is a namespace plus SecretStore plus role per team.
- ESO copies the ExternalSecret's `argocd.argoproj.io/tracking-id` onto the Secret. Argo does not adopt it because the tracking ID names the ExternalSecret kind. The Secret is not in `status.resources` or in `argocd app manifests` (git or live).

## Known gaps

- No real key, so no real answer. Run `scripts/agent-key-put.sh demo byok-anthropic` with a real Anthropic key and restore `agents/demo/byok` (runbook).
- **The kagent worker is wedged** (user step): since about 23:41 UTC, ate-api-server has logged `no worker has room for the actor` while `kagent-default` uses 20Mi. The last worker event was a `RestoreWorkload` for another ticket's `demo-hello` session that failed with `runsc create: signal: killed`. Fix: `kubectl -n kagent rollout restart deploy/kagent-default`. Rotating back to a normal fake key was verified at the Secret level only, because no session could start.
- A 60 kB test key was sent as a header and hung that session for about 2 min (Cloudflare 520). The script now caps keys at 4096 characters.
- On the homelab, one person holds every team's password (`openbao-users.json`), so "team identity" is a convention. The company uses SSO groups.
- `agent-key-put.sh` on the homelab needs `pods/portforward` in `openbao`. At the company, Vault's URL replaces that.
- Argo's UI masking of the Secret's data was not checked by hand (no Argo API token used).
- An Agent is Ready whatever its key. A bad key shows only at the first session; ticket 07's smoke check covers that when `smoke.prompt` is set.

## Commits (agentic-devops `feat/agent-onboarding`)

5a70b81 feat (scripts, chart hardening, 1m refresh, demo agent) · 5b65f28 docs (runbook, key size guard) · c7c91f8 chore (remove demo/byok) · c6a20e0 docs (record the removed example). Throwaway PRs #14 and #15 were closed unmerged and their branches deleted.
