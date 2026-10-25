// Package postgres is the Dispatcher's Store on its own Postgres database.
package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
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
ALTER TABLE runs ADD COLUMN IF NOT EXISTS turn_started_at timestamptz;
ALTER TABLE runs ADD COLUMN IF NOT EXISTS ci_rounds integer NOT NULL DEFAULT 0;
ALTER TABLE runs ADD COLUMN IF NOT EXISTS submission_id text NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN IF NOT EXISTS summary text NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN IF NOT EXISTS branch text NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN IF NOT EXISTS finished_at timestamptz;
ALTER TABLE runs ADD COLUMN IF NOT EXISTS session_deleted_at timestamptz;
ALTER TABLE runs ADD COLUMN IF NOT EXISTS awaiting_ci_since timestamptz;
CREATE UNIQUE INDEX IF NOT EXISTS runs_token ON runs (token);
CREATE TABLE IF NOT EXISTS submissions (
	id               text PRIMARY KEY,
	run_id           text NOT NULL REFERENCES runs (id),
	head             text NOT NULL,
	pull_request_url text NOT NULL,
	created_at       timestamptz NOT NULL DEFAULT now()
);
-- At most one unfinished Run per Ticket, across sweeps and restarts.
DROP INDEX IF EXISTS runs_one_active_per_ticket;
CREATE UNIQUE INDEX IF NOT EXISTS runs_one_unfinished_per_ticket
	ON runs (repo, ticket_number) WHERE state IN ('claimed', 'implementing', 'awaiting-ci');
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
		`INSERT INTO runs (id, repo, ticket_number, token, base_commit, branch, state)
		 VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		r.ID, r.Repo, r.TicketNumber, r.Token, r.BaseCommit, r.Branch, string(dispatcher.RunClaimed))
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == uniqueViolation {
		return dispatcher.ErrActiveRun
	}
	return err
}

// SetImplementing implements dispatcher.Store.
func (s *Store) SetImplementing(ctx context.Context, runID, sessionID string, turnStartedAt time.Time) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE runs SET session_id = $3, turn_started_at = $5,
		   state = CASE WHEN state = $4 THEN $2 ELSE state END
		 WHERE id = $1`,
		runID, string(dispatcher.RunImplementing), sessionID, string(dispatcher.RunClaimed), turnStartedAt)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("no run %s", runID)
	}
	return nil
}

const runColumns = `id, repo, ticket_number, token, base_commit, session_id, state, turn_started_at, ci_rounds, submission_id, summary, branch, awaiting_ci_since`

func scanRun(row pgx.Row) (dispatcher.Run, error) {
	var r dispatcher.Run
	var state string
	var startedAt, awaitingSince *time.Time
	if err := row.Scan(&r.ID, &r.Repo, &r.TicketNumber, &r.Token, &r.BaseCommit, &r.SessionID, &state, &startedAt,
		&r.CIRounds, &r.SubmissionID, &r.Summary, &r.Branch, &awaitingSince); err != nil {
		return dispatcher.Run{}, err
	}
	r.State = dispatcher.RunState(state)
	if startedAt != nil {
		r.TurnStartedAt = *startedAt
	}
	if awaitingSince != nil {
		r.AwaitingCISince = *awaitingSince
	}
	return r, nil
}

// AwaitCI implements dispatcher.Store.
func (s *Store) AwaitCI(ctx context.Context, runID, submissionID, summary string, at time.Time) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE runs SET state = $2, submission_id = $3, summary = $4, awaiting_ci_since = $5
		 WHERE id = $1 AND state IN ('claimed', 'implementing')`,
		runID, string(dispatcher.RunAwaitingCI), submissionID, summary, at)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("run %s is unknown or not on a Turn", runID)
	}
	return nil
}

// StartCIRound implements dispatcher.Store.
func (s *Store) StartCIRound(ctx context.Context, runID string, turnStartedAt time.Time) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE runs SET state = $2, ci_rounds = ci_rounds + 1, turn_started_at = $3
		 WHERE id = $1 AND state = $4`,
		runID, string(dispatcher.RunImplementing), turnStartedAt, string(dispatcher.RunAwaitingCI))
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("run %s is unknown or not awaiting CI", runID)
	}
	return nil
}

// ActiveRuns implements dispatcher.Store.
func (s *Store) ActiveRuns(ctx context.Context) ([]dispatcher.Run, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+runColumns+` FROM runs
		 WHERE state IN ('claimed', 'implementing', 'awaiting-ci') ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var runs []dispatcher.Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		runs = append(runs, r)
	}
	return runs, rows.Err()
}

// LatestRun implements dispatcher.Store.
func (s *Store) LatestRun(ctx context.Context, repo string, ticketNumber int) (dispatcher.Run, error) {
	r, err := scanRun(s.pool.QueryRow(ctx,
		`SELECT `+runColumns+` FROM runs WHERE repo = $1 AND ticket_number = $2 ORDER BY created_at DESC, id DESC LIMIT 1`,
		repo, ticketNumber))
	if errors.Is(err, pgx.ErrNoRows) {
		return dispatcher.Run{}, dispatcher.ErrUnknownRun
	}
	return r, err
}

// RunByToken implements dispatcher.Store.
func (s *Store) RunByToken(ctx context.Context, token string) (dispatcher.Run, error) {
	r, err := scanRun(s.pool.QueryRow(ctx, `SELECT `+runColumns+` FROM runs WHERE token = $1`, token))
	if errors.Is(err, pgx.ErrNoRows) {
		return dispatcher.Run{}, dispatcher.ErrUnknownRun
	}
	return r, err
}

// AddSubmission implements dispatcher.Store.
func (s *Store) AddSubmission(ctx context.Context, sub dispatcher.Submission) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO submissions (id, run_id, head, pull_request_url) VALUES ($1, $2, $3, $4)`,
		sub.ID, sub.RunID, sub.Head, sub.PullRequestURL)
	return err
}

// Submission implements dispatcher.Store.
func (s *Store) Submission(ctx context.Context, runID, id string) (dispatcher.Submission, error) {
	var sub dispatcher.Submission
	err := s.pool.QueryRow(ctx,
		`SELECT id, run_id, head, pull_request_url FROM submissions WHERE run_id = $1 AND id = $2`,
		runID, id).Scan(&sub.ID, &sub.RunID, &sub.Head, &sub.PullRequestURL)
	if errors.Is(err, pgx.ErrNoRows) {
		return dispatcher.Submission{}, dispatcher.ErrUnknownSubmission
	}
	return sub, err
}

// FinishRun implements dispatcher.Store.
func (s *Store) FinishRun(ctx context.Context, runID string, state dispatcher.RunState, at time.Time) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE runs SET state = $2, finished_at = $3 WHERE id = $1 AND state IN ('claimed', 'implementing', 'awaiting-ci')`,
		runID, string(state), at)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("run %s is unknown or already finished", runID)
	}
	return nil
}

// RunsToReap implements dispatcher.Store. A Run finished before finished_at
// was recorded counts as finished when it was created.
func (s *Store) RunsToReap(ctx context.Context, finishedBefore time.Time) ([]dispatcher.Run, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+runColumns+` FROM runs
		 WHERE state NOT IN ('claimed', 'implementing', 'awaiting-ci')
		   AND session_id <> '' AND session_deleted_at IS NULL
		   AND COALESCE(finished_at, created_at) < $1
		 ORDER BY COALESCE(finished_at, created_at)`, finishedBefore)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var runs []dispatcher.Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		runs = append(runs, r)
	}
	return runs, rows.Err()
}

// MarkSessionDeleted implements dispatcher.Store.
func (s *Store) MarkSessionDeleted(ctx context.Context, runID string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE runs SET session_deleted_at = now() WHERE id = $1`, runID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("no run %s", runID)
	}
	return nil
}
