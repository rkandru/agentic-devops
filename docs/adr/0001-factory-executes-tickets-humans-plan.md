# The Agent Factory only executes Tickets; planning stays with a human

Requirements, grilling, specs and Ticket breakdown (`/grilling`, `/to-spec`, `/to-tickets`) happen locally with a human in the loop. The factory only picks up Ready Tickets from GitHub Issues and drives each one to a pull request that a human merges. Planning is where human judgement matters most, and keeping it out of the factory keeps v1 small. "Done" means a bot-authored pull request with green required checks. There is no auto-merge, and responding to review comments is deferred to v2.

## Considered Options

- The factory also runs the planning stages remotely: rejected for v1.
- Auto-merge when checks are green: rejected until the Pilot Repo metrics justify trust.
