# 09: (v2) Builder agent: onboard an agent by describing it

**What to build:** A platform-owned MCP server over the same logic: `list_catalog`, `get_agent_spec`, `draft_agent_spec`, `validate` (`agentspec validate` plus `tier`), and `open_pr` (the Agent PR Workflow). A platform kagent agent uses it, so a developer can describe an agent in the kagent UI (or Claude Code, or later Slack) and get the same PR a form would produce. This is Vibe's lesson: the platform is tools, and every front door uses them.

**Blocked by:** 05

**Status:** not started

- [ ] "I want an agent that summarises failed Jenkins builds" produces a valid Agent Spec using only Catalog entries, and shows the Risk Tier before opening a PR
- [ ] The builder cannot open a PR any other way than the Agent PR Workflow
- [ ] Editing an existing agent through the builder goes through the same `base_sha` check
- [ ] The builder holds no write credential except the ability to dispatch the workflow
