# 07: Post-sync smoke check reported on the pull request

**What to build:** An Argo `PostSync` hook Job in the chart. It waits up to 5 minutes for the `Agent` to be Ready. If the Agent Spec sets `smoke.prompt`, it sends that over A2A and checks for a non-empty reply. It comments the outcome on the PR that merged the commit, and fails (marking the Application Degraded) without rolling anything back.

**Blocked by:** 04

**Status:** built; the live answer round-trip and the PR comment wait on human steps (below)

- [ ] A healthy agent gets a "Ready, answered: <first lines>" comment on its merged PR
- [ ] An agent with a bad tool allowlist or a missing key gets a failure comment naming the cause, and its Application is Degraded
- [x] The hook Job has `backoffLimit` and `activeDeadlineSeconds` so it can never wedge the Application (see PLATFORM-BUILD-NOTES finding 15)
- [x] The Job's identity can read Agents and comment on PRs and nothing else

## Built

- `src/agent-smoke` (Go, its own module, unit-tested with fakes for Kubernetes, A2A, sessions and GitHub). It waits for the Agent to be Ready: `Ready=True` from the current generation, `observedGeneration` current, `desiredRevision == latestSuccessfulRevision`, seen on two reads in a row. If `spec.smoke.prompt` is set, it creates a Session as user `agent-smoke` (gRPC SessionService) and sends the prompt over kagent's JSON-RPC A2A gateway (`POST /agents/<ns>/<name>`). It retries `KAGENT_SEND_NOT_ACCEPTED` with the same message, polls a working task, and requires a COMPLETED task with non-empty text. FAILED, INPUT_REQUIRED and a timeout fail the check with kagent's message. It then deletes the Session, retrying Unavailable/FailedPrecondition. Finally it comments on the PR. Exit codes: 0 pass, 1 verdict, 3 config.
- Image `ghcr.io/rkandru/agent-smoke@sha256:e0ccc919...` (`scripts/agent-smoke-build.sh`): scratch plus one static binary and the CA bundle, uid 65532, arm64 and amd64.
- `charts/kagent-agent/templates/smoke-job.yaml` renders two hook Jobs. PostSync `<name>-smoke` runs the check. SyncFail `<name>-smoke-syncfail` runs when the sync itself failed (a missing key makes the ExternalSecret Degraded, so PostSync never runs) and still tells the PR why. Both have `backoffLimit: 1`, `activeDeadlineSeconds` (600 and 120), a `podFailurePolicy` that fails at once on exit 1 or 3, and `BeforeHookCreation,HookSucceeded`. Pods run non-root, read-only root filesystem, drop ALL, seccomp RuntimeDefault, no privilege escalation, 200m/64Mi limits, and mount the GitHub credential with `optional: true`. Job names stay within 63 characters, with a hash for long names. `smokeCheck.enabled: false` turns both off.
- `charts/agent-catalog`: `agent-smoke.yaml` (ServiceAccount, a Role that can only get/list/watch Agents, the RoleBinding, and ExternalSecret `agent-smoke-github` from OpenBao `platform/agent-smoke/github` with `dataFrom.extract`) and `netpol-agent-smoke.yaml` (Cilium, default-deny both ways; egress only to the API server, kagent-controller:8083, kube-dns, and api.github.com:443).
- GitHub: credential `token` (PAT), or `appId` + `privateKey` (App; installation token minted with `{pull_requests: write}` on this repo only). PR found by `commits/{sha}/pulls`, falling back to matching `merge_commit_sha` among closed PRs on 403/404. Comments only if the PR touched `agents/<team>/<agent>/`. One sticky comment per agent, updated on re-run. SyncFail never overwrites the PostSync result for the same commit. No credential, or no revision: the result is logged and the comment skipped; the verdict is unchanged.
- `scripts/agent-smoke-github-credential.sh app <id> <key.pem> | token` writes the credential to OpenBao (stdin only, never printed; checks a PAT first).
- Goldens regenerated; new `TestSmokeJobs` (bounds, identity, security context, digest pin, env, disable, long names). kubeconform has `schemas/kubernetes/job-batch-v1.json` and resolves kinds via `{{.KindSuffix}}` (ticket 03 changed CI to match, 39c863d). `go test ./...` passes in `src/agentspec` and `src/agent-smoke`.
- Runbook: `docs/runbooks/agents-argocd.md`, "Smoke check".

## Evidence (2026-12-13/14)

- Identity: `kubectl auth can-i --list -n kagent --as=system:serviceaccount:kagent:agent-smoke` lists only `agents.api.kagent.dev [get list watch]` plus the default discovery rules. `get secrets`, `get configmaps`, `get modelconfigs`, `get pods`, `create jobs`, `create/patch/delete agents` and `get applications` (argocd) are all `no`.
- `agent-catalog` synced the SA, Role, RoleBinding, CNP (VALID True) and ExternalSecret. The ExternalSecret is `SecretSyncedError` until the credential exists (human step).
- Causes the check names, from live probes: an Agent whose ModelConfig Secret is missing reports `ResolvedRefs=False (ReferenceResolutionFailed): resolve ModelConfig "...": secret ... not found` (used verbatim in a unit test). The default model's A2A reply is `TASK_STATE_FAILED: llm error response (code STREAM_ERROR): "OpenAI API error: 401 Unauthorized"`. **A tool allowlist naming a tool the server lacks still gives `Ready=True` on alpha16**, so only the smoke prompt can catch it, and only if the model tries the tool.
- Locally, the binary run as `agent-smoke` (its own token) against demo-hello read the Agent as Ready, opened a Session and sent the prompt. The worker pool was full, so it reported `no answer within 2m0s` and exited 1. That run found that Session delete must retry FailedPrecondition (fixed, image rebuilt).
- Argo mechanics, with throwaway Applications in project `agents` (`t07-demo-smoke-ok`, `t07-demo-smoke-nokey`, branch `test/ticket07-smoke`, all deleted afterwards):
  - the `smokeCheck.revision=$ARGOCD_APP_REVISION` Helm parameter rendered;
  - the PostSync Job (private image, so ImagePullBackOff) hit its deadline and became `Failed`, and the sync operation failed;
  - Argo then ran the SyncFail Job;
  - the missing-key app went `Degraded` (ExternalSecret) and its SyncFail Job ran.
  - Wedge found: on the overloaded worker-1, a SyncFail pod stayed `Terminating` for 60 min. The Job sat at `FailureTarget` (Kubernetes 1.36 waits for pods to end before `Failed`), so the operation waited too. `kubectl delete pod --force` released it, and the operation completed and retried. The recovery is documented. The deadline bounds a healthy node, not a stuck kubelet.
- Health check decision: no Lua check for `Agent` (reasoning in the runbook). Argo excludes hooks from app health, so a smoke failure shows as sync `Failed`, not `Degraded`. `Degraded` comes from the ExternalSecret (missing key).

## Known gaps / human steps

- **Not verified live: the answer round-trip and the PR comment.** They wait on:
  1. the kagent Substrate worker being restarted (pool full: `no worker has room for the actor`; worker-1 probes were timing out);
  2. a working default model key (`kagent-openai` returns 401);
  3. making GHCR package `agent-smoke` public (github.com/users/rkandru/packages/container/agent-smoke/settings);
  4. storing the GitHub credential with `scripts/agent-smoke-github-credential.sh`.
- **Blocked by the permission check, needs the user:** add to talos-homelab `apps/agents-applicationset.yaml`, under `template.spec.source.helm`:
  `parameters: [{name: smokeCheck.revision, value: $ARGOCD_APP_REVISION}]`.
  `agent-demo-hello` (hand-applied) lacks it too; editing an existing Application is user-gated. Without it the PR can't be found, so nothing is commented.
- Acceptance 1 (healthy comment) and 2 (failure comment) are unchecked until those steps are done. The failure path's cause text and the Degraded ExternalSecret are verified; the comment is not.
- A bad tool allowlist is not visible in Agent status on alpha16 (see Evidence).
- The PostSync and SyncFail hooks both run after a PostSync failure (Argo semantics). The SyncFail run skips its comment when the PostSync result is already there.
- The synced revision may be a later merge than the PR that changed the agent (two PRs merged before Argo polled). The check then does not comment, because that PR didn't touch the agent's folder.
