package dispatcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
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
// exactly-once; a crash between the two is finished by the next sweep
// (completeHandOffs).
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
	return d.completeHandOff(ctx, run, h)
}

// completeHandOff relabels the Ticket and posts the Hand-off comment, skipping
// whichever the tracker already shows.
func (d *Dispatcher) completeHandOff(ctx context.Context, run Run, h handOff) error {
	t, err := d.forge.GetTicket(ctx, run.Repo, run.TicketNumber)
	if err != nil {
		return err
	}
	if t.HasLabel(LabelRunning) {
		if err := d.forge.ReplaceLabel(ctx, run.Repo, run.TicketNumber, LabelRunning, h.label); err != nil {
			return err
		}
	}
	if slices.ContainsFunc(t.Comments, func(c Comment) bool { return c.Body == h.comment }) {
		return nil
	}
	return d.forge.Comment(ctx, run.Repo, run.TicketNumber, h.comment)
}

// completeHandOffs finishes Hand-offs that a crash cut short: a Ticket whose
// latest Run ended in a Hand-off but that is still labelled agent-running (no
// relabel yet) or lacks the Hand-off comment (no comment yet).
func (d *Dispatcher) completeHandOffs(ctx context.Context) error {
	var errs []error
	for _, rc := range d.cfg.Repos {
		var tickets []Ticket
		for _, label := range []string{LabelRunning, LabelNeedsInfo, LabelHuman} {
			listed, err := d.forge.ListTickets(ctx, rc.Name, label)
			if err != nil {
				errs = append(errs, fmt.Errorf("list %s: %w", rc.Name, err))
				continue
			}
			tickets = append(tickets, listed...)
		}
		for _, t := range tickets {
			run, err := d.store.LatestRun(ctx, t.Repo, t.Number)
			if err != nil {
				if !errors.Is(err, ErrUnknownRun) {
					errs = append(errs, fmt.Errorf("latest run of %s#%d: %w", t.Repo, t.Number, err))
				}
				continue
			}
			if run.State != RunNeedsInfo && run.State != RunHandedOff {
				continue
			}
			h, err := d.storedHandOff(ctx, run)
			if err == nil {
				err = d.completeHandOff(ctx, run, h)
			}
			if err != nil {
				errs = append(errs, fmt.Errorf("finish the Hand-off of %s: %w", run.ID, err))
			}
		}
	}
	return errors.Join(errs...)
}

// storedHandOff rebuilds a finished Run's Hand-off from its Run Result.
func (d *Dispatcher) storedHandOff(ctx context.Context, run Run) (handOff, error) {
	data, err := d.artifacts.Get(ctx, runPrefix(run)+"result.json")
	if err != nil {
		return handOff{}, err
	}
	var result runResult
	if err := json.Unmarshal(data, &result); err != nil {
		return handOff{}, err
	}
	switch {
	case run.State == RunNeedsInfo:
		return needsInfoHandOff(run, result), nil
	case result.Status == "blocked":
		return humanHandOff(run, "The Coder reported it is blocked.", result), nil
	}
	return humanHandOff(run, result.Summary, result), nil
}
