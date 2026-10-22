# A Run is one multi-turn kagent Session, suspended while CI runs

Each Run maps to one kagent Session:
- **Implementation Turn:** the Coder implements the Ticket, makes a Submission and reports a Run Result.
- **While CI runs:** the Session suspends to a Snapshot in S3.
- **CI Round:** if CI fails, the Dispatcher sends the failing evidence as the next Turn into the same Session.

There are at most 3 CI Rounds. The Run Limits count active agent time only. This means no compute is spent idling during CI, and kagent's suspend/resume is used as intended. Noisy CI logs are summarised before they reach the Coder's context.

A `needs-info` answer does not resume the old Session. Re-labelling the Ticket starts a fresh Run that reads the whole comment thread.

## Considered Options

- **One long Turn in which the Coder blocks on a `wait_for_ci` tool:** rejected. It burns sandbox time and couples the Coder to CI latency.
