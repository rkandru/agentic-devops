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
	Repo   string
	Number int
	Title  string
	Body   string
	Labels []string
	// Closed is set on a Ticket the operator has closed.
	Closed bool
	// CreatedAt is when the Ticket was opened; the Frontier is ordered by it.
	CreatedAt time.Time
	Comments  []Comment
	// BlockedBy are the numbers of the Tickets in the same repo that must be
	// closed before this one may start (its Blocking Edges).
	BlockedBy []int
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
	// BranchHead returns the head of branch, and false if it does not exist.
	BranchHead(ctx context.Context, repo, branch string) (head string, ok bool, err error)
	// ReadFile returns the content of path on the repo's default branch, and
	// false if the file does not exist.
	ReadFile(ctx context.Context, repo, path string) (content []byte, ok bool, err error)
	// SubmissionPaths returns every path any commit in a git bundle touches
	// after base: added, modified, deleted, both ends of a rename, and paths a
	// later commit puts back, since every commit is pushed.
	SubmissionPaths(ctx context.Context, repo, base string, bundle []byte) ([]string, error)
	// GetTicket returns one Ticket, open or closed (Closed tells which).
	GetTicket(ctx context.Context, repo string, number int) (Ticket, error)
	// PushSubmission applies the commits in a git bundle (the bundle's HEAD) to
	// branch, creating it or fast-forwarding it, and returns the new branch head.
	PushSubmission(ctx context.Context, repo, branch string, bundle []byte) (head string, err error)
	// UpsertPullRequest opens the pull request for pr.Head, or updates the
	// title, body and draft state of the one that exists. It fills in Number
	// and URL.
	UpsertPullRequest(ctx context.Context, pr PullRequest) (PullRequest, error)
	// CheckRuns returns the state of each named required check on commit, in
	// the order of names. A check that has not reported yet is pending. A
	// failed check carries the tail of its log (the Dispatcher trims it).
	CheckRuns(ctx context.Context, repo, commit string, names []string) ([]CheckResult, error)
}

// CheckState is where a required CI check is on a commit.
type CheckState string

const (
	CheckPending CheckState = "pending"
	CheckPassed  CheckState = "passed"
	CheckFailed  CheckState = "failed"
)

// CheckResult is one required check on a commit.
type CheckResult struct {
	Name    string     `json:"name"`
	State   CheckState `json:"state"`
	LogTail string     `json:"log_tail,omitempty"`
}

// PullRequest is a pull request as the Dispatcher sees it.
type PullRequest struct {
	Repo   string
	Number int
	URL    string
	Head   string
	Title  string
	Body   string
	Draft  bool
}

// AgentRuntime starts and talks to Coders (kagent Sessions in production).
type AgentRuntime interface {
	// StartSession creates a Session on agent, called name in the runtime's UI,
	// and sends it the first Turn. It is idempotent per runID: calling it again
	// for a Run that already has a Session returns that Session and sends
	// nothing, so the Dispatcher can repeat it after a crash that lost the
	// Session id.
	StartSession(ctx context.Context, agent, runID, name, firstTurn string) (sessionID string, err error)
	// TurnStatus reports how a Session's latest Turn is going.
	TurnStatus(ctx context.Context, sessionID string) (TurnStatus, error)
	// SendTurn sends a later Turn into an existing Session.
	SendTurn(ctx context.Context, sessionID, turn string) error
	// CancelSession cancels the task a Session's current Turn is running.
	CancelSession(ctx context.Context, sessionID string) error
	// Transcript returns the conversation of a Session as text.
	Transcript(ctx context.Context, sessionID string) ([]byte, error)
	// DeleteSession removes a Session and what the runtime kept for it. A
	// Session that is already gone is not an error.
	DeleteSession(ctx context.Context, sessionID string) error
}

// TurnState is where a Turn is in its life.
type TurnState string

const (
	// TurnWorking: the Coder is still on the Turn.
	TurnWorking TurnState = "working"
	// TurnEnded: the Coder finished the Turn, with or without a Run Result.
	TurnEnded TurnState = "ended"
	// TurnFailed: the Turn ended in an error.
	TurnFailed TurnState = "failed"
)

// TurnStatus is the state of a Turn and, for a failed one, why.
type TurnStatus struct {
	State TurnState
	Error string
}

// ArtifactStore keeps Run Artifacts. Only the Dispatcher writes to it.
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
	// Branch is the branch the Run's work goes on, named once for the Ticket
	// and reused by later Runs of it.
	Branch    string
	SessionID string
	State     RunState
	// TurnStartedAt is when the Run's current Turn was sent.
	TurnStartedAt time.Time
	// CIRounds is how many CI Rounds the Run has started.
	CIRounds int
	// AwaitingCISince is when the Run last went to awaiting-ci: the start of
	// the wait for its required checks. Zero for a Run that went there before
	// this was recorded, which has no wait limit.
	AwaitingCISince time.Time
	// SubmissionID and Summary are from the Run Result that put the Run in
	// awaiting-ci: the Submission whose head CI is checking, and what to say
	// on the pull request.
	SubmissionID string
	Summary      string
}

// RunState is where a Run is in its life.
type RunState string

const (
	// RunClaimed: the Ticket is relabelled, no Turn has been sent yet.
	RunClaimed RunState = "claimed"
	// RunImplementing: the first Turn has been sent.
	RunImplementing RunState = "implementing"
	// RunAwaitingCI: the Coder reported done and the Session is suspended
	// while the required checks run on the pull request.
	RunAwaitingCI RunState = "awaiting-ci"
	// RunSucceeded: the Coder reported done and the required checks are green. Terminal.
	RunSucceeded RunState = "succeeded"
	// RunNeedsInfo: the Ticket was handed back with questions. Terminal.
	RunNeedsInfo RunState = "needs-info"
	// RunHandedOff: the Ticket was handed back to a human to finish. Terminal.
	RunHandedOff RunState = "handed-off"
	// RunCancelled: the operator removed agent-running or closed the Ticket. Terminal.
	RunCancelled RunState = "cancelled"
)

// Active reports whether a Run in this state still accepts factory tool calls.
func (s RunState) Active() bool { return s == RunClaimed || s == RunImplementing }

// ErrActiveRun is returned by Store.CreateRun when the Ticket already has a
// Run that is not finished.
var ErrActiveRun = errors.New("ticket already has an active run")

// Store keeps Runs in the Dispatcher's own database.
type Store interface {
	// CreateRun records a new Run, or returns ErrActiveRun.
	CreateRun(ctx context.Context, run Run) error
	// SetImplementing records the Session, when its Turn started and, if the Run is still claimed,
	// moves it to implementing. A Run that already finished stays finished.
	SetImplementing(ctx context.Context, runID, sessionID string, turnStartedAt time.Time) error
	// AwaitCI records the Run Result that reported done (its Submission and
	// summary) and moves a claimed or implementing Run to awaiting-ci, since at.
	AwaitCI(ctx context.Context, runID, submissionID, summary string, at time.Time) error
	// StartCIRound moves an awaiting-ci Run back to implementing for a new
	// Turn started at turnStartedAt, and counts the CI Round.
	StartCIRound(ctx context.Context, runID string, turnStartedAt time.Time) error
	// ActiveRuns returns every Run that has not finished.
	ActiveRuns(ctx context.Context) ([]Run, error)
	// LatestRun returns the newest Run of a Ticket, or ErrUnknownRun if it has none.
	LatestRun(ctx context.Context, repo string, ticketNumber int) (Run, error)
	// RunByToken returns the Run a token belongs to, or ErrUnknownRun.
	RunByToken(ctx context.Context, token string) (Run, error)
	// AddSubmission records a Submission of a Run.
	AddSubmission(ctx context.Context, s Submission) error
	// Submission returns a Run's Submission by id, or ErrUnknownSubmission.
	Submission(ctx context.Context, runID, id string) (Submission, error)
	// FinishRun moves a Run to a terminal state, finished at the given time.
	FinishRun(ctx context.Context, runID string, state RunState, at time.Time) error
	// RunsToReap returns finished Runs, oldest first, that finished before
	// the cutoff and whose Session has not been deleted.
	RunsToReap(ctx context.Context, finishedBefore time.Time) ([]Run, error)
	// MarkSessionDeleted records that a Run's Session has been deleted.
	MarkSessionDeleted(ctx context.Context, runID string) error
}

// Submission is the commits a Coder handed over, once pushed.
type Submission struct {
	ID             string
	RunID          string
	Head           string
	PullRequestURL string
}

// Errors returned by Store lookups.
var (
	ErrUnknownRun        = errors.New("unknown run")
	ErrUnknownSubmission = errors.New("unknown submission")
)
