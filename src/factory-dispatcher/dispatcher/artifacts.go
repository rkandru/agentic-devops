package dispatcher

import (
	"context"
	"encoding/json"
	"fmt"
)

// runPrefix is where a Run's artifacts live in the ArtifactStore.
func runPrefix(run Run) string {
	return fmt.Sprintf("runs/%s/%d/%s/", run.Repo, run.TicketNumber, run.ID)
}

// runResult is the Run Result as kept in the audit trail.
type runResult struct {
	Status       string   `json:"status"`
	Summary      string   `json:"summary"`
	Questions    []string `json:"questions,omitempty"`
	SubmissionID string   `json:"submission_id,omitempty"`
	// HandOffComment is the comment a Hand-off posts, kept so a crash between
	// ending the Run and posting it can be finished with the very same text.
	HandOffComment string `json:"handoff_comment,omitempty"`
}

// finish writes the Run's artifacts and then moves it to a terminal state, so a
// Run is never finished without its audit trail. A failed write leaves the Run
// active, and finishing again overwrites what was written.
func (d *Dispatcher) finish(ctx context.Context, run Run, state RunState, result runResult) error {
	transcript, err := d.runtime.Transcript(ctx, run.SessionID)
	if err != nil {
		return fmt.Errorf("read the transcript: %w", err)
	}
	return d.record(ctx, run, state, result, transcript)
}

// record writes the Run's artifacts and moves it to a terminal state.
func (d *Dispatcher) record(ctx context.Context, run Run, state RunState, result runResult, transcript []byte) error {
	encoded, err := json.Marshal(result)
	if err != nil {
		return err
	}
	prefix := runPrefix(run)
	for _, a := range []struct {
		name string
		data []byte
	}{{"transcript.txt", transcript}, {"result.json", encoded}} {
		if err := d.artifacts.Put(ctx, prefix+a.name, a.data); err != nil {
			return fmt.Errorf("store %s: %w", a.name, err)
		}
	}
	return d.store.FinishRun(ctx, run.ID, state, d.clock.Now())
}
