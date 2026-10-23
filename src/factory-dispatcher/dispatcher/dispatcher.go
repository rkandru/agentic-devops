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

// Sweep reconciles the tracker: it claims every Ready Ticket on an opted-in
// repo. It is safe to repeat.
func (d *Dispatcher) Sweep(ctx context.Context) error {
	var errs []error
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
	base, err := d.forge.DefaultBranchHead(ctx, rc.Name)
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
	sessionID, err := d.runtime.StartSession(ctx, rc.Agent, firstTurn(run, t, d.cfg.Limits))
	if err != nil {
		return err
	}
	return d.store.SetImplementing(ctx, run.ID, sessionID)
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand never fails on supported platforms
	}
	return hex.EncodeToString(b)
}
