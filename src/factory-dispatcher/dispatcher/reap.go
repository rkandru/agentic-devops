package dispatcher

import (
	"context"
	"errors"
	"fmt"
)

// reapSessions deletes the Sessions of Runs that finished longer ago than the
// retention. A Session the runtime will not delete yet is tried again at the
// next sweep, and never holds up the rest.
func (d *Dispatcher) reapSessions(ctx context.Context) error {
	if d.cfg.SessionRetention <= 0 {
		return nil
	}
	runs, err := d.store.RunsToReap(ctx, d.clock.Now().Add(-d.cfg.SessionRetention))
	if err != nil {
		return fmt.Errorf("find sessions to delete: %w", err)
	}
	var errs []error
	for _, run := range runs {
		if err := d.runtime.DeleteSession(ctx, run.SessionID); err != nil {
			errs = append(errs, fmt.Errorf("delete session of %s: %w", run.ID, err))
			continue
		}
		if err := d.store.MarkSessionDeleted(ctx, run.ID); err != nil {
			errs = append(errs, fmt.Errorf("record deleted session of %s: %w", run.ID, err))
		}
	}
	return errors.Join(errs...)
}
