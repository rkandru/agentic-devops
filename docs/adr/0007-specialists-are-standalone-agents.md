# Specialists are standalone agents consulted by the Dispatcher, not sub-agents of the Coder

kagent 1.x sub-agents cannot carry their own tools, skills or plugins, and must share the parent's model provider. A Grafana, Jenkins or Artifactory Specialist therefore cannot be a sub-agent of the Coder. Specialists run as standalone kagent agents, each with its own prompt and read-only tools. The Dispatcher calls them over A2A, for example to summarise a failed Jenkins build into a CI Round, and in phase 2 humans can call them too.

The Coder gets at most a few narrow, read-only tools directly, through agentgateway's federated MCP endpoint with per-tool CEL authorization. This keeps the Coder's context small while still building a reusable set of Specialists.

## Consequences

- Specialists are deferred to phase 2. In phase 1 the Coder has only the factory toolset.
- In phase 2:
  - Jenkins uses a small custom read-only MCP server rather than the Jenkins MCP plugin, which has low adoption and two past security advisories.
  - Artifactory uses JFrog's official MCP server with a read-only token.
  - Grafana uses the pinned `mcp-grafana` with writes disabled.
