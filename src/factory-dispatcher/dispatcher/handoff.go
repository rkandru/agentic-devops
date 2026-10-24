package dispatcher

import (
	"context"
	"fmt"
	"strings"
)

// handOff is the Dispatcher giving a Ticket back to a human (ADR 0004). The
// agent branch and draft pull request are left where they are.
type handOff struct {
	state   RunState
	label   string
	result  runResult
	comment string
}

func needsInfoHandOff(run Run, result runResult) handOff {
	var b strings.Builder
	fmt.Fprintf(&b, "Run %s needs more information before it can continue.\n\n%s\n\n", run.ID, result.Summary)
	for i, q := range result.Questions {
		fmt.Fprintf(&b, "%d. %s\n", i+1, q)
	}
	fmt.Fprintf(&b, "\nAnswer here and re-label this Ticket `%s`: a new Run will continue from branch `%s`.", LabelReady, agentBranch(run))
	return handOff{state: RunNeedsInfo, label: LabelNeedsInfo, result: result, comment: b.String()}
}

// humanHandOff hands the Ticket back to finish by hand. why says why the Run stopped.
func humanHandOff(run Run, why string, result runResult) handOff {
	var b strings.Builder
	fmt.Fprintf(&b, "Run %s has stopped and handed this Ticket back. %s", run.ID, why)
	if s := strings.TrimSpace(result.Summary); s != "" && s != why {
		fmt.Fprintf(&b, "\n\n%s", s)
	}
	fmt.Fprintf(&b, "\n\nAny work so far stays on branch `%s` and its draft pull request.", agentBranch(run))
	return handOff{state: RunHandedOff, label: LabelHuman, result: result, comment: b.String()}
}

func agentBranch(run Run) string { return fmt.Sprintf("agent/%d", run.TicketNumber) }

// handOff stores the Run's artifacts, ends the Run and then relabels the Ticket
// and posts the one comment. Ending the Run first is what makes the comment
// exactly-once; a crash between the two leaves the Ticket labelled
// agent-running for the operator to clear (restart recovery is ticket 09).
func (d *Dispatcher) handOff(ctx context.Context, run Run, h handOff) error {
	transcript, err := d.runtime.Transcript(ctx, run.SessionID)
	if err != nil {
		// The Hand-off matters more than the transcript, and a failing
		// runtime is one reason for handing off.
		transcript = []byte(fmt.Sprintf("transcript unavailable: %v\n", err))
	}
	if err := d.record(ctx, run, h.state, h.result, transcript); err != nil {
		return err
	}
	if err := d.forge.ReplaceLabel(ctx, run.Repo, run.TicketNumber, LabelRunning, h.label); err != nil {
		return err
	}
	return d.forge.Comment(ctx, run.Repo, run.TicketNumber, h.comment)
}
