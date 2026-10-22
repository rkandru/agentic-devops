# agentgateway is the single entry point for LLM, MCP and A2A traffic; LiteLLM sits behind it

LiteLLM already exists and remains the authority for provider keys, budgets and spend. The standalone agentgateway is the one entry point that applies policy:
- calls into kagent agents (Cilium → agentgateway → agent)
- federated MCP with per-tool CEL authorization
- LLM traffic, with virtual-key swap and `x-run-id`/`x-ticket` headers so LiteLLM can attribute spend per Ticket

This is separate from the agentgateway that kagent 1.x embeds for sandbox egress: that one controls what leaves a sandbox, while ours controls who may call what. Every hop must pass the OpenAI Responses API through, because Codex speaks only that API.

## Considered Options

- **Let agentgateway replace LiteLLM:** its virtual keys, budgets and routing overlap heavily. Rejected because LiteLLM is already deployed for Holmes and owns spend.

## Consequences

In phase 1 the model path bypasses both gateways (ADR 0009). The seam is the `ModelConfig` `baseUrl`.
