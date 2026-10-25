package dispatcher

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// maxToolRequestBytes caps a factory tool request, which carries a base64 git bundle.
const maxToolRequestBytes = 32 << 20

// Tools returns the factory tools as an MCP server over streamable HTTP
// (ADR 0004). The Coder reaches it through the kagent Agent's MCP toolset.
func (d *Dispatcher) Tools() http.Handler {
	server := mcp.NewServer(&mcp.Implementation{Name: "factory", Version: "0.1.0"}, nil)
	mcp.AddTool(server, &mcp.Tool{
		Name: "submit_changes",
		Description: "Hand your commits to the Dispatcher, which pushes them to the Ticket's branch " +
			"and opens or updates the draft pull request. Pass the Run token from your Turn, the base commit " +
			"you started from, and your commits as a base64-encoded git bundle (git bundle create out HEAD ^<base>).",
	}, d.submitChanges)
	mcp.AddTool(server, &mcp.Tool{
		Name: "report_result",
		Description: "End your Turn with a Run Result. status is done (needs submission_id from submit_changes), " +
			"needs_info (needs questions) or blocked. summary says what you did or why you stopped.",
	}, d.reportResult)
	mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxToolRequestBytes)
		mcpHandler.ServeHTTP(w, r)
	})
}

type submitInput struct {
	RunToken   string `json:"run_token" jsonschema:"the Run token from your Turn"`
	BaseCommit string `json:"base_commit" jsonschema:"the base commit your commits are built on"`
	Bundle     string `json:"bundle" jsonschema:"your commits as a base64-encoded git bundle"`
}

type submitOutput struct {
	SubmissionID   string `json:"submission_id"`
	PullRequestURL string `json:"pull_request_url"`
}

func (d *Dispatcher) submitChanges(ctx context.Context, _ *mcp.CallToolRequest, in submitInput) (*mcp.CallToolResult, submitOutput, error) {
	run, err := d.activeRun(ctx, in.RunToken)
	if err != nil {
		return nil, submitOutput{}, err
	}
	if in.BaseCommit != run.BaseCommit {
		return nil, submitOutput{}, fmt.Errorf("base_commit %q is not this Run's base commit %s", in.BaseCommit, run.BaseCommit)
	}
	bundle, err := base64.StdEncoding.DecodeString(in.Bundle)
	if err != nil || len(bundle) == 0 {
		return nil, submitOutput{}, errors.New("bundle must be a non-empty base64-encoded git bundle")
	}
	if err := d.checkProtectedPaths(ctx, run, bundle); err != nil {
		return nil, submitOutput{}, err
	}
	ticket, err := d.forge.GetTicket(ctx, run.Repo, run.TicketNumber)
	if err != nil {
		return nil, submitOutput{}, err
	}
	// The bundle is stored before anything is pushed, so a failed write leaves
	// no branch or pull request behind.
	submissionID := "sub-" + randHex(4)
	if err := d.artifacts.Put(ctx, fmt.Sprintf("%ssubmissions/%s.bundle", runPrefix(run), submissionID), bundle); err != nil {
		return nil, submitOutput{}, fmt.Errorf("store the bundle: %w", err)
	}
	branch := agentBranch(run)
	head, err := d.forge.PushSubmission(ctx, run.Repo, branch, bundle)
	if err != nil {
		return nil, submitOutput{}, fmt.Errorf("could not apply the bundle to %s: %w", branch, err)
	}
	pr, err := d.forge.UpsertPullRequest(ctx, PullRequest{
		Repo: run.Repo, Head: branch, Title: ticket.Title, Body: pullRequestBody(run, ""), Draft: true,
	})
	if err != nil {
		return nil, submitOutput{}, err
	}
	sub := Submission{ID: submissionID, RunID: run.ID, Head: head, PullRequestURL: pr.URL}
	if err := d.store.AddSubmission(ctx, sub); err != nil {
		return nil, submitOutput{}, err
	}
	return nil, submitOutput{SubmissionID: sub.ID, PullRequestURL: pr.URL}, nil
}

// checkProtectedPaths refuses a Submission that touches a Protected Path. The
// Contract is read afresh from the default branch, and a repo that has lost or
// broken its Contract accepts nothing.
func (d *Dispatcher) checkProtectedPaths(ctx context.Context, run Run, bundle []byte) error {
	contract, err := d.LoadContract(ctx, run.Repo)
	if err != nil {
		return fmt.Errorf("cannot check Protected Paths, so nothing was pushed: %w", err)
	}
	changed, err := d.forge.SubmissionPaths(ctx, run.Repo, run.BaseCommit, bundle)
	if err != nil {
		return fmt.Errorf("could not read the paths in the bundle: %w", err)
	}
	if refused := refusedPaths(changed, d.cfg.ProtectedPaths, contract); len(refused) > 0 {
		return fmt.Errorf("the Submission touches Protected Paths, so nothing was pushed. Remove these changes, or report blocked if the Ticket needs them: %s",
			strings.Join(refused, ", "))
	}
	return nil
}

// activeRun resolves a Run token, rejecting unknown, finished and
// operator-stopped Runs.
func (d *Dispatcher) activeRun(ctx context.Context, token string) (Run, error) {
	run, err := d.store.RunByToken(ctx, token)
	if errors.Is(err, ErrUnknownRun) {
		return Run{}, errors.New("unknown Run token")
	}
	if err != nil {
		return Run{}, err
	}
	if !run.State.Active() {
		return Run{}, errors.New("this Run has finished or is waiting on CI, and accepts no more calls")
	}
	// The operator may have stopped the Run since the last sweep.
	stopped, err := d.operatorStopped(ctx, run)
	if err != nil {
		return Run{}, err
	}
	if stopped {
		return Run{}, errors.New("the operator has stopped this Run and it accepts no more calls")
	}
	return run, nil
}

// pullRequestBody renders the body of a Run's pull request.
func pullRequestBody(run Run, summary string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Closes #%d\n\nRun: %s\n", run.TicketNumber, run.ID)
	if run.SessionID != "" {
		fmt.Fprintf(&b, "Session: %s\n", run.SessionID)
	}
	if summary != "" {
		fmt.Fprintf(&b, "\n## Summary\n\n%s\n", summary)
	}
	return b.String()
}

type reportInput struct {
	RunToken     string   `json:"run_token" jsonschema:"the Run token from your Turn"`
	Status       string   `json:"status" jsonschema:"done, needs_info or blocked"`
	Summary      string   `json:"summary" jsonschema:"what you did, or why you stopped"`
	Questions    []string `json:"questions,omitempty" jsonschema:"required when status is needs_info"`
	SubmissionID string   `json:"submission_id,omitempty" jsonschema:"required when status is done"`
}

type reportOutput struct {
	Recorded bool `json:"recorded"`
}

func (d *Dispatcher) reportResult(ctx context.Context, _ *mcp.CallToolRequest, in reportInput) (*mcp.CallToolResult, reportOutput, error) {
	run, err := d.activeRun(ctx, in.RunToken)
	if err != nil {
		return nil, reportOutput{}, err
	}
	if err := validateReport(in); err != nil {
		return nil, reportOutput{}, err
	}
	result := runResult{Status: in.Status, Summary: in.Summary, Questions: in.Questions, SubmissionID: in.SubmissionID}
	var h handOff
	switch in.Status {
	case "needs_info":
		h = needsInfoHandOff(run, result)
	case "blocked":
		h = humanHandOff(run, "The Coder reported it is blocked.", result)
	}
	if h.label != "" {
		if err := d.handOff(ctx, run, h); err != nil {
			return nil, reportOutput{}, err
		}
		return nil, reportOutput{Recorded: true}, nil
	}
	_, err = d.store.Submission(ctx, run.ID, in.SubmissionID)
	if errors.Is(err, ErrUnknownSubmission) {
		return nil, reportOutput{}, fmt.Errorf("submission_id %q is not a Submission of this Run", in.SubmissionID)
	}
	if err != nil {
		return nil, reportOutput{}, err
	}
	ticket, err := d.forge.GetTicket(ctx, run.Repo, run.TicketNumber)
	if err != nil {
		return nil, reportOutput{}, err
	}
	if _, err := d.forge.UpsertPullRequest(ctx, PullRequest{
		Repo: run.Repo, Head: agentBranch(run), Title: ticket.Title,
		Body: pullRequestBody(run, in.Summary), Draft: true,
	}); err != nil {
		return nil, reportOutput{}, err
	}
	// Done means green CI (ADR 0005): the Session is suspended and the sweep
	// watches the required checks on the Submission's head.
	if err := d.store.AwaitCI(ctx, run.ID, in.SubmissionID, in.Summary, d.clock.Now()); err != nil {
		return nil, reportOutput{}, err
	}
	return nil, reportOutput{Recorded: true}, nil
}

// validateReport enforces the Run Result contract, with errors the Coder can act on.
func validateReport(in reportInput) error {
	switch in.Status {
	case "done":
		if in.SubmissionID == "" {
			return errors.New("status done requires submission_id: call submit_changes first and pass its submission_id")
		}
	case "needs_info":
		if len(in.Questions) == 0 {
			return errors.New("status needs_info requires at least one entry in questions")
		}
	case "blocked":
	default:
		return fmt.Errorf("status %q is invalid: use done, needs_info or blocked", in.Status)
	}
	if strings.TrimSpace(in.Summary) == "" {
		return errors.New("summary must not be empty")
	}
	return nil
}
