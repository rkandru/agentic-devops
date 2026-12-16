# 08: Backstage front door: New, Edit, Decommission and agent catalog entities

**What to build:** On the hardened Backstage from ticket 11:
- **Templates:** *New agent*, *Edit agent* and *Decommission agent*, all calling `github:actions:dispatch` on the Agent PR Workflow with the signed-in user's entity ref as `requester`. Only the actions they need are installed, and there's no `publish:*`.
- **Custom field extensions:** MCP server picker, then a tool multi-picker showing read/write; external service picker; runtime picker; skill picker.
- **Permission rules:** anyone signed in can create. Edit and Decommission are allowed only for the owning team (and DevOps).
- **Catalog entities:** agents are `Component`s of type `ai-agent`, from the generated `catalog-info.yaml` (GitHub discovery). Catalog MCP servers and external services are `Resource`s with `dependsOn` relations.
- **Entity page:** an Edit button opens *Edit agent* with `formData` pre-filled from the current Agent Spec and its blob SHA. The page shows Argo health.

Then repeat the upgrade and these templates on the company's Backstage.

**Blocked by:** 05, 11

**Status:** built; verified locally (Backstage 1.57, the image's version). Live use waits on the human steps below

- [ ] A developer logs in, creates a read-only agent through the form, and it reaches the kagent UI without DevOps involvement. *Not end to end: needs the pull token, both GitHub Apps and `AGENT_PR_DISPATCHERS`. Verified up to the workflow: the form's dispatch input (scaffolder dry-run) fed into the real `agent-pr.sh open` (dry run) gives `Create agent demo/reader2` with the expected agent.yaml/catalog-info.yaml.*
- [x] The Edit button opens a form pre-filled with the live Agent Spec, and saving opens a PR with only the changed fields. *Locally, in a browser: pre-filled from the route (spec, prompt, base_sha); removing one tool → `agent-pr.sh open` diff changes only the `allow` line. Unit test: an unchanged form reproduces the spec exactly.*
- [x] Two overlapping edits: the second is refused as stale. *The form carries the blob SHA from the route (= GitHub's `contents` sha, checked); a stale `base_sha` is refused by `agent-pr.sh` ("the agent changed since you opened the form").*
- [x] A member of another team sees no Edit or Decommission action, and a crafted request is refused by Backstage, then again by the workflow and CODEOWNERS. *Browser: no buttons on another team's agent. Real tasks: an update/delete by a non-member fails `NotAllowedError: Unauthorized action: github:actions:dispatch`; a member's passes. Unit tests cover spoofed requester, other workflow/ref/base branch/repo. Workflow and CODEOWNERS: tickets 05 and 03.*
- [ ] Decommission opens a deletion PR that auto-merges and removes the agent. *Dispatch input verified; `agent-pr.sh open` dry run gives `Delete agent demo/reader` deleting the folder. Auto-merge and Argo pruning are not exercised from Backstage yet (no App).*
- [x] The agent's page shows owner, tools (read/write), skills, runtime and Argo health. *Locally: the agent card + the Argo CD overview card on the same page; the Argo card has no data until the Argo CD token is stored.*
- [ ] Verified on the deployed version: `formData` pre-fill works for the Edit template. If it doesn't, a small custom page loads the Agent Spec into the template instead. *Works on 1.57.0 locally (scaffolder-react 3.0.0 reads `?formData=`); not on the homelab pods yet (ImagePullBackOff).*

## Built (2026-12-16)

- **Templates** `backstage/templates/{new,edit,decommission}-agent.yaml`: one step each, `github:actions:dispatch` of `agent-pr.yaml` on `feat/agent-onboarding` (`returnWorkflowRunDetails`), `requester: ${{ user.ref }}`, `base_branch: feat/agent-onboarding`. Pages: Agent / Tools, services and skills / Model and limits / Agent Spec (review of `spec_json`) + dry-run checkbox. Decommission needs a confirmation checkbox. Loaded from the repo through `app-config.github-app.yaml` locations with `allow: [Template]`.
- **Form ↔ schema**: fields carry `schemas/agent-spec.schema.json`'s patterns, lengths, enums; `packages/backend/src/templates.test.ts` checks that, that every spec field is covered, and each template's inputs against the workflow's `workflow_dispatch` inputs and `agentPlatform` config.
- **Catalog** (`modules/catalog/agentCatalog*.ts`): a catalog entity-data parser turns `catalog/mcp|external|runtimes/*.yaml` and `catalog/skills.yaml` into `Resource`s (`mcp-server` with `spec.tools[{name,access}]`, `external-service` with `spec.access`, `agent-runtime` `runtime-<n>`, `agent-skill` `skill-<n>` with versions), owner `group:default/devops`, no credentials. A processor sets ai-agent owners to `group:default/team-<team>`. Agents get `dependsOn` to their MCP servers and external services (verified).
- **Route** `GET /api/agent-onboarding/agents/:team/:agent` (`plugins/agentOnboarding/plugin.ts`): spec, prompt, blob SHA, `canManage`; GitHub App contents read; names checked; dev-only local reader.
- **Permission** (`modules/permission/extensions.ts`, `agentPlatform/config.ts`): conditional `scaffolder.action.execute` (see the runbook).
- **Frontend** (`packages/app/src/modules/agentOnboarding/`): six field extensions, the agent card with Edit/Decommission; `modules/signals`: no-op signal API (every entity page crashed without it, a ticket 11 leftover).
- **Image** `ghcr.io/rkandru/backstage-agents@sha256:c2fefecd4af7f49a4cff8e5dd5e876e3756b01c1a84d3e4ab88d987eb7123d4b (tag `1.57.0-d0f43e0`; Trivy 0 CRITICAL on both platforms, HIGH 50 OS + 24 npm, untriaged as in ticket 11)` in `deploy/backstage/values-homelab.yaml`.
- **Runbook**: `docs/runbooks/backstage.md` *Agent front door*.

## Evidence (local: image's Backstage 1.57, Postgres 18, guest sign-in in a local-only config, Catalog/agents from files)

- Catalog: 9 Resources (grafana-mcp 57 tools, agent-builder, github-api-read read, 3 runtimes, skill diagnosing-bugs v1.0); fixture agent `demo-reader`: owner `group:default/team-demo`, `dependsOn` grafana-mcp and github-api-read.
- Scaffolder dry-run (as DevOps), *Edit agent* rendered input:
  `{"repoUrl":"github.com?repo=agentic-devops&owner=rkandru","workflowId":"agent-pr.yaml","branchOrTagName":"feat/agent-onboarding","returnWorkflowRunDetails":true,"workflowInputs":{"op":"update","team":"demo","agent":"reader","base_sha":"2ad2e6e2…","spec_json":"{\"spec\":{…}}","prompt":"You read dashboards.\n","requester":"user:default/ops","base_branch":"feat/agent-onboarding","dry_run":"false"}}`. Create and delete likewise (delete: op, team, agent, base_sha, requester, base_branch, dry_run). All strings; `spec_json` stays a JSON string. The dry-run found a bug (`user.entityRef` is not in the template context; fixed to `user.ref`).
- Those inputs → `scripts/agent-pr/agent-pr.sh open` (dry run, fixture repo, fake gh): create/update/delete exit 0 with titles `Create|Update|Delete agent demo/…`; stale `base_sha` refused.
- Route against GitHub: `demo/hello` baseSha `142425ad…` = `gh api …/contents/agents/demo/hello/agent.yaml?ref=feat/agent-onboarding` sha; 401 without a token; `..%2F` → 400.
- Real tasks: outsider update/delete of demo/hello → `NotAllowedError: Unauthorized action: github:actions:dispatch`; outsider create and team-demo member update → pass the policy, then `No token available for host: github.com` (no GitHub App locally).
- Browser (as team-demo member): agent card with tools (read chips), external service, skill, budget, Edit/Decommission; Edit opens the form pre-filled (team/agent/base_sha read-only, pickers populated); the review page's spec equals the dry-run input above; another team's agent shows no buttons.
- Unit tests: backend 26 (permission rule via the scaffolder's own rules, Catalog parser on the repo's files, template drift/contract), app 7 (pre-fill round trip, empty-field omission, URL, catalog mapping).

## Known gaps / waits on the user

1. **GHCR pull token** (`scripts/backstage-ghcr-pull.sh`): pods are still ImagePullBackOff, so nothing here is verified on the homelab.
2. **GitHub App `backstage-agents`** (`scripts/backstage-github-app-wizard.sh`): without it there is no GitHub integration, so no templates, Catalog Resources or agents in the deployed catalog, and dispatch fails.
3. **Agent PR Workflow App** (`scripts/agent-pr-writer-app-wizard.sh`) and `AGENT_PR_DISPATCHERS` must include the Backstage App's bot (`<slug>[bot]`), otherwise the workflow refuses Backstage's dispatches.
4. **Argo CD token** (talos-homelab PR #3, `scripts/backstage-argocd-token.sh`): the Argo CD card is empty/error until then.
5. The agent's catalog-info.yaml (ticket 03 generator) still says `owner: group:<team>`; Backstage rewrites it. Changing the generator to `group:default/team-<team>` would remove the rewrite (not my path).
6. On merge to main: replace `feat/agent-onboarding` in the three templates and set `github.branch: main`.
7. The company's Backstage upgrade + these templates: not done here.
8. `returnWorkflowRunDetails` needs GitHub's dispatch API to return run details; if it doesn't, the "Workflow run" link falls back to the workflow's runs page.

