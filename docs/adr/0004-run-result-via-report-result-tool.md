# A Run Result is reported through a schema-validated factory tool, not the agent's final message

kagent's `outputSchema` (forced structured output) is rejected by the codex and claude harnesses, so a Coder's final message is free text. The Dispatcher needs a machine-readable outcome to decide between opening a pull request, a `needs-info` Hand-off and a `ready-for-human` Hand-off. The Dispatcher therefore serves a factory MCP toolset to the Coder:
- `submit_changes` hands over the Submission.
- `report_result` records the Run Result. Its input schema is the contract: status is done, needs_info or blocked, alongside a summary, questions and a submission reference.

Invalid input is rejected so the Coder retries. A Turn that ends without a valid `report_result` marks the Run failed and hands the Ticket off to `ready-for-human`.

## Considered Options

- **Scrape a JSON block from the final message:** fragile.
- **A result file in the sandbox:** the Dispatcher can't read an Actor's volume directly.
- **Infer the outcome from side effects:** ambiguous for partial work.
