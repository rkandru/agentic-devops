package dispatcher

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"slices"
	"sync"
	"time"
)

// Dispatcher watches the tracker and starts Runs.
type Dispatcher struct {
	cfg       Config
	forge     Forge
	runtime   AgentRuntime
	artifacts ArtifactStore
	store     Store
	clock     Clock
	// sweeping serialises sweeps.
	sweeping sync.Mutex
	// wake carries requests for an early sweep; see Wake.
	wake chan struct{}
}

// New wires a Dispatcher to its ports.
func New(cfg Config, forge Forge, runtime AgentRuntime, artifacts ArtifactStore, store Store, clock Clock) *Dispatcher {
	return &Dispatcher{cfg: cfg, forge: forge, runtime: runtime, artifacts: artifacts, store: store, clock: clock,
		wake: make(chan struct{}, 1)}
}

// Wake asks Serve to sweep now instead of at the next tick, as when a Coder's
// completion callback arrives. Wakes that arrive while one is pending merge.
func (d *Dispatcher) Wake() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// Serve sweeps at the start, which also recovers Runs a restart interrupted, and
// then every SweepInterval until ctx is cancelled. A failed sweep is retried at the next tick
// rather than stopping the loop. It returns ctx's error.
func (d *Dispatcher) Serve(ctx context.Context) error {
	if d.cfg.SweepInterval <= 0 {
		return errors.New("sweep interval must be positive")
	}
	ticks, stop := d.clock.NewTicker(d.cfg.SweepInterval)
	defer stop()
	if err := d.Sweep(ctx); err != nil {
		log.Printf("sweep: %v", err)
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticks:
			if err := d.Sweep(ctx); err != nil {
				log.Printf("sweep: %v", err)
			}
		case <-d.wake:
			if err := d.Sweep(ctx); err != nil {
				log.Printf("sweep: %v", err)
			}
		}
	}
}

// Sweep reconciles the tracker: it hands off Runs whose Turn has ended without
// a Run Result, then claims Tickets from the Frontier, oldest first, while
// there is room under MaxConcurrentRuns. It is safe to repeat, and sweeps
// never overlap within a process, so the cap holds however they are triggered. It assumes one Dispatcher process.
func (d *Dispatcher) Sweep(ctx context.Context) error {
	d.sweeping.Lock()
	defer d.sweeping.Unlock()
	errs := []error{d.reconcileRuns(ctx), d.completeHandOffs(ctx), d.reapSessions(ctx)}
	active, err := d.store.ActiveRuns(ctx)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	room := max(d.cfg.MaxConcurrentRuns, 1) - len(active)
	if room <= 0 {
		return errors.Join(errs...) // nothing could be claimed, so skip listing the Frontier
	}
	frontier, ferrs := d.frontier(ctx)
	errs = append(errs, ferrs...)
	for _, c := range frontier {
		if room <= 0 {
			break
		}
		claimed, err := d.claim(ctx, c.repo, c.ticket)
		if err != nil {
			errs = append(errs, fmt.Errorf("claim %s#%d: %w", c.ticket.Repo, c.ticket.Number, err))
		}
		if claimed {
			room--
		}
	}
	return errors.Join(errs...)
}

type candidate struct {
	repo   RepoConfig
	ticket Ticket
}

// frontier returns the Ready Tickets on opted-in repos whose Blocking Edges
// are all closed, oldest first (by creation time, then number, then repo name).
func (d *Dispatcher) frontier(ctx context.Context) ([]candidate, []error) {
	var out []candidate
	var errs []error
	for _, rc := range d.cfg.Repos {
		tickets, err := d.forge.ListTickets(ctx, rc.Name, LabelReady)
		if err != nil {
			errs = append(errs, fmt.Errorf("list %s: %w", rc.Name, err))
			continue
		}
		for _, t := range tickets {
			if t.Closed {
				continue
			}
			blocked, err := d.blocked(ctx, t)
			if err != nil {
				errs = append(errs, fmt.Errorf("blockers of %s#%d: %w", t.Repo, t.Number, err))
				continue
			}
			if !blocked {
				out = append(out, candidate{rc, t})
			}
		}
	}
	slices.SortFunc(out, func(a, b candidate) int {
		return cmp.Or(a.ticket.CreatedAt.Compare(b.ticket.CreatedAt),
			cmp.Compare(a.ticket.Number, b.ticket.Number), cmp.Compare(a.ticket.Repo, b.ticket.Repo))
	})
	return out, errs
}

// blocked reports whether any of the Ticket's Blocking Edges is still open.
func (d *Dispatcher) blocked(ctx context.Context, t Ticket) (bool, error) {
	for _, n := range t.BlockedBy {
		blocker, err := d.forge.GetTicket(ctx, t.Repo, n)
		if err != nil {
			return false, err
		}
		if !blocker.Closed {
			return true, nil
		}
	}
	return false, nil
}

// claim starts a Run on a Ticket. It reports whether a Run now holds a slot:
// a Ticket the factory refuses, or that another claim got to first, does not.
func (d *Dispatcher) claim(ctx context.Context, rc RepoConfig, t Ticket) (bool, error) {
	if _, err := d.LoadContract(ctx, rc.Name); err != nil {
		return false, d.refuseToClaim(ctx, t, err)
	}
	// A rerun continues on the branch an earlier Run named, from the work it
	// left there; the first Run names the branch.
	branch := branchName(t)
	prev, err := d.store.LatestRun(ctx, t.Repo, t.Number)
	switch {
	case err == nil:
		branch = agentBranch(prev)
	case !errors.Is(err, ErrUnknownRun):
		return false, err
	}
	base, ok, err := d.forge.BranchHead(ctx, rc.Name, branch)
	if err == nil && !ok {
		base, err = d.forge.DefaultBranchHead(ctx, rc.Name)
	}
	if err != nil {
		return false, err
	}
	run := Run{ID: "run-" + randHex(6), Repo: t.Repo, TicketNumber: t.Number, Token: randHex(24), BaseCommit: base, Branch: branch}
	if err := d.store.CreateRun(ctx, run); err != nil {
		if errors.Is(err, ErrActiveRun) {
			return false, nil
		}
		return false, err
	}
	return true, d.startRun(ctx, rc, run)
}

// sessionName is what the Run's Session is called in the runtime's UI: the
// Ticket first, so it can be found from the Ticket or the pull request.
func sessionName(run Run) string { return fmt.Sprintf("%s#%d %s", run.Repo, run.TicketNumber, run.ID) }

func pickupComment(run Run) string { return fmt.Sprintf("Run %s has picked up this Ticket.", run.ID) }

// startRun carries a claimed Run through the steps up to its first Turn:
// relabel the Ticket, say so on it, start the Session. Each step checks the
// tracker first, so it finishes a claim that a crash cut short without
// repeating anything.
func (d *Dispatcher) startRun(ctx context.Context, rc RepoConfig, run Run) error {
	t, err := d.forge.GetTicket(ctx, run.Repo, run.TicketNumber)
	if err != nil {
		return err
	}
	if t.Closed || !(t.HasLabel(LabelReady) || t.HasLabel(LabelRunning)) {
		// The operator took the Ticket back before the Run got going.
		return d.record(ctx, run, RunCancelled, runResult{Status: "cancelled",
			Summary: "The operator removed agent-running or closed the Ticket before the Run's Session started."},
			[]byte("no Session was started\n"))
	}
	if t.HasLabel(LabelReady) {
		if err := d.forge.ReplaceLabel(ctx, t.Repo, t.Number, LabelReady, LabelRunning); err != nil {
			return err
		}
	}
	if !slices.ContainsFunc(t.Comments, func(c Comment) bool { return c.Body == pickupComment(run) }) {
		if err := d.forge.Comment(ctx, t.Repo, t.Number, pickupComment(run)); err != nil {
			return err
		}
	}
	contract, err := d.LoadContract(ctx, rc.Name)
	if err != nil {
		if errors.Is(err, ErrNoContract) || errors.Is(err, ErrInvalidContract) {
			return d.handOffError(ctx, run, fmt.Sprintf("The Factory Contract is not usable: %v", err))
		}
		return err
	}
	sessionID, err := d.runtime.StartSession(ctx, rc.Agent, run.ID, sessionName(run), firstTurn(run, t, d.cfg.Limits, contract))
	if err != nil {
		return d.handOffError(ctx, run, fmt.Sprintf("The Session could not be started: %v", err))
	}
	return d.store.SetImplementing(ctx, run.ID, sessionID, d.clock.Now())
}

// refuseToClaim leaves a Ticket ready-for-agent because its repo has no usable
// Factory Contract, and says why on the Ticket once, however many sweeps see it.
func (d *Dispatcher) refuseToClaim(ctx context.Context, t Ticket, cause error) error {
	if !errors.Is(cause, ErrNoContract) && !errors.Is(cause, ErrInvalidContract) {
		return cause // a Forge failure, not a verdict on the repo; retry next sweep
	}
	msg := fmt.Sprintf("The factory will not work on this Ticket: %v. Fix it on the default branch of %s.", cause, t.Repo)
	log.Printf("%s#%d not claimed: %v", t.Repo, t.Number, cause)
	for _, c := range t.Comments {
		if c.Body == msg {
			return nil
		}
	}
	return d.forge.Comment(ctx, t.Repo, t.Number, msg)
}

// reconcileRuns hands off every active Run whose Turn is over: it can no
// longer report a result, so it ended without one or with an error.
func (d *Dispatcher) reconcileRuns(ctx context.Context) error {
	runs, err := d.store.ActiveRuns(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, run := range runs {
		if run.SessionID == "" {
			// Claimed but never started: the Dispatcher died mid-claim.
			// Sweeps do not overlap, so nothing else is claiming it.
			if err := d.resumeClaim(ctx, run); err != nil {
				errs = append(errs, fmt.Errorf("resume %s: %w", run.ID, err))
			}
			continue
		}
		if run.State == RunAwaitingCI {
			// No Turn is running, so there is no active time to limit.
			if err := d.reconcileAwaitingCI(ctx, run); err != nil {
				errs = append(errs, fmt.Errorf("ci of %s: %w", run.ID, err))
			}
			continue
		}
		// A Ticket that cannot be read does not stop the other checks, and a
		// Session that cannot be read does not stop the operator.
		stopped, err := d.operatorStopped(ctx, run)
		if err != nil {
			errs = append(errs, fmt.Errorf("read ticket of %s: %w", run.ID, err))
		}
		status, err := d.runtime.TurnStatus(ctx, run.SessionID)
		if err != nil && !stopped {
			errs = append(errs, fmt.Errorf("turn status of %s: %w", run.ID, err))
			continue
		}
		switch {
		case stopped:
			err = d.cancelByOperator(ctx, run)
		case status.State == TurnWorking && d.overActiveTime(run):
			err = d.cancelOverLimit(ctx, run)
		case status.State == TurnEnded:
			err = d.handOffError(ctx, run, "Its Turn ended without a valid Run Result.")
		case status.State == TurnFailed:
			err = d.handOffError(ctx, run, fmt.Sprintf("Its Turn ended in an error: %s", status.Error))
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("hand off %s: %w", run.ID, err))
		}
	}
	return errors.Join(errs...)
}

// resumeClaim finishes the claim of a Run that has no Session yet.
func (d *Dispatcher) resumeClaim(ctx context.Context, run Run) error {
	for _, rc := range d.cfg.Repos {
		if rc.Name == run.Repo {
			return d.startRun(ctx, rc, run)
		}
	}
	return d.handOffError(ctx, run, "Its repo is no longer opted in to the factory.")
}

// operatorStopped reports whether the operator has taken the Ticket back, by
// removing agent-running or closing it.
func (d *Dispatcher) operatorStopped(ctx context.Context, run Run) (bool, error) {
	t, err := d.forge.GetTicket(ctx, run.Repo, run.TicketNumber)
	if err != nil {
		return false, err
	}
	return t.Closed || !t.HasLabel(LabelRunning), nil
}

// cancelByOperator cancels the Run's task and ends the Run, keeping its
// artifacts. The Ticket is the operator's again, so nothing is written to it.
func (d *Dispatcher) cancelByOperator(ctx context.Context, run Run) error {
	if err := d.runtime.CancelSession(ctx, run.SessionID); err != nil {
		return fmt.Errorf("cancel: %w", err)
	}
	transcript, err := d.runtime.Transcript(ctx, run.SessionID)
	if err != nil {
		transcript = []byte(fmt.Sprintf("transcript unavailable: %v\n", err)) // a cancelled task may have none
	}
	return d.record(ctx, run, RunCancelled, runResult{Status: "cancelled", Summary: "The operator removed agent-running or closed the Ticket."}, transcript)
}

// overActiveTime reports whether the Run's current Turn has been going longer
// than the active-time Run Limit. A zero limit means no limit.
func (d *Dispatcher) overActiveTime(run Run) bool {
	limit := d.cfg.Limits.ActiveTime
	return limit > 0 && !run.TurnStartedAt.IsZero() && d.clock.Now().Sub(run.TurnStartedAt) > limit
}

// cancelOverLimit cancels a Turn that has run too long and hands the Ticket to
// a human.
func (d *Dispatcher) cancelOverLimit(ctx context.Context, run Run) error {
	if err := d.runtime.CancelSession(ctx, run.SessionID); err != nil {
		return fmt.Errorf("cancel: %w", err)
	}
	return d.handOffError(ctx, run, fmt.Sprintf("Its Turn passed the Run Limit of %s of active time and was cancelled.",
		describeDuration(d.cfg.Limits.ActiveTime)))
}

func describeDuration(d time.Duration) string {
	if d%time.Minute == 0 {
		return fmt.Sprintf("%d minutes", int(d.Minutes()))
	}
	return d.String()
}

// handOffError hands a Run that has no Run Result of its own to a human.
func (d *Dispatcher) handOffError(ctx context.Context, run Run, why string) error {
	return d.handOff(ctx, run, humanHandOff(run, why, runResult{Status: "error", Summary: why}))
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand never fails on supported platforms
	}
	return hex.EncodeToString(b)
}
