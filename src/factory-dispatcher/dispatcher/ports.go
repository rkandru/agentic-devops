// Package dispatcher is the Agent Factory's Dispatcher: it sweeps the tracker,
// claims Ready Tickets and starts Runs (ADR 0006). It reaches the outside
// world only through the ports in this file.
package dispatcher

import (
	"context"
	"errors"
	"time"
)

// Comment is one comment on a Ticket.
type Comment struct {
	Author string
	Body   string
}

// Ticket is a tracker issue as the Dispatcher sees it.
type Ticket struct {
	Repo     string
	Number   int
	Title    string
	Body     string
	Labels   []string
	Comments []Comment
}

// HasLabel reports whether the Ticket carries the label.
func (t Ticket) HasLabel(label string) bool {
	for _, l := range t.Labels {
		if l == label {
			return true
		}
	}
	return false
}

// Forge is the code host and tracker. The Dispatcher is the only writer.
type Forge interface {
	// ListTickets returns the open Tickets of repo that carry label, with
	// their comment threads.
	ListTickets(ctx context.Context, repo, label string) ([]Ticket, error)
	// ReplaceLabel removes one label from a Ticket and adds another.
	ReplaceLabel(ctx context.Context, repo string, number int, remove, add string) error
	// Comment posts a comment on a Ticket.
	Comment(ctx context.Context, repo string, number int, body string) error
	// DefaultBranchHead returns the commit a new Run starts from.
	DefaultBranchHead(ctx context.Context, repo string) (string, error)
}

// AgentRuntime starts and talks to Coders (kagent Sessions in production).
type AgentRuntime interface {
	// StartSession creates a Session on agent and sends it the first Turn.
	StartSession(ctx context.Context, agent, firstTurn string) (sessionID string, err error)
}

// ArtifactStore keeps Run Artifacts. Nothing writes to it yet; later tickets do.
type ArtifactStore interface {
	Put(ctx context.Context, key string, data []byte) error
	Get(ctx context.Context, key string) ([]byte, error)
}

// Clock lets tests control time.
type Clock interface {
	Now() time.Time
	// NewTicker returns a channel that fires every d, and a stop function.
	NewTicker(d time.Duration) (<-chan time.Time, func())
}

// Run is one attempt at one Ticket.
type Run struct {
	ID           string
	Repo         string
	TicketNumber int
	Token        string
	BaseCommit   string
	SessionID    string
	State        RunState
}

// RunState is where a Run is in its life.
type RunState string

const (
	// RunClaimed: the Ticket is relabelled, no Turn has been sent yet.
	RunClaimed RunState = "claimed"
	// RunImplementing: the first Turn has been sent.
	RunImplementing RunState = "implementing"
)

// ErrActiveRun is returned by Store.CreateRun when the Ticket already has a
// Run that is not finished.
var ErrActiveRun = errors.New("ticket already has an active run")

// Store keeps Runs in the Dispatcher's own database.
type Store interface {
	// CreateRun records a new Run, or returns ErrActiveRun.
	CreateRun(ctx context.Context, run Run) error
	// SetImplementing records the Session and moves the Run to implementing.
	SetImplementing(ctx context.Context, runID, sessionID string) error
}
