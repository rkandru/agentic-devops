// Package postgres is the Dispatcher's Store on its own Postgres database.
package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rkandru/agentic-devops/src/factory-dispatcher/dispatcher"
)

// uniqueViolation is Postgres's error code for a unique index conflict.
const uniqueViolation = "23505"

const schema = `
CREATE TABLE IF NOT EXISTS runs (
	id            text PRIMARY KEY,
	repo          text NOT NULL,
	ticket_number integer NOT NULL,
	token         text NOT NULL,
	base_commit   text NOT NULL,
	session_id    text NOT NULL DEFAULT '',
	state         text NOT NULL,
	created_at    timestamptz NOT NULL DEFAULT now()
);
-- At most one unfinished Run per Ticket, across sweeps and restarts.
CREATE UNIQUE INDEX IF NOT EXISTS runs_one_active_per_ticket
	ON runs (repo, ticket_number) WHERE state IN ('claimed', 'implementing');
`

// Store implements dispatcher.Store.
type Store struct{ pool *pgxpool.Pool }

// Open applies the schema and returns a Store on pool.
func Open(ctx context.Context, pool *pgxpool.Pool) (*Store, error) {
	if _, err := pool.Exec(ctx, schema); err != nil {
		return nil, fmt.Errorf("apply schema: %w", err)
	}
	return &Store{pool: pool}, nil
}

// CreateRun implements dispatcher.Store.
func (s *Store) CreateRun(ctx context.Context, r dispatcher.Run) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO runs (id, repo, ticket_number, token, base_commit, state)
		 VALUES ($1, $2, $3, $4, $5, $6)`,
		r.ID, r.Repo, r.TicketNumber, r.Token, r.BaseCommit, string(dispatcher.RunClaimed))
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == uniqueViolation {
		return dispatcher.ErrActiveRun
	}
	return err
}

// SetImplementing implements dispatcher.Store.
func (s *Store) SetImplementing(ctx context.Context, runID, sessionID string) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE runs SET state = $2, session_id = $3 WHERE id = $1`,
		runID, string(dispatcher.RunImplementing), sessionID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("no run %s", runID)
	}
	return nil
}
