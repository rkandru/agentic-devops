# Agent Factory phase 1: Ready Tickets become pull requests on the homelab

> Draft spec, not yet published. Publish it to the tracker with the `ready-for-agent` label once `/setup-matt-pocock-skills` has configured it. Vocabulary follows `GLOSSARY.md`; decisions follow ADRs 0001–0011.

## Problem Statement

I already plan work carefully: I grill the idea, write a spec, and break it into Tickets with Blocking Edges. Then I have to sit at the keyboard and implement every Ticket myself, one at a time, even when the Ticket is fully specified and an agent could do it. The agents I have (kagent, Codex, the Matt Pocock skills) only run when I start them by hand on my laptop. Nothing picks up a Ready Ticket on its own and carries it to a reviewable pull request.

I also can't trust an agent with that job casually:
- It runs untrusted code and reads untrusted text, so it must not hold write credentials to my repos.
- It must not rewrite the cluster it runs on.
- It must stop when it is out of its depth instead of burning money.
- It must leave an audit trail I can inspect afterwards.

## Solution

An **Agent Factory** running on my homelab cluster. I label a Ticket `ready-for-agent`, and once its blockers are closed the factory picks it up on its own:
1. A sandboxed **Coder** (Codex in a kagent 1.x Harness, following the Matt Pocock `implement` / `tdd` / `code-review` workflow) implements it.
2. The **Dispatcher** pushes the Coder's work to an `agent/<ticket>` branch and opens a pull request.
3. If CI fails, the Coder gets the failing evidence and fixes it, up to three CI Rounds.
4. I end up with a green pull request authored by a bot, which I review and merge.

If the Ticket is unclear, the factory asks its questions on the Ticket and hands it back with `needs-info`. If a Run hits its Run Limits, the factory hands the Ticket back as `ready-for-human` with a summary of what it got done. Every Run leaves Run Artifacts in S3.

This is phase 1: a local MVP that proves the loop on the `talos-homelab` Pilot Repo. Auth, LiteLLM, webhooks, ESO, GitOps and Specialists come in phase 2 (ADR 0009).

## User Stories

### Picking up work

1. As an operator, I want the factory to pick up any Ticket I label `ready-for-agent` on an opted-in repo, so that I don't have to start agents by hand.
2. As an operator, I want a Ticket with open Blocking Edges to be left alone until every blocker is closed, so that dependent work never starts on a missing foundation.
3. As an operator, I want the factory to pick up a Ticket automatically when its last blocker closes, so that a chain of Tickets flows without me re-labelling anything.
4. As an operator, I want the factory to find Ready Tickets by periodically sweeping the tracker, so that it works on a laptop cluster that GitHub cannot reach.
5. As an operator, I want each Ticket to be picked up by at most one Run at a time, even across sweeps and Dispatcher restarts, so that I never get duplicate branches or pull requests.
6. As an operator, I want a configurable concurrency cap (default 1 on the homelab), so that Runs never exhaust my single worker node.
7. As an operator, I want Ready Tickets beyond the cap to wait in Frontier order, so that the oldest unblocked work goes first.
8. As an operator, I want the factory to ignore repositories without a Factory Contract, so that it can never work on a repo I haven't opted in.
9. As an operator, I want the Ticket to switch from `ready-for-agent` to `agent-running`, with a comment naming the Run, when the factory claims it, so that I can see at a glance what is in flight.

### Doing the work

10. As an operator, I want each Run to execute in a gVisor sandbox with default-deny egress, so that untrusted code in tests or dependencies can't reach anything it shouldn't.
11. As an operator, I want the Coder to receive the Ticket's title, body, comments, repo, base commit and Factory Contract checks in its first Turn, so that it has everything it needs without browsing.
12. As an operator, I want the Coder to clone the repository with read-only credentials injected at egress, so that the credential never exists inside the sandbox.
13. As an operator, I want the Coder to follow the `implement` workflow (TDD where possible, the repo's checks, a self `code-review`, then commit), so that agent work meets the same bar I hold myself to.
14. As an operator, I want the Coder's toolchain to come from the repo's own Harness image, so that its checks run the same way CI does.
15. As an operator, I want the Coder to hand its commits to the Dispatcher as a Submission instead of pushing, so that a prompt-injected Coder can't write to GitHub.
16. As an operator, I want every Turn to end with a schema-validated Run Result, so that the factory decides what happens next from data, not by guessing from prose.
17. As a Coder, I want an invalid Run Result to be rejected with a clear error, so that I can correct it and report again.

### Submissions and pull requests

18. As an operator, I want the Dispatcher to reject any Submission that touches a Protected Path, so that the factory can never rewrite itself, kagent, agentgateway, Cilium or the cluster bootstrap.
19. As a Coder, I want a rejected Submission to tell me which paths were refused, so that I can rework the change or report that I'm blocked.
20. As an operator, I want accepted Submissions applied on top of the Run's base commit and pushed to `agent/<ticket>`, so that every agent branch is predictable.
21. As an operator, I want the first accepted Submission to open a draft pull request that closes the Ticket and is authored by the factory's GitHub App, so that agent work is clearly attributed.
22. As a reviewer, I want the pull request body to contain the Run Result summary, a link to the Ticket and the Run identifier, so that I can review without digging through logs.
23. As a reviewer, I want the pull request marked ready for review only once required checks are green and the Run Result is done, so that my review queue holds only finished work.
24. As an operator, I want later Submissions in the same Run to update the same branch and pull request, so that the CI Rounds history stays in one place.

### CI Rounds

25. As an operator, I want the Dispatcher to watch the required checks on the pull request's head commit, so that "done" means green CI, not just "the agent says so".
26. As an operator, I want the Run's sandbox suspended while CI runs, so that no compute is spent idling.
27. As an operator, I want a failed check to trigger a CI Round that resumes the same Session with the failing check's name and log tail, so that the Coder fixes its own breakage with full context.
28. As an operator, I want at most three CI Rounds per Run, so that a Coder stuck in a fix loop can't run forever.
29. As an operator, I want CI log tails trimmed before they reach the Coder, so that noisy logs don't flood its context.

### Hand-offs and limits

30. As an operator, I want a needs-info Run Result to post the Coder's questions as a Ticket comment and relabel the Ticket `needs-info`, so that I can answer asynchronously.
31. As an operator, I want re-labelling an answered Ticket `ready-for-agent` to start a fresh Run that reads the whole comment thread and continues from the existing agent branch, so that partial work isn't lost.
32. As an operator, I want a blocked Run Result, an exceeded Run Limit, a missing Run Result or a Run that errors to relabel the Ticket `ready-for-human` with a comment summarising what was done and why it stopped, so that I can pick it up immediately.
33. As an operator, I want an active-time limit (default 60 minutes, CI waiting excluded) enforced by cancelling the Run's task, so that a stuck Run can't burn the budget.
34. As an operator, I want the agent branch and draft pull request left in place after a Hand-off, so that I can continue from the agent's work.
35. As an operator, I want removing `agent-running` from a Ticket, or closing it, to cancel its Run, so that I have a manual stop.
36. As an operator, I want a dedicated OpenAI project with a hard spend limit to back up the Run Limits, so that phase 1 has a cost ceiling even without LiteLLM.

### Reliability

37. As an operator, I want a Dispatcher restart to resume tracking in-flight Runs from its own database and kagent's task state, so that restarts never orphan or duplicate Runs.
38. As an operator, I want Run completion detected by a push callback and confirmed by polling task state, so that a lost callback only delays a Run and never strands it.
39. As an operator, I want every tracker label and pull request change made idempotently, so that repeating a sweep after a crash is harmless.

### Audit and observability

40. As an operator, I want each Run's transcript, Submissions, Run Results and CI evidence stored as Run Artifacts in S3 under the Ticket and Run, so that I can audit or replay any Run.
41. As an operator, I want Run Artifacts written by the Dispatcher rather than the Coder, so that a compromised Coder can't tamper with its own audit trail.
42. As an operator, I want Snapshots and Run Artifacts in separate S3 prefixes with different retention (14 days and 180 days), so that disposable state expires while the audit trail stays.
43. As an operator, I want Dispatcher and kagent traces and metrics shipped through Alloy to Grafana Cloud, so that I can watch the factory with the tools I already use.
44. As an operator, I want a factory dashboard showing Runs by state, time from label to pull request, CI Rounds per Run, `needs-info` rate, token spend per Run and merge rate, so that I can judge the Pilot Repo metrics.

### Setup and the Pilot Repo

45. As an operator, I want a rerunnable install script with pinned values for kagent 1.0.0-alpha16 (S3 Snapshots, private push callbacks, telemetry), replacing the kagent 0.9.12 Argo apps, so that the homelab can be rebuilt from scratch.
46. As an operator, I want a secrets script that reads the OpenAI key, S3 keys, GitHub App key and the Coder's read-only GitHub token from my own environment and creates the cluster Secrets, so that secrets never pass through chat or git.
47. As an operator, I want `talos-homelab` to have a required CI gate (yamllint, kubeconform, helm template of the Argo apps, shellcheck), CODEOWNERS, triage labels and a Factory Contract before the factory works on it, so that green CI means something and the host is protected.
48. As an operator, I want a throwaway sandbox repo with a minimal Factory Contract and a rerunnable live smoke test, so that I can prove the whole loop end to end without touching the Pilot Repo.
49. As an operator, I want the Harness image built for both arm64 and amd64 and pinned by digest, so that the same image works on the homelab and the remote cluster.

## Implementation Decisions

### Dispatcher (new Go service, the factory's only stateful component)

- The Dispatcher owns all factory logic and is the only component that writes to GitHub (ADR 0003, 0006). It stores Runs in its own Postgres database on the shared Postgres instance, separate from kagent's.
- It reaches the outside world only through three ports. Each port has one real adapter in phase 1 and a fake for tests:
  - **Forge**:
    - list Ready Tickets with their labels, comments and Blocking Edges
    - set and replace labels, post comments
    - create or update branches from a Submission
    - open, update and mark pull requests ready
    - read required check status and failing log tails for a commit

    Real adapter: a GitHub App installed only on the opted-in repos. Blocking Edges are read from GitHub's native issue dependencies.
  - **AgentRuntime**:
    - start a Run's Session with a first Turn
    - send a later Turn into the same Session
    - read a task's state, artifacts and token usage
    - cancel a task

    Real adapter: kagent A2A through agentgateway, with no auth in phase 1. Completion arrives by push callback (in-cluster, signed JWT checked against kagent's JWKS) and is confirmed by polling task state.
  - **ArtifactStore**: put and get objects for a Run. Real adapter: S3 with static keys restricted to the `factory-local/` prefix. Layout: `runs/<repo>/<ticket>/<run-id>/`.
- **Sweep:** runs every ~60 seconds. It reconciles tracker state, Run state and task state, and is the source of truth. There are no webhooks in phase 1.
- **Configuration:**
  - opted-in repos, concurrency cap (default 1) and sweep interval
  - Run Limits: 60 minutes active, 3 CI Rounds
  - the per-repo kagent Agent to invoke
  - factory-wide default Protected Paths

### Run state machine and labels

| Run state | Ticket label | Entered when | Next |
|---|---|---|---|
| claimed | `agent-running` | the sweep picks a Frontier Ticket under the cap | implementing |
| implementing | `agent-running` | the first Turn is sent | awaiting-ci / handed-off |
| awaiting-ci | `agent-running` | the Run Result is done and a Submission was pushed | succeeded / ci-round / handed-off |
| ci-round | `agent-running` | required checks failed and CI Rounds remain | awaiting-ci / handed-off |
| succeeded | (pull request ready for review) | checks are green and the Run Result is done | terminal |
| handed-off (needs-info) | `needs-info` | the Run Result is needs_info | terminal |
| handed-off (human) | `ready-for-human` | blocked, a limit was hit, the Run Result is missing, an error, or CI Rounds are exhausted | terminal |
| cancelled | (unchanged) | `agent-running` removed or the Ticket closed | terminal |

- Every terminal transition writes Run Artifacts and posts exactly one Ticket comment.
- A Ticket with a non-terminal Run is never claimed again.

### Factory tools (an MCP server inside the Dispatcher, streamable HTTP, bound to the Coder's agent)

- **`submit_changes`**
  - Input: the Run token, the base commit, and the Coder's commits as a git bundle.
  - The Dispatcher validates against Protected Paths (Factory Contract plus factory defaults), applies the commits to `agent/<ticket>`, pushes, and opens a draft pull request the first time or updates the existing one.
  - Returns a submission id and the pull request URL, or a rejection listing the refused paths.
- **`report_result`**
  - Input: the Run token, a status (done, needs_info or blocked), a summary, questions (required when status is needs_info), and a submission id (required when status is done).
  - It is the only completion signal (ADR 0004). A Turn that ends without a valid `report_result` hands off to `ready-for-human`.
- **Run token:** each Run gets an opaque per-Run token, delivered in its Turn messages. The factory tools reject unknown or finished tokens, which is how tool calls are attributed to Runs without per-Run headers.

### Turn messages (per-Run context goes in the message body; kagent prompts are static per agent)

- **First Turn:**
  - the Run token
  - the repo and Ticket number, title, body and full comment thread
  - the base commit (the existing agent branch head on a rerun, else the default branch head)
  - the Factory Contract checks and the Run Limits
- **CI Round Turn:** the failing check names, trimmed log tails, and the CI Round number out of the maximum.

### Coder agent (kagent 1.x resources, one set per opted-in repo)

- **Harness:** type codex.
  - Image: the repo's Harness image, pinned by digest.
  - Snapshots go to S3 under `factory-local/substrate/`.
- **AgentTemplate:**
  - The system prompt is the factory workflow: read the Ticket → set up → `implement` (`tdd` at agreed seams, the Factory Contract checks) → `code-review` → commit → `submit_changes` → `report_result`. For a CI Round: diagnose → fix → resubmit → report.
  - Tools: the factory tools only. No Specialists in phase 1.
- **ModelConfig:** OpenAI directly, in Responses API format, with the key injected at egress (ADR 0009). In phase 2 the `baseUrl` moves to agentgateway → LiteLLM (ADR 0011).
- **EgressPolicy allows only:**
  - github.com, with a read-only fine-grained token (phase 1: the operator's, see the ADR 0003 note) injected into a placeholder Authorization header that git is configured to send
  - the Helm chart repositories the Pilot Repo references
  - GHCR
  - OpenAI
  - the Dispatcher's factory tools endpoint
- The repo is cloned under the Session's durable workspace, the only filesystem that survives suspend.

### Harness image (one per repo, multi-arch, published to GHCR, pinned by digest)

- Built FROM kagent's codex harness image.
- Adds:
  - git
  - the repo's toolchain (for `talos-homelab`: helm, kubeconform, yamllint, shellcheck)
  - a pinned copy of the `implement`, `tdd`, `code-review` and `diagnosing-bugs` skills in Codex skill format
  - the factory `AGENTS.md`
- Built for arm64 and amd64 (ADR 0008).

### Factory Contract (a file in each opted-in repo's default branch)

- Declares:
  - the Harness image reference
  - setup commands
  - check commands the Coder must run
  - the names of the required CI checks
  - extra Protected Paths
- The Dispatcher reads it from the default branch at claim time and refuses repos without one.

### Homelab platform changes

- Remove the kagent 0.9.12 Argo Applications from `talos-homelab`. Add a rerunnable, pinned kagent 1.0.0-alpha16 install with:
  - an S3 object store (static keys)
  - `push.allowPrivateNetworks` and push signing
  - telemetry to Alloy
- A secrets script, run by the operator from their own environment, creates Secrets for:
  - the OpenAI key
  - the S3 keys
  - the GitHub App private key
  - the Coder's read-only GitHub token
- The S3 bucket gets lifecycle rules: `factory-local/substrate/` expires after 14 days, `factory-local/runs/` after 180 days.
- The GitHub App gets Contents and Pull requests write, Issues write, and Checks and Actions read, installed on `talos-homelab` and the sandbox repo only.

### Pilot Repo preparation (`talos-homelab`)

- A required GitHub Actions CI gate on `main`: yamllint, kubeconform, `helm template` of each Argo app, shellcheck.
- CODEOWNERS on the Protected Paths:
  - the factory, kagent, agentgateway and Cilium apps
  - `bootstrap/`
  - `talos/`
- Triage labels.
- A Factory Contract.

## Testing Decisions

- **What makes a good test:** it drives the Dispatcher only through its external surface (Ready Tickets on the Forge, factory tool calls, task state changes on the AgentRuntime, clock advances) and asserts only on externally visible outcomes:
  - labels and comments on the Ticket
  - branch contents and pull request state
  - Run Artifacts in the ArtifactStore
  - cancellations sent to the AgentRuntime

  Tests never assert on internal tables, state names or call order.
- **Seam 1: the Dispatcher, in process (the main seam).** It's wired to:
  - a fake Forge backed by a real on-disk git repository, so Submissions really apply and push
  - a scripted Coder as the fake AgentRuntime, which on each Turn makes real HTTP calls to the factory tools
  - an in-memory ArtifactStore
  - a controllable clock
  - a real Postgres (testcontainers)

  This one seam covers:
  - Frontier and blocker gating, the concurrency cap and de-duplication
  - the label state machine and every Hand-off path
  - Protected Path rejection and Submission application
  - draft → ready pull request transitions
  - CI Rounds and their cap, and active-time accounting that excludes CI waits
  - missing or invalid Run Results
  - cancellation by label removal or Ticket closure
  - restart recovery and idempotent re-sweeps
  - Run Artifact contents
- **Seam 2: a live smoke test on the homelab.** A rerunnable script:
  1. creates a trivial Ticket on the throwaway sandbox repo
  2. waits for a green, ready-for-review pull request from the GitHub App
  3. verifies Run Artifacts and Snapshot objects in S3
  4. cleans up

  It is the acceptance check for the alpha16 risks (ADR 0002): a custom harness image, git header injection, Snapshots to S3, the push callback, and gVisor on arm64 running the toolchain.
- **No separate unit seams** for the state machine or the factory tools. Both are exercised through Seam 1.
- **Prior art:** none. `agentic-devops` has no Go code or tests yet (only the Python Holmes A2A shim), so this spec sets the testing pattern.

## Out of Scope

Everything listed as phase 2 in ADR 0009:
- auth on the path into agents
- LiteLLM and agentgateway on the model path, and per-Ticket dollar budgets
- webhooks
- External Secrets Operator and S3 web identity
- GitOps delivery of the factory
- the remote cluster and the staging-cluster upgrade process
- concurrency above 1

Also out of scope:
- Specialists (Grafana, Jenkins, Artifactory) and the Jenkins CI-provider adapter
- the Claude Harness and the Codex-vs-Claude A/B test
- responding to pull request review comments, and auto-merge
- running the planning stages (`/grilling`, `/to-spec`, `/to-tickets`) in the factory
- trackers other than GitHub Issues
- repos other than `talos-homelab` and the sandbox repo
- humans calling agents directly
- kagent upgrades past alpha16 and the Kubernetes 1.37 upgrade

## Further Notes

- **Decisions this spec relies on:** ADRs 0001–0011 in `agentic-devops`. The glossary in `GLOSSARY.md` is canonical.
- **Drift to fix first:** `talos-homelab` still pins kagent 0.9.12 in Argo with selfHeal on, while alpha16 runs live. kagent 0.x and 1.x can't share a cluster, so a cluster rebuild would currently restore the wrong version.
- **Facts from the 1.x docs that shape the design** (documented for alpha17, unverified on alpha16):
  - codex harnesses reject `outputSchema`
  - sub-agents cannot carry tools
  - only the durable workspace survives suspend
  - an injected credential only replaces a placeholder header the client already sends
  - Kubernetes 1.37+ is listed as a requirement
- **Pilot success criteria** (ADR 0010), over 10–15 real Tickets:
  - at least 50% of pull requests merged without human code changes
  - median cost per merged pull request
  - median time from label to pull request
  - the `needs-info` rate

  Phase 2 starts only once these are met.
- **Licensing rule for anything added:** MIT, Apache, BSD or PostgreSQL licences only. No BSL, BUSL or SSPL.
