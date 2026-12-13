# 08: Backstage front door: New, Edit, Decommission and agent catalog entities

**What to build:** On the hardened Backstage from ticket 11:
- **Templates:** *New agent*, *Edit agent* and *Decommission agent*, all calling `github:actions:dispatch` on the Agent PR Workflow with the signed-in user's entity ref as `requester`. Only the actions they need are installed, and there's no `publish:*`.
- **Custom field extensions:** MCP server picker, then a tool multi-picker showing read/write; external service picker; runtime picker; skill picker.
- **Permission rules:** anyone signed in can create. Edit and Decommission are allowed only for the owning team (and DevOps).
- **Catalog entities:** agents are `Component`s of type `ai-agent`, from the generated `catalog-info.yaml` (GitHub discovery). Catalog MCP servers and external services are `Resource`s with `dependsOn` relations.
- **Entity page:** an Edit button opens *Edit agent* with `formData` pre-filled from the current Agent Spec and its blob SHA. The page shows Argo health.

Then repeat the upgrade and these templates on the company's Backstage.

**Blocked by:** 05, 11

**Status:** not started

- [ ] A developer logs in, creates a read-only agent through the form, and it reaches the kagent UI without DevOps involvement
- [ ] The Edit button opens a form pre-filled with the live Agent Spec, and saving opens a PR with only the changed fields
- [ ] Two overlapping edits: the second is refused as stale
- [ ] A member of another team sees no Edit or Decommission action, and a crafted request is refused by Backstage, then again by the workflow and CODEOWNERS
- [ ] Decommission opens a deletion PR that auto-merges and removes the agent
- [ ] The agent's page shows owner, tools (read/write), skills, runtime and Argo health
- [ ] Verified on the deployed version: `formData` pre-fill works for the Edit template. If it doesn't, a small custom page loads the Agent Spec into the template instead
