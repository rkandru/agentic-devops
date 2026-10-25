package dispatcher

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// maxLogTailBytes bounds the log tail of each failing check sent to the Coder.
const maxLogTailBytes = 4 << 10

// reconcileAwaitingCI moves a Run whose Coder reported done on to its next
// state: stopped by the operator, ready for review, a CI Round, or a Hand-off.
// Pending checks leave it for the next sweep.
func (d *Dispatcher) reconcileAwaitingCI(ctx context.Context, run Run) error {
	stopped, err := d.operatorStopped(ctx, run)
	if err != nil {
		return fmt.Errorf("read ticket: %w", err)
	}
	if stopped {
		return d.cancelByOperator(ctx, run)
	}
	contract, err := d.LoadContract(ctx, run.Repo)
	if err != nil {
		return fmt.Errorf("read the Factory Contract: %w", err)
	}
	sub, err := d.store.Submission(ctx, run.ID, run.SubmissionID)
	if err != nil {
		return err
	}
	results, err := d.forge.CheckRuns(ctx, run.Repo, sub.Head, contract.RequiredChecks)
	if err != nil {
		return fmt.Errorf("read checks: %w", err)
	}
	var failing []CheckResult
	var pending []string
	for _, r := range results {
		switch r.State {
		case CheckFailed:
			r.LogTail = trimLogTail(r.LogTail)
			failing = append(failing, r)
		case CheckPassed:
		default:
			pending = append(pending, r.Name)
		}
	}
	switch {
	case len(failing) > 0:
		return d.ciFailed(ctx, run, failing)
	case len(pending) > 0:
		if d.overCIWait(run) {
			return d.handOffError(ctx, run, fmt.Sprintf("Required checks did not report within %s: %s. Check the names in %s and that CI ran on the pull request.",
				describeDuration(d.cfg.Limits.CIWait), strings.Join(pending, ", "), ContractPath))
		}
		return nil
	}
	return d.ciPassed(ctx, run, results)
}

// overCIWait reports whether the Run has waited for its required checks longer
// than the CI wait limit. A zero limit, or a Run with no recorded start, never does.
func (d *Dispatcher) overCIWait(run Run) bool {
	limit := d.cfg.Limits.CIWait
	return limit > 0 && !run.AwaitingCISince.IsZero() && d.clock.Now().Sub(run.AwaitingCISince) > limit
}

// ciPassed marks the pull request ready for review and ends the Run.
func (d *Dispatcher) ciPassed(ctx context.Context, run Run, results []CheckResult) error {
	if err := d.storeCIEvidence(ctx, run, results); err != nil {
		return err
	}
	ticket, err := d.forge.GetTicket(ctx, run.Repo, run.TicketNumber)
	if err != nil {
		return err
	}
	if _, err := d.forge.UpsertPullRequest(ctx, PullRequest{
		Repo: run.Repo, Head: agentBranch(run), Title: ticket.Title, Body: pullRequestBody(run, run.Summary), Draft: false,
	}); err != nil {
		return err
	}
	return d.finish(ctx, run, RunSucceeded, runResult{Status: "done", Summary: run.Summary, SubmissionID: run.SubmissionID})
}

// ciFailed sends the failing checks to the Coder as a CI Round, or hands the
// Ticket to a human once the CI Rounds are used up.
func (d *Dispatcher) ciFailed(ctx context.Context, run Run, failing []CheckResult) error {
	if err := d.storeCIEvidence(ctx, run, failing); err != nil {
		return err
	}
	limit := d.cfg.Limits.CIRounds
	if run.CIRounds >= limit {
		var names []string
		for _, f := range failing {
			names = append(names, f.Name)
		}
		why := fmt.Sprintf("Required checks are still failing after %d CI Rounds: %s.", limit, strings.Join(names, ", "))
		return d.handOffError(ctx, run, why)
	}
	// The Run is back on a Turn before the Turn is sent: the Coder's tool
	// calls during it need an active Run.
	if err := d.store.StartCIRound(ctx, run.ID, d.clock.Now()); err != nil {
		return err
	}
	if err := d.runtime.SendTurn(ctx, run.SessionID, ciRoundTurn(run, run.CIRounds+1, limit, failing)); err != nil {
		return d.handOffError(ctx, run, fmt.Sprintf("The CI Round Turn could not be sent: %v", err))
	}
	return nil
}

// storeCIEvidence keeps what CI said after the Coder's latest Turn.
func (d *Dispatcher) storeCIEvidence(ctx context.Context, run Run, results []CheckResult) error {
	data, err := json.Marshal(results)
	if err != nil {
		return err
	}
	return d.artifacts.Put(ctx, fmt.Sprintf("%sci/after-round-%d.json", runPrefix(run), run.CIRounds), data)
}

// trimLogTail keeps the end of a log, where the failure is, within
// maxLogTailBytes and starting on a line.
func trimLogTail(log string) string {
	if len(log) <= maxLogTailBytes {
		return log
	}
	tail := log[len(log)-maxLogTailBytes:]
	if i := strings.IndexByte(tail, '\n'); i >= 0 {
		tail = tail[i+1:]
	}
	for len(tail) > 0 && !utf8.RuneStart(tail[0]) {
		tail = tail[1:]
	}
	return "[earlier output trimmed]\n" + tail
}
