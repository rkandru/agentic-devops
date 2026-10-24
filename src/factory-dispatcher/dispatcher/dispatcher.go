package dispatcher

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
)

// Dispatcher watches the tracker and starts Runs.
type Dispatcher struct {
	cfg       Config
	forge     Forge
	runtime   AgentRuntime
	artifacts ArtifactStore
	store     Store
	clock     Clock
}

// New wires a Dispatcher to its ports.
func New(cfg Config, forge Forge, runtime AgentRuntime, artifacts ArtifactStore, store Store, clock Clock) *Dispatcher {
	return &Dispatcher{cfg: cfg, forge: forge, runtime: runtime, artifacts: artifacts, store: store, clock: clock}
}

// Serve sweeps every SweepInterval until ctx is cancelled. The first sweep comes
// one interval after the start, and a failed sweep is retried at the next tick
// rather than stopping the loop. It returns ctx's error.
func (d *Dispatcher) Serve(ctx context.Context) error {
	if d.cfg.SweepInterval <= 0 {
		return errors.New("sweep interval must be positive")
	}
	ticks, stop := d.clock.NewTicker(d.cfg.SweepInterval)
	defer stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticks:
			if err := d.Sweep(ctx); err != nil {
				log.Printf("sweep: %v", err)
			}
		}
	}
}

// Sweep reconciles the tracker: it hands off Runs whose Turn has ended without
// a Run Result, then claims every Ready Ticket on an opted-in repo. It is safe
// to repeat.
func (d *Dispatcher) Sweep(ctx context.Context) error {
	errs := []error{d.reconcileRuns(ctx)}
	for _, rc := range d.cfg.Repos {
		tickets, err := d.forge.ListTickets(ctx, rc.Name, LabelReady)
		if err != nil {
			errs = append(errs, fmt.Errorf("list %s: %w", rc.Name, err))
			continue
		}
		for _, t := range tickets {
			if err := d.claim(ctx, rc, t); err != nil {
				errs = append(errs, fmt.Errorf("claim %s#%d: %w", t.Repo, t.Number, err))
			}
		}
	}
	return errors.Join(errs...)
}

func (d *Dispatcher) claim(ctx context.Context, rc RepoConfig, t Ticket) error {
	contract, err := d.LoadContract(ctx, rc.Name)
	if err != nil {
		return d.refuseToClaim(ctx, t, err)
	}
	// A rerun continues from the work an earlier Run left on the agent branch.
	base, ok, err := d.forge.BranchHead(ctx, rc.Name, fmt.Sprintf("agent/%d", t.Number))
	if err == nil && !ok {
		base, err = d.forge.DefaultBranchHead(ctx, rc.Name)
	}
	if err != nil {
		return err
	}
	run := Run{ID: "run-" + randHex(6), Repo: t.Repo, TicketNumber: t.Number, Token: randHex(24), BaseCommit: base}
	if err := d.store.CreateRun(ctx, run); err != nil {
		if errors.Is(err, ErrActiveRun) {
			return nil
		}
		return err
	}
	if err := d.forge.ReplaceLabel(ctx, t.Repo, t.Number, LabelReady, LabelRunning); err != nil {
		return err
	}
	if err := d.forge.Comment(ctx, t.Repo, t.Number, fmt.Sprintf("Run %s has picked up this Ticket.", run.ID)); err != nil {
		return err
	}
	sessionID, err := d.runtime.StartSession(ctx, rc.Agent, firstTurn(run, t, d.cfg.Limits, contract))
	if err != nil {
		return d.handOffError(ctx, run, fmt.Sprintf("The Session could not be started: %v", err))
	}
	return d.store.SetImplementing(ctx, run.ID, sessionID)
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
			continue // still being claimed
		}
		status, err := d.runtime.TurnStatus(ctx, run.SessionID)
		if err != nil {
			errs = append(errs, fmt.Errorf("turn status of %s: %w", run.ID, err))
			continue
		}
		switch status.State {
		case TurnEnded:
			err = d.handOffError(ctx, run, "Its Turn ended without a valid Run Result.")
		case TurnFailed:
			err = d.handOffError(ctx, run, fmt.Sprintf("Its Turn ended in an error: %s", status.Error))
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("hand off %s: %w", run.ID, err))
		}
	}
	return errors.Join(errs...)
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
