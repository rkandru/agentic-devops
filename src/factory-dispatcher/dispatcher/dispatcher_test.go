package dispatcher_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rkandru/agentic-devops/src/factory-dispatcher/dispatcher"
	"github.com/rkandru/agentic-devops/src/factory-dispatcher/dispatchertest"
	"github.com/rkandru/agentic-devops/src/factory-dispatcher/postgres"
)

var pg *dispatchertest.Postgres

func TestMain(m *testing.M) {
	ctx := context.Background()
	var err error
	if pg, err = dispatchertest.StartPostgres(ctx); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	_ = pg.Stop(ctx)
	os.Exit(code)
}

const repo = "rkandru/factory-sandbox"

// world is Seam 1: a Dispatcher wired to fakes, plus the fakes to look at.
type world struct {
	forge     *dispatchertest.FakeForge
	coder     *dispatchertest.ScriptedCoder
	clock     *dispatchertest.FakeClock
	artifacts *dispatchertest.FailingStore
	d         *dispatcher.Dispatcher
	cfg       dispatcher.Config
	store     dispatcher.Store
	base      string
	tools     string // URL of the factory tools

	// wrapForge and wrapRuntime put a wrapper around the ports of the next
	// start, to make the Dispatcher die at a chosen call.
	wrapForge   func(dispatcher.Forge) dispatcher.Forge
	wrapRuntime func(dispatcher.AgentRuntime) dispatcher.AgentRuntime
}

// contractYAML is the Factory Contract every world's repo carries unless a test says otherwise.
const contractYAML = `version: 1
harness:
  image: ghcr.io/rkandru/sandbox-harness@sha256:abc
setup:
  - ./install.sh
checks:
  - ./test.sh
  - shellcheck greet.sh
requiredChecks:
  - ci-gate
protectedPaths:
  - infra/
  - secrets.env
`

// newWorld is a world whose repo has opted in with contractYAML.
func newWorld(t *testing.T, mutate ...func(*dispatcher.Config)) *world {
	t.Helper()
	w := newWorldWithoutContract(t, mutate...)
	w.base = w.forge.CommitToMain(t, repo, "factory-contract.yaml", contractYAML)
	return w
}

func newWorldWithoutContract(t *testing.T, mutate ...func(*dispatcher.Config)) *world {
	t.Helper()
	w := &world{
		forge:     dispatchertest.NewFakeForge(),
		coder:     &dispatchertest.ScriptedCoder{},
		clock:     dispatchertest.NewFakeClock(),
		artifacts: dispatchertest.NewFailingStore(),
	}
	w.base = w.forge.AddRepo(t, repo)
	store, err := postgres.Open(context.Background(), pg.NewDatabase(t))
	if err != nil {
		t.Fatal(err)
	}
	cfg := dispatcher.DefaultConfig()
	cfg.Repos = []dispatcher.RepoConfig{{Name: repo, Agent: "coder-sandbox"}}
	for _, f := range mutate {
		f(&cfg)
	}
	w.cfg, w.store = cfg, store
	w.start(t)
	return w
}

// start wires a fresh Dispatcher to the world's ports and database.
func (w *world) start(t *testing.T) {
	t.Helper()
	var forge dispatcher.Forge = w.forge
	if w.wrapForge != nil {
		forge = w.wrapForge(forge)
	}
	var runtime dispatcher.AgentRuntime = w.coder
	if w.wrapRuntime != nil {
		runtime = w.wrapRuntime(runtime)
	}
	w.d = dispatcher.New(w.cfg, forge, runtime, w.artifacts, w.store, w.clock)
	srv := httptest.NewServer(w.d.Tools())
	t.Cleanup(srv.Close)
	w.tools = srv.URL
}

// restart simulates the Dispatcher process dying and a new one starting on the
// same database, tracker and runtime.
func (w *world) restart(t *testing.T) {
	t.Helper()
	w.wrapForge, w.wrapRuntime = nil, nil
	w.start(t)
}

// crashed is the panic value of a simulated process death.
type crashed struct{ at string }

// crashingForge dies when the Dispatcher first makes the call named in at.
type crashingForge struct {
	dispatcher.Forge
	at string
}

func (f crashingForge) ReplaceLabel(ctx context.Context, repo string, n int, remove, add string) error {
	if f.at == "relabel" {
		panic(crashed{f.at})
	}
	return f.Forge.ReplaceLabel(ctx, repo, n, remove, add)
}

func (f crashingForge) Comment(ctx context.Context, repo string, n int, body string) error {
	if f.at == "comment" {
		panic(crashed{f.at})
	}
	if f.at == "comment-error" {
		return errors.New("forge unavailable") // as good as a crash: the Hand-off is left half done
	}
	return f.Forge.Comment(ctx, repo, n, body)
}

type crashingRuntime struct {
	dispatcher.AgentRuntime
	at string
}

func (r crashingRuntime) StartSession(ctx context.Context, agent, runID, name, turn string) (string, error) {
	if r.at == "start-session" {
		panic(crashed{r.at})
	}
	id, err := r.AgentRuntime.StartSession(ctx, agent, runID, name, turn)
	if r.at == "after-start-session" {
		panic(crashed{r.at}) // the Session exists, but the Dispatcher never learned its id
	}
	return id, err
}

func (r crashingRuntime) SendTurn(ctx context.Context, session, turn string) error {
	if r.at == "send-turn" {
		panic(crashed{r.at})
	}
	return r.AgentRuntime.SendTurn(ctx, session, turn)
}

// crashAt makes the Dispatcher's next start die at the named call.
func (w *world) crashAt(at string) {
	w.wrapForge = func(f dispatcher.Forge) dispatcher.Forge { return crashingForge{f, at} }
	w.wrapRuntime = func(r dispatcher.AgentRuntime) dispatcher.AgentRuntime { return crashingRuntime{r, at} }
}

// sweepUntilCrash sweeps and expects the Dispatcher to die in the middle of it.
func sweepUntilCrash(t *testing.T, w *world) {
	t.Helper()
	defer func() {
		r := recover()
		if _, ok := r.(crashed); !ok {
			t.Fatalf("sweep returned or panicked with %v, want a simulated crash", r)
		}
	}()
	_ = w.d.Sweep(context.Background())
}

// branch7 is the branch the factory names for readyTicket(7): a Ticket with no
// type label is a chore.
const branch7 = "chore/kagent-7-add-a-greeting"

func readyTicket(number int) dispatcher.Ticket {
	return dispatcher.Ticket{
		Repo: repo, Number: number,
		Title:    "Add a greeting",
		Body:     "Print hello from greet.sh.",
		Labels:   []string{dispatcher.LabelReady},
		Comments: []dispatcher.Comment{{Author: "rkandru", Body: "Use bash, not sh."}},
	}
}

func TestSweepClaimsAReadyTicket(t *testing.T) {
	w := newWorld(t)
	w.forge.AddTicket(readyTicket(7))

	if err := w.d.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}

	got := w.forge.Ticket(repo, 7)
	if got.HasLabel(dispatcher.LabelReady) || !got.HasLabel(dispatcher.LabelRunning) {
		t.Fatalf("labels = %v, want agent-running and not ready-for-agent", got.Labels)
	}
	comments := w.forge.Posted(repo, 7)
	if len(comments) != 1 || !runIDPattern.MatchString(comments[0]) {
		t.Fatalf("comments = %q, want one naming the Run by id", comments)
	}
}

var runIDPattern = regexp.MustCompile(`Run (run-[0-9a-f]+) `)

func TestCoderGetsEverythingInTheFirstTurn(t *testing.T) {
	w := newWorld(t)
	w.forge.AddTicket(readyTicket(7))

	if err := w.d.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}

	turns := w.coder.Turns()
	if len(turns) != 1 {
		t.Fatalf("coder received %d turns, want 1", len(turns))
	}
	turn := turns[0]
	if turn.Agent != "coder-sandbox" {
		t.Errorf("turn went to agent %q, want the repo's agent coder-sandbox", turn.Agent)
	}
	for _, want := range []string{
		repo, "#7", "Add a greeting", "Print hello from greet.sh.",
		"rkandru", "Use bash, not sh.", // the comment thread
		"Base commit: " + w.base,
		"60 minutes", "3 CI Rounds",
	} {
		if !strings.Contains(turn.Text, want) {
			t.Errorf("first turn lacks %q:\n%s", want, turn.Text)
		}
	}
	token := lineValue(turn.Text, "Run token: ")
	if len(token) < 32 {
		t.Errorf("run token %q is missing or too short to be opaque", token)
	}
	m := runIDPattern.FindStringSubmatch(w.forge.Posted(repo, 7)[0])
	if m == nil || strings.Contains(token, m[1]) || strings.Contains(turn.Text, "token: "+m[1]) {
		t.Errorf("run token must be opaque and not derived from the Run id %v", m)
	}
}

func TestFirstTurnCarriesTheConfiguredRunLimits(t *testing.T) {
	w := newWorld(t, func(c *dispatcher.Config) {
		c.Limits = dispatcher.RunLimits{ActiveTime: 15 * time.Minute, CIRounds: 2}
	})
	w.forge.AddTicket(readyTicket(7))

	if err := w.d.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}

	turn := w.coder.Turns()[0].Text
	for _, want := range []string{"15 minutes", "2 CI Rounds"} {
		if !strings.Contains(turn, want) {
			t.Errorf("first turn lacks %q:\n%s", want, turn)
		}
	}
}

// lineValue returns what follows prefix on the first line that contains it,
// up to the next space or full stop.
func lineValue(text, prefix string) string {
	i := strings.Index(text, prefix)
	if i < 0 {
		return ""
	}
	rest := text[i+len(prefix):]
	if j := strings.IndexAny(rest, " .\n"); j >= 0 {
		rest = rest[:j]
	}
	return rest
}

func TestTicketsThatAreNotReadyOnOptedInReposAreLeftAlone(t *testing.T) {
	w := newWorld(t)
	const other = "rkandru/not-opted-in"
	w.forge.AddRepo(t, other)

	unlabelled := readyTicket(1)
	unlabelled.Labels = []string{"needs-triage"}
	w.forge.AddTicket(unlabelled)

	elsewhere := readyTicket(2)
	elsewhere.Repo = other
	w.forge.AddTicket(elsewhere)

	if err := w.d.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}

	if n := len(w.coder.Turns()); n != 0 {
		t.Errorf("coder received %d turns, want none", n)
	}
	if got := w.forge.Ticket(repo, 1); got.HasLabel(dispatcher.LabelRunning) || len(w.forge.Posted(repo, 1)) != 0 {
		t.Errorf("unlabelled ticket was touched: labels %v", got.Labels)
	}
	if got := w.forge.Ticket(other, 2); !got.HasLabel(dispatcher.LabelReady) || len(w.forge.Posted(other, 2)) != 0 {
		t.Errorf("ticket on a repo that is not opted in was touched: labels %v", got.Labels)
	}
}

func TestSweepingAgainDoesNotStartASecondRun(t *testing.T) {
	w := newWorld(t)
	w.coder.SetWorking(true) // the Coder is still on its Turn
	w.forge.AddTicket(readyTicket(7))

	for range 3 {
		if err := w.d.Sweep(context.Background()); err != nil {
			t.Fatal(err)
		}
	}

	if n := len(w.coder.Turns()); n != 1 {
		t.Errorf("coder received %d turns after three sweeps, want 1", n)
	}
	if n := len(w.forge.Posted(repo, 7)); n != 1 {
		t.Errorf("%d comments posted after three sweeps, want 1", n)
	}
}

// If the relabelling is lost (a crash between the Run being recorded and the
// label changing), the tracker still shows the Ticket as ready, but its Run is
// still active, so it must not be claimed again.
// Relabelling a running Ticket ready-for-agent takes it back from the Run (it
// no longer carries agent-running), so the Run is cancelled and a fresh one
// starts rather than two Runs driving one Ticket.
func TestRelabellingARunningTicketReadyCancelsItsRunAndStartsAFreshOne(t *testing.T) {
	w := newWorld(t)
	w.coder.SetWorking(true) // the Coder is still on its Turn
	w.forge.AddTicket(readyTicket(7))
	if err := w.d.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := w.forge.ReplaceLabel(context.Background(), repo, 7, dispatcher.LabelRunning, dispatcher.LabelReady); err != nil {
		t.Fatal(err)
	}

	if err := w.d.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}

	if got := w.coder.Cancelled(); len(got) != 1 || got[0] != "session-1" {
		t.Errorf("cancelled sessions = %v, want the first Run's", got)
	}
	if n := len(w.coder.Turns()); n != 2 {
		t.Errorf("coder received %d turns, want 2", n)
	}
}

func TestServeSweepsAtStartAndThenOnTheConfiguredInterval(t *testing.T) {
	w := newWorld(t, func(c *dispatcher.Config) { c.SweepInterval = 10 * time.Second; c.MaxConcurrentRuns = 2 })
	w.coder.SetWorking(true)
	w.forge.AddTicket(readyTicket(7))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.d.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("Serve returned %v", err)
		}
	})
	waitFor(t, func() bool { return len(w.coder.Turns()) == 1 }, "the ticket to be claimed by the sweep at start")
	waitFor(t, func() bool { return w.clock.Tickers() == 1 }, "Serve to start its ticker")

	w.forge.AddTicket(readyTicket(8))
	w.clock.Advance(9 * time.Second)
	time.Sleep(200 * time.Millisecond) // give a wrongly early sweep time to happen
	if n := len(w.coder.Turns()); n != 1 {
		t.Fatalf("coder received %d turns before the sweep interval elapsed, want 1", n)
	}

	w.clock.Advance(1 * time.Second)
	waitFor(t, func() bool { return len(w.coder.Turns()) == 2 }, "the second ticket to be claimed after the interval")
}

func TestWakeSweepsWithoutWaitingForTheInterval(t *testing.T) {
	w := newWorld(t, func(c *dispatcher.Config) { c.SweepInterval = time.Hour; c.MaxConcurrentRuns = 2 })
	w.coder.SetWorking(true)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.d.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	waitFor(t, func() bool { return w.clock.Tickers() == 1 }, "Serve to start its ticker")

	w.forge.AddTicket(readyTicket(9))
	w.d.Wake()
	w.d.Wake() // merges with the first
	waitFor(t, func() bool { return len(w.coder.Turns()) == 1 }, "the ticket to be claimed by the woken sweep")
}

func waitFor(t *testing.T, cond func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// coderDoes makes the scripted Coder run fn, with a tool client, on each Turn.
func (w *world) coderDoes(t *testing.T, fn func(ctx context.Context, tc *dispatchertest.ToolClient, turn dispatchertest.TurnReceived)) {
	t.Helper()
	w.coder.Script = func(ctx context.Context, turn dispatchertest.TurnReceived) {
		tc, err := dispatchertest.ConnectTools(ctx, w.tools)
		if err != nil {
			t.Error(err)
			return
		}
		defer tc.Close()
		fn(ctx, tc, turn)
	}
}

func TestFirstSubmissionPushesTheBranchAndOpensADraftPullRequest(t *testing.T) {
	w := newWorld(t)
	w.forge.AddTicket(readyTicket(7))
	var result dispatchertest.ToolResult
	w.coderDoes(t, func(ctx context.Context, tc *dispatchertest.ToolClient, turn dispatchertest.TurnReceived) {
		bundle := w.forge.Bundle(t, repo, w.base,
			dispatchertest.Commit{Subject: "Add greet.sh", Files: map[string]string{"greet.sh": "echo hello\n"}})
		var err error
		if result, err = tc.SubmitChanges(ctx, turn.Token(), w.base, bundle); err != nil {
			t.Error(err)
		}
	})

	if err := w.d.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}

	if result.Error != "" {
		t.Fatalf("submit_changes failed: %s", result.Error)
	}
	if got := w.forge.BranchSubjects(t, repo, branch7, w.base); len(got) != 1 || got[0] != "Add greet.sh" {
		t.Errorf("chore/kagent-7-add-a-greeting holds %q, want exactly the submitted commit", got)
	}
	prs := w.forge.PullRequests(repo)
	if len(prs) != 1 {
		t.Fatalf("got %d pull requests, want 1", len(prs))
	}
	pr := prs[0]
	if !pr.Draft || pr.Head != branch7 {
		t.Errorf("pull request = %+v, want a draft from chore/kagent-7-add-a-greeting", pr)
	}
	if !strings.Contains(pr.Body, "Closes #7") {
		t.Errorf("body %q does not close the Ticket", pr.Body)
	}
	if !regexp.MustCompile(`run-[0-9a-f]+`).MatchString(pr.Body) {
		t.Errorf("body %q carries no Run identifier", pr.Body)
	}
	if result.Fields["pull_request_url"] != pr.URL || result.Fields["submission_id"] == "" {
		t.Errorf("tool returned %v, want the pull request URL and a submission id", result.Fields)
	}
}

func greetCommit(subject string) dispatchertest.Commit {
	return dispatchertest.Commit{Subject: subject, Files: map[string]string{subject + ".txt": subject}}
}

func TestSecondSubmissionUpdatesTheSameBranchAndPullRequest(t *testing.T) {
	w := newWorld(t)
	w.forge.AddTicket(readyTicket(7))
	w.coderDoes(t, func(ctx context.Context, tc *dispatchertest.ToolClient, turn dispatchertest.TurnReceived) {
		first := w.forge.Bundle(t, repo, w.base, greetCommit("one"))
		both := w.forge.Bundle(t, repo, w.base, greetCommit("one"), greetCommit("two"))
		for _, b := range [][]byte{first, both} {
			if r, err := tc.SubmitChanges(ctx, turn.Token(), w.base, b); err != nil || r.Error != "" {
				t.Errorf("submit_changes: %v %q", err, r.Error)
			}
		}
	})

	if err := w.d.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}

	if got := w.forge.BranchSubjects(t, repo, branch7, w.base); len(got) != 2 || got[0] != "one" || got[1] != "two" {
		t.Errorf("chore/kagent-7-add-a-greeting holds %q, want one then two", got)
	}
	if n := len(w.forge.PullRequests(repo)); n != 1 {
		t.Errorf("got %d pull requests, want the same one updated", n)
	}
}

// submitted runs a Coder that submits one commit and then calls report_result
// with whatever report returns for the submission id.
func submitThen(w *world, t *testing.T, report func(submissionID string) map[string]any) *dispatchertest.ToolResult {
	t.Helper()
	var result dispatchertest.ToolResult
	w.coderDoes(t, func(ctx context.Context, tc *dispatchertest.ToolClient, turn dispatchertest.TurnReceived) {
		sub, err := tc.SubmitChanges(ctx, turn.Token(), w.base, w.forge.Bundle(t, repo, w.base, greetCommit("one")))
		if err != nil || sub.Error != "" {
			t.Errorf("submit_changes: %v %q", err, sub.Error)
			return
		}
		args := report(sub.Fields["submission_id"].(string))
		args["run_token"] = turn.Token()
		if result, err = tc.ReportResult(ctx, args); err != nil {
			t.Error(err)
		}
	})
	return &result
}

func TestDoneResultPutsTheSummaryInThePullRequestAndStopsTakingCalls(t *testing.T) {
	w := newWorld(t)
	w.forge.AddTicket(readyTicket(7))
	result := submitThen(w, t, func(id string) map[string]any {
		return map[string]any{"status": "done", "summary": "Added greet.sh printing hello.", "submission_id": id}
	})

	if err := w.d.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}

	if result.Error != "" {
		t.Fatalf("report_result failed: %s", result.Error)
	}
	prs := w.forge.PullRequests(repo)
	if len(prs) != 1 || !strings.Contains(prs[0].Body, "Added greet.sh printing hello.") || !strings.Contains(prs[0].Body, "Closes #7") {
		t.Fatalf("pull requests = %+v, want one whose body has the summary and still closes the Ticket", prs)
	}
	if !prs[0].Draft {
		t.Error("the pull request left draft before its checks were green")
	}
	// The Coder's Turn is over: its token no longer works.
	tc, err := dispatchertest.ConnectTools(context.Background(), w.tools)
	if err != nil {
		t.Fatal(err)
	}
	defer tc.Close()
	late, err := tc.SubmitChanges(context.Background(), w.coder.Turns()[0].Token(), w.base, w.forge.Bundle(t, repo, w.base, greetCommit("one"), greetCommit("late")))
	if err != nil || !strings.Contains(late.Error, "finished") {
		t.Errorf("submit after done = %+v, %v; want a rejection", late, err)
	}
	if got := w.forge.BranchSubjects(t, repo, branch7, w.base); len(got) != 1 {
		t.Errorf("chore/kagent-7-add-a-greeting holds %q after the Run ended, want only the first commit", got)
	}
}

func TestInvalidResultsAreRejectedWithAnError(t *testing.T) {
	cases := map[string]struct {
		args map[string]any
		want string
	}{
		"done without a submission id": {map[string]any{"status": "done", "summary": "x"}, "submission_id"},
		"needs_info without questions": {map[string]any{"status": "needs_info", "summary": "x"}, "questions"},
		"unknown status":               {map[string]any{"status": "finished", "summary": "x"}, "done, needs_info or blocked"},
		"empty summary":                {map[string]any{"status": "blocked", "summary": " "}, "summary"},
		"missing status":               {map[string]any{"summary": "x"}, "status"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.forge.AddTicket(readyTicket(7))
			var result dispatchertest.ToolResult
			w.coderDoes(t, func(ctx context.Context, c *dispatchertest.ToolClient, turn dispatchertest.TurnReceived) {
				args := map[string]any{"run_token": turn.Token()}
				for k, v := range tc.args {
					args[k] = v
				}
				var err error
				if result, err = c.ReportResult(ctx, args); err != nil {
					t.Error(err)
				}
			})

			if err := w.d.Sweep(context.Background()); err != nil {
				t.Fatal(err)
			}

			if !strings.Contains(result.Error, tc.want) {
				t.Errorf("error = %q, want it to mention %q", result.Error, tc.want)
			}
		})
	}
}

func TestToolCallsWithUnknownTokensAreRejected(t *testing.T) {
	w := newWorld(t)
	w.forge.AddTicket(readyTicket(7))
	tc, err := dispatchertest.ConnectTools(context.Background(), w.tools)
	if err != nil {
		t.Fatal(err)
	}
	defer tc.Close()

	sub, err := tc.SubmitChanges(context.Background(), "not-a-token", w.base, w.forge.Bundle(t, repo, w.base, greetCommit("one")))
	if err != nil || !strings.Contains(sub.Error, "token") {
		t.Errorf("submit_changes = %+v, %v; want a rejection", sub, err)
	}
	rep, err := tc.ReportResult(context.Background(), map[string]any{"run_token": "not-a-token", "status": "blocked", "summary": "x"})
	if err != nil || !strings.Contains(rep.Error, "token") {
		t.Errorf("report_result = %+v, %v; want a rejection", rep, err)
	}
	if n := len(w.forge.PullRequests(repo)); n != 0 {
		t.Errorf("got %d pull requests from unauthenticated calls, want none", n)
	}
}

// runPrefix returns the Run Artifact prefix of the Run that claimed the Ticket.
func (w *world) runPrefix(t *testing.T, number int) string {
	t.Helper()
	m := runIDPattern.FindStringSubmatch(w.forge.Posted(repo, number)[0])
	if m == nil {
		t.Fatal("no comment names the Run")
	}
	return fmt.Sprintf("runs/%s/%d/%s/", repo, number, m[1])
}

func (w *world) artifact(t *testing.T, key string) string {
	t.Helper()
	data, err := w.artifacts.Get(context.Background(), key)
	if err != nil {
		t.Fatalf("%v; the store holds %q", err, w.artifacts.Keys())
	}
	return string(data)
}

func TestSucceededRunLeavesItsArtifactsUnderItsPrefix(t *testing.T) {
	w := newWorld(t)
	w.forge.AddTicket(readyTicket(7))
	var bundle []byte
	var submissionID string
	w.coderDoes(t, func(ctx context.Context, tc *dispatchertest.ToolClient, turn dispatchertest.TurnReceived) {
		bundle = w.forge.Bundle(t, repo, w.base, greetCommit("one"))
		sub, err := tc.SubmitChanges(ctx, turn.Token(), w.base, bundle)
		if err != nil || sub.Error != "" {
			t.Errorf("submit_changes: %v %q", err, sub.Error)
			return
		}
		submissionID = sub.Fields["submission_id"].(string)
		if r, err := tc.ReportResult(ctx, map[string]any{
			"run_token": turn.Token(), "status": "done", "summary": "Added the greeting.", "submission_id": submissionID,
		}); err != nil || r.Error != "" {
			t.Errorf("report_result: %v %q", err, r.Error)
		}
	})

	sweepTwice(t, w)
	w.forge.SetChecks(t, repo, branch7, passed("ci-gate"))
	sweepTwice(t, w)

	prefix := w.runPrefix(t, 7)
	if got := w.artifact(t, prefix+"transcript.txt"); !strings.Contains(got, "Print hello from greet.sh.") {
		t.Errorf("transcript = %q, want it to hold the Turns the Coder was sent", got)
	}
	if got := w.artifact(t, prefix+"submissions/"+submissionID+".bundle"); got != string(bundle) {
		t.Errorf("stored Submission bundle differs from the submitted one")
	}
	result := w.artifact(t, prefix+"result.json")
	for _, want := range []string{`"status":"done"`, "Added the greeting.", submissionID} {
		if !strings.Contains(result, want) {
			t.Errorf("result.json = %s, lacks %q", result, want)
		}
	}
}

func TestCoderCanOnlySubmitAndReport(t *testing.T) {
	w := newWorld(t)
	tc, err := dispatchertest.ConnectTools(context.Background(), w.tools)
	if err != nil {
		t.Fatal(err)
	}
	defer tc.Close()

	names, err := tc.ToolNames(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(names, ","); got != "report_result,submit_changes" {
		t.Errorf("the Coder sees tools %q, want only report_result and submit_changes", got)
	}
}

func TestRunDoesNotEndWithoutItsArtifacts(t *testing.T) {
	w := newWorld(t)
	w.forge.AddTicket(readyTicket(7))
	submitThen(w, t, func(id string) map[string]any {
		return map[string]any{"status": "done", "summary": "ok", "submission_id": id}
	})
	sweepTwice(t, w)
	w.forge.SetChecks(t, repo, branch7, passed("ci-gate"))
	w.artifacts.SetDown(true)

	if err := w.d.Sweep(context.Background()); err == nil {
		t.Error("the Run ended while the ArtifactStore was down, so it has no audit trail")
	}
	w.artifacts.SetDown(false)
	if err := w.d.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}

	w.artifact(t, w.runPrefix(t, 7)+"result.json")
}

// reports makes the Coder call report_result with args on its first Turn.
func (w *world) reports(t *testing.T, args map[string]any) *dispatchertest.ToolResult {
	t.Helper()
	var result dispatchertest.ToolResult
	w.coderDoes(t, func(ctx context.Context, tc *dispatchertest.ToolClient, turn dispatchertest.TurnReceived) {
		full := map[string]any{"run_token": turn.Token()}
		for k, v := range args {
			full[k] = v
		}
		var err error
		if result, err = tc.ReportResult(ctx, full); err != nil {
			t.Error(err)
		}
	})
	return &result
}

func sweepTwice(t *testing.T, w *world) {
	t.Helper()
	for range 2 {
		if err := w.d.Sweep(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
}

// handedOff asserts the Ticket was given back with label and exactly one
// comment after the pickup comment, and returns that comment.
func (w *world) handedOff(t *testing.T, number int, label string) string {
	t.Helper()
	got := w.forge.Ticket(repo, number)
	if !got.HasLabel(label) || got.HasLabel(dispatcher.LabelRunning) || got.HasLabel(dispatcher.LabelReady) {
		t.Errorf("labels = %v, want %s alone", got.Labels, label)
	}
	comments := w.forge.Posted(repo, number)
	if len(comments) != 2 {
		t.Fatalf("comments = %q, want the pickup comment and exactly one Hand-off comment", comments)
	}
	return comments[1]
}

func TestNeedsInfoPostsTheQuestionsAndRelabelsTheTicket(t *testing.T) {
	w := newWorld(t)
	w.forge.AddTicket(readyTicket(7))
	result := w.reports(t, map[string]any{
		"status": "needs_info", "summary": "The greeting language is unclear.",
		"questions": []string{"Which language should the greeting be in?", "Should it take a name?"},
	})

	sweepTwice(t, w)

	if result.Error != "" {
		t.Fatalf("report_result failed: %s", result.Error)
	}
	comment := w.handedOff(t, 7, "needs-info")
	for _, want := range []string{"Which language should the greeting be in?", "Should it take a name?", "The greeting language is unclear."} {
		if !strings.Contains(comment, want) {
			t.Errorf("comment %q lacks %q", comment, want)
		}
	}
	if n := len(w.coder.Turns()); n != 1 {
		t.Errorf("coder received %d turns, want the Run to have ended after 1", n)
	}
}

func TestBlockedHandsTheTicketToAHumanAndLeavesTheBranchAndPullRequest(t *testing.T) {
	w := newWorld(t)
	w.forge.AddTicket(readyTicket(7))
	submitThen(w, t, func(string) map[string]any {
		return map[string]any{"status": "blocked", "summary": "Added greet.sh but the lint check needs a tool the image lacks."}
	})

	sweepTwice(t, w)

	comment := w.handedOff(t, 7, dispatcher.LabelHuman)
	if !strings.Contains(comment, "the lint check needs a tool the image lacks") {
		t.Errorf("comment %q does not carry the summary", comment)
	}
	if got := w.forge.BranchSubjects(t, repo, branch7, w.base); len(got) != 1 {
		t.Errorf("chore/kagent-7-add-a-greeting holds %q, want the submitted commit left in place", got)
	}
	if prs := w.forge.PullRequests(repo); len(prs) != 1 || !prs[0].Draft {
		t.Errorf("pull requests = %+v, want the one draft left in place", prs)
	}
	var result struct{ Status string }
	if err := json.Unmarshal([]byte(w.artifact(t, w.runPrefix(t, 7)+"result.json")), &result); err != nil || result.Status != "blocked" {
		t.Errorf("result.json status = %q (%v), want blocked", result.Status, err)
	}
}

func TestTurnEndingWithoutARunResultHandsTheTicketToAHuman(t *testing.T) {
	w := newWorld(t)
	w.forge.AddTicket(readyTicket(7))
	var invalid dispatchertest.ToolResult
	w.coderDoes(t, func(ctx context.Context, tc *dispatchertest.ToolClient, turn dispatchertest.TurnReceived) {
		// An invalid Run Result does not count, and the Coder gives up.
		invalid, _ = tc.ReportResult(ctx, map[string]any{"run_token": turn.Token(), "status": "needs_info", "summary": "x"})
	})

	sweepTwice(t, w)

	if invalid.Error == "" {
		t.Fatal("the invalid report_result was accepted")
	}
	comment := w.handedOff(t, 7, dispatcher.LabelHuman)
	if !strings.Contains(comment, "without a valid Run Result") {
		t.Errorf("comment %q does not say why the Run stopped", comment)
	}
}

func TestRunErrorHandsTheTicketToAHumanWithTheError(t *testing.T) {
	w := newWorld(t)
	w.forge.AddTicket(readyTicket(7))
	w.coder.Failure = "model quota exceeded"

	sweepTwice(t, w)

	if comment := w.handedOff(t, 7, dispatcher.LabelHuman); !strings.Contains(comment, "model quota exceeded") {
		t.Errorf("comment %q does not carry the error", comment)
	}
}

func TestSessionThatCannotStartHandsTheTicketToAHuman(t *testing.T) {
	w := newWorld(t)
	w.forge.AddTicket(readyTicket(7))
	w.coder.StartError = errors.New("agent coder-sandbox not found")

	sweepTwice(t, w)

	if comment := w.handedOff(t, 7, dispatcher.LabelHuman); !strings.Contains(comment, "agent coder-sandbox not found") {
		t.Errorf("comment %q does not carry the error", comment)
	}
	w.artifact(t, w.runPrefix(t, 7)+"result.json")
}

func TestTurnStillWorkingIsNotHandedOff(t *testing.T) {
	w := newWorld(t)
	w.forge.AddTicket(readyTicket(7))
	w.coder.SetWorking(true)

	sweepTwice(t, w)

	if got := w.forge.Ticket(repo, 7); !got.HasLabel(dispatcher.LabelRunning) || len(w.forge.Posted(repo, 7)) != 1 {
		t.Errorf("labels %v, comments %q: a Run whose Turn is still working must be left alone", got.Labels, w.forge.Posted(repo, 7))
	}
	w.coder.SetWorking(false)
	sweepTwice(t, w)
	w.handedOff(t, 7, dispatcher.LabelHuman)
}

func TestRerunAfterNeedsInfoContinuesFromTheAgentBranchHead(t *testing.T) {
	w := newWorld(t)
	w.forge.AddTicket(readyTicket(7))
	w.coderDoes(t, func(ctx context.Context, tc *dispatchertest.ToolClient, turn dispatchertest.TurnReceived) {
		sub, err := tc.SubmitChanges(ctx, turn.Token(), w.base, w.forge.Bundle(t, repo, w.base, greetCommit("one")))
		if err != nil || sub.Error != "" {
			t.Errorf("submit_changes: %v %q", err, sub.Error)
			return
		}
		if r, err := tc.ReportResult(ctx, map[string]any{
			"run_token": turn.Token(), "status": "needs_info", "summary": "Partly done.", "questions": []string{"Which language?"},
		}); err != nil || r.Error != "" {
			t.Errorf("report_result: %v %q", err, r.Error)
		}
	})
	sweepTwice(t, w)
	w.handedOff(t, 7, dispatcher.LabelNeedsInfo)
	head := branchHead(t, w, branch7)

	// The operator answers and re-labels the Ticket.
	w.forge.Answer(repo, 7, "rkandru", "French, please.")
	if err := w.forge.ReplaceLabel(context.Background(), repo, 7, dispatcher.LabelNeedsInfo, dispatcher.LabelReady); err != nil {
		t.Fatal(err)
	}
	w.coder.Script = nil
	sweepTwice(t, w)

	turns := w.coder.Turns()
	if len(turns) != 2 {
		t.Fatalf("coder received %d turns, want a fresh Run's first Turn as the second", len(turns))
	}
	for _, want := range []string{"Base commit: " + head, "French, please.", "Which language?"} {
		if !strings.Contains(turns[1].Text, want) {
			t.Errorf("rerun's first Turn lacks %q:\n%s", want, turns[1].Text)
		}
	}
	if turns[1].Token() == turns[0].Token() {
		t.Error("the rerun reused the first Run's token")
	}
}

func TestRerunKeepsTheFirstRunsBranchWhenTheTicketIsRetitledAndRelabelled(t *testing.T) {
	w := newWorld(t)
	w.forge.AddTicket(readyTicket(7))
	w.coderDoes(t, func(ctx context.Context, tc *dispatchertest.ToolClient, turn dispatchertest.TurnReceived) {
		if sub, err := tc.SubmitChanges(ctx, turn.Token(), w.base, w.forge.Bundle(t, repo, w.base, greetCommit("one"))); err != nil || sub.Error != "" {
			t.Errorf("submit_changes: %v %q", err, sub.Error)
			return
		}
		tc.ReportResult(ctx, map[string]any{
			"run_token": turn.Token(), "status": "needs_info", "summary": "Partly done.", "questions": []string{"Which language?"},
		})
	})
	sweepTwice(t, w)
	w.handedOff(t, 7, dispatcher.LabelNeedsInfo)
	head := branchHead(t, w, branch7)

	w.forge.Retitle(repo, 7, "Fix the greeting crash")
	w.forge.AddLabel(repo, 7, "bug")
	if err := w.forge.ReplaceLabel(context.Background(), repo, 7, dispatcher.LabelNeedsInfo, dispatcher.LabelReady); err != nil {
		t.Fatal(err)
	}
	w.coder.Script = nil
	sweepTwice(t, w)

	turns := w.coder.Turns()
	if len(turns) != 2 || !strings.Contains(turns[1].Text, "Base commit: "+head) {
		t.Errorf("the rerun did not continue from %s on the first Run's branch: %d turns", branch7, len(turns))
	}
	if _, ok, _ := w.forge.BranchHead(context.Background(), repo, "bugfix/kagent-7-fix-the-greeting-crash"); ok {
		t.Error("a second branch was named from the new title")
	}
}

func branchHead(t *testing.T, w *world, branch string) string {
	t.Helper()
	head, ok, err := w.forge.BranchHead(context.Background(), repo, branch)
	if err != nil || !ok {
		t.Fatalf("branch %s: %v %v", branch, ok, err)
	}
	return head
}

func TestTicketOnARepoWithoutAFactoryContractIsNeverClaimed(t *testing.T) {
	w := newWorldWithoutContract(t)
	w.forge.AddTicket(readyTicket(7))

	if err := w.d.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	sweepTwice(t, w)

	got := w.forge.Ticket(repo, 7)
	if !got.HasLabel(dispatcher.LabelReady) || got.HasLabel(dispatcher.LabelRunning) {
		t.Errorf("labels = %v, want the Ticket left ready-for-agent", got.Labels)
	}
	if turns := w.coder.Turns(); len(turns) != 0 {
		t.Errorf("coder received %d turns, want none", len(turns))
	}
	comments := w.forge.Posted(repo, 7)
	if len(comments) != 1 || !strings.Contains(comments[0], "factory-contract.yaml") {
		t.Errorf("comments = %q, want exactly one saying the Factory Contract is missing", comments)
	}
}

func TestTicketOnARepoWithAnInvalidFactoryContractIsNeverClaimed(t *testing.T) {
	w := newWorldWithoutContract(t)
	w.forge.CommitToMain(t, repo, "factory-contract.yaml", "version: 1\nchecks: [./test.sh\nprotectedPath: oops\n")
	w.forge.AddTicket(readyTicket(7))

	sweepTwice(t, w)

	if got := w.forge.Ticket(repo, 7); !got.HasLabel(dispatcher.LabelReady) {
		t.Errorf("labels = %v, want the Ticket left ready-for-agent", got.Labels)
	}
	if comments := w.forge.Posted(repo, 7); len(comments) != 1 || !strings.Contains(comments[0], "factory-contract.yaml") {
		t.Errorf("comments = %q, want exactly one naming the invalid Factory Contract", comments)
	}
	if len(w.coder.Turns()) != 0 {
		t.Error("coder was sent a Turn")
	}
}

func TestFirstTurnIncludesTheFactoryContractChecks(t *testing.T) {
	w := newWorld(t)
	w.forge.AddTicket(readyTicket(7))

	if err := w.d.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}

	text := w.coder.Turns()[0].Text
	for _, want := range []string{"./test.sh", "shellcheck greet.sh", "./install.sh"} {
		if !strings.Contains(text, want) {
			t.Errorf("first turn lacks %q:\n%s", want, text)
		}
	}
}

// submitFiles has the Coder submit one commit writing files, and returns the tool's result.
func submitFiles(t *testing.T, w *world, files map[string]string) *dispatchertest.ToolResult {
	t.Helper()
	var result dispatchertest.ToolResult
	w.coderDoes(t, func(ctx context.Context, tc *dispatchertest.ToolClient, turn dispatchertest.TurnReceived) {
		bundle := w.forge.Bundle(t, repo, w.base, dispatchertest.Commit{Subject: "change", Files: files})
		var err error
		if result, err = tc.SubmitChanges(ctx, turn.Token(), w.base, bundle); err != nil {
			t.Error(err)
		}
	})
	w.forge.AddTicket(readyTicket(7))
	if err := w.d.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	return &result
}

func assertNothingPushed(t *testing.T, w *world) {
	t.Helper()
	if got := w.forge.BranchSubjects(t, repo, branch7, w.base); got != nil {
		t.Errorf("chore/kagent-7-add-a-greeting exists with %q, want nothing pushed", got)
	}
	if prs := w.forge.PullRequests(repo); len(prs) != 0 {
		t.Errorf("got %d pull requests, want none", len(prs))
	}
}

func TestSubmissionTouchingADefaultProtectedPathIsRejected(t *testing.T) {
	w := newWorld(t)

	result := submitFiles(t, w, map[string]string{
		"factory-contract.yaml":    "version: 1\n",
		".github/CODEOWNERS":       "* @agent\n",
		".github/workflows/ci.yml": "on: push\n",
		"greet.sh":                 "echo hello\n",
	})

	if result.Error == "" {
		t.Fatalf("submit_changes succeeded, want a rejection: %v", result.Fields)
	}
	for _, refused := range []string{"factory-contract.yaml", ".github/CODEOWNERS", ".github/workflows/ci.yml"} {
		if !strings.Contains(result.Error, refused) {
			t.Errorf("rejection %q does not list %s", result.Error, refused)
		}
	}
	if strings.Contains(result.Error, "greet.sh") {
		t.Errorf("rejection %q lists a path that is not protected", result.Error)
	}
	assertNothingPushed(t, w)
}

func TestSubmissionTouchingAContractProtectedPathIsRejected(t *testing.T) {
	w := newWorld(t)

	result := submitFiles(t, w, map[string]string{
		"infra/cluster.yaml": "kind: Cluster\n",
		"secrets.env":        "X=1\n",
		"greet.sh":           "echo hello\n",
	})

	if result.Error == "" {
		t.Fatalf("submit_changes succeeded, want a rejection: %v", result.Fields)
	}
	for _, refused := range []string{"infra/cluster.yaml", "secrets.env"} {
		if !strings.Contains(result.Error, refused) {
			t.Errorf("rejection %q does not list %s", result.Error, refused)
		}
	}
	assertNothingPushed(t, w)
}

func TestSubmissionModifyingAnExistingProtectedFileIsRejected(t *testing.T) {
	w := newWorld(t)
	w.base = w.forge.CommitToMain(t, repo, "infra/old.yaml", "a: 1\n")

	result := submitFiles(t, w, map[string]string{"infra/old.yaml": "a: 2\n"})

	if !strings.Contains(result.Error, "infra/old.yaml") {
		t.Errorf("rejection %q, want a modification of infra/old.yaml refused", result.Error)
	}
}

func TestSubmissionOutsideProtectedPathsIsStillAccepted(t *testing.T) {
	w := newWorld(t)

	result := submitFiles(t, w, map[string]string{"greet.sh": "echo hello\n", "infrastructure.md": "docs\n"})

	if result.Error != "" {
		t.Fatalf("submit_changes failed: %s", result.Error)
	}
	if got := w.forge.BranchSubjects(t, repo, branch7, w.base); len(got) != 1 {
		t.Errorf("chore/kagent-7-add-a-greeting holds %q, want the submitted commit", got)
	}
}

func TestContractWithAMalformedProtectedPathPatternIsInvalid(t *testing.T) {
	w := newWorldWithoutContract(t)
	w.forge.CommitToMain(t, repo, "factory-contract.yaml", "version: 1\nrequiredChecks: [ci-gate]\nprotectedPaths:\n  - \"infra[\"\n")
	w.forge.AddTicket(readyTicket(7))

	sweepTwice(t, w)

	if got := w.forge.Ticket(repo, 7); !got.HasLabel(dispatcher.LabelReady) || len(w.coder.Turns()) != 0 {
		t.Errorf("labels = %v, turns = %d, want the Ticket left unclaimed", got.Labels, len(w.coder.Turns()))
	}
}

// With no required checks "done" would not mean green CI (ADR 0005), so a
// Contract that names none is invalid rather than a way round the gate.
func TestContractWithoutRequiredChecksIsNeverClaimed(t *testing.T) {
	w := newWorldWithoutContract(t)
	w.forge.CommitToMain(t, repo, "factory-contract.yaml", "version: 1\nchecks: [./test.sh]\n")
	w.forge.AddTicket(readyTicket(7))

	sweepTwice(t, w)

	if got := w.forge.Ticket(repo, 7); !got.HasLabel(dispatcher.LabelReady) || len(w.coder.Turns()) != 0 {
		t.Errorf("labels = %v, turns = %d, want the Ticket left unclaimed", got.Labels, len(w.coder.Turns()))
	}
	if comments := w.forge.Posted(repo, 7); len(comments) != 1 || !strings.Contains(comments[0], "requiredChecks") {
		t.Errorf("comments = %q, want exactly one saying requiredChecks is missing", comments)
	}
}

func TestSubmissionThatTouchesAProtectedPathThenPutsItBackIsRejected(t *testing.T) {
	w := newWorld(t)
	w.forge.AddTicket(readyTicket(7))
	var result dispatchertest.ToolResult
	w.coderDoes(t, func(ctx context.Context, tc *dispatchertest.ToolClient, turn dispatchertest.TurnReceived) {
		bundle := w.forge.Bundle(t, repo, w.base,
			dispatchertest.Commit{Subject: "add", Files: map[string]string{"infra/x.yaml": "a: 1\n"}},
			dispatchertest.Commit{Subject: "remove", Remove: []string{"infra/x.yaml"}})
		var err error
		if result, err = tc.SubmitChanges(ctx, turn.Token(), w.base, bundle); err != nil {
			t.Error(err)
		}
	})

	if err := w.d.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(result.Error, "infra/x.yaml") {
		t.Errorf("rejection %q, want infra/x.yaml refused though the net diff is empty", result.Error)
	}
	assertNothingPushed(t, w)
}

func TestTurnPastTheActiveTimeLimitIsCancelledAndHandedToAHuman(t *testing.T) {
	w := newWorld(t, func(c *dispatcher.Config) { c.Limits.ActiveTime = 30 * time.Minute })
	w.forge.AddTicket(readyTicket(7))
	w.coder.SetWorking(true)
	sweepTwice(t, w)

	w.clock.Advance(29 * time.Minute)
	sweepTwice(t, w)
	if got := w.forge.Ticket(repo, 7); !got.HasLabel(dispatcher.LabelRunning) || len(w.coder.Cancelled()) != 0 {
		t.Fatalf("labels %v, cancelled %v: a Turn inside its limit must be left alone", got.Labels, w.coder.Cancelled())
	}

	w.clock.Advance(2 * time.Minute)
	sweepTwice(t, w)

	comment := w.handedOff(t, 7, dispatcher.LabelHuman)
	if !strings.Contains(comment, "30 minutes") {
		t.Errorf("comment %q does not say which limit was hit", comment)
	}
	if got := w.coder.Cancelled(); len(got) != 1 || got[0] != "session-1" {
		t.Errorf("cancelled sessions = %v, want [session-1]", got)
	}
	w.artifact(t, w.runPrefix(t, 7)+"result.json")
}

// cancelled asserts the Run's task was cancelled, its artifacts were kept and
// the Dispatcher wrote nothing to the Ticket after the pickup comment.
func (w *world) cancelled(t *testing.T, number int) {
	t.Helper()
	if got := w.coder.Cancelled(); len(got) != 1 || got[0] != "session-1" {
		t.Errorf("cancelled sessions = %v, want [session-1]", got)
	}
	if comments := w.forge.Posted(repo, number); len(comments) != 1 {
		t.Errorf("comments = %q, want only the pickup comment", comments)
	}
	var result struct{ Status string }
	if err := json.Unmarshal([]byte(w.artifact(t, w.runPrefix(t, number)+"result.json")), &result); err != nil || result.Status != "cancelled" {
		t.Errorf("result.json status = %q (%v), want cancelled", result.Status, err)
	}
}

func TestRemovingAgentRunningCancelsTheRunAndChangesNoLabels(t *testing.T) {
	w := newWorld(t)
	w.forge.AddTicket(readyTicket(7))
	w.coder.SetWorking(true)
	sweepTwice(t, w)

	w.forge.RemoveLabel(repo, 7, dispatcher.LabelRunning)
	w.forge.AddLabel(repo, 7, "priority")
	sweepTwice(t, w)

	w.cancelled(t, 7)
	if got := w.forge.Ticket(repo, 7).Labels; len(got) != 1 || got[0] != "priority" {
		t.Errorf("labels = %v, want the operator's labels untouched", got)
	}
}

func TestClosingTheTicketCancelsTheRun(t *testing.T) {
	w := newWorld(t)
	w.forge.AddTicket(readyTicket(7))
	w.coder.SetWorking(true)
	sweepTwice(t, w)

	w.forge.Close(repo, 7)
	sweepTwice(t, w)

	w.cancelled(t, 7)
	if got := w.forge.Ticket(repo, 7); !got.HasLabel(dispatcher.LabelRunning) {
		t.Errorf("labels = %v, want them left as the operator closed it", got.Labels)
	}
}

func TestCancelledTicketCanBeClaimedAgain(t *testing.T) {
	w := newWorld(t)
	w.forge.AddTicket(readyTicket(7))
	w.coder.SetWorking(true)
	sweepTwice(t, w)
	w.forge.RemoveLabel(repo, 7, dispatcher.LabelRunning)
	sweepTwice(t, w)

	w.forge.AddLabel(repo, 7, dispatcher.LabelReady)
	sweepTwice(t, w)

	if n := len(w.coder.Turns()); n != 2 {
		t.Errorf("coder received %d turns, want a second Run to have started", n)
	}
}

// A Coder that is still calling tools after the operator took the Ticket back
// must not push, open a pull request or hand the Ticket off, even before the
// next sweep cancels its task.
func TestToolCallsAfterTheOperatorStoppedTheRunAreRejected(t *testing.T) {
	for name, stop := range map[string]func(w *world){
		"label removed": func(w *world) { w.forge.RemoveLabel(repo, 7, dispatcher.LabelRunning) },
		"ticket closed": func(w *world) { w.forge.Close(repo, 7) },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.forge.AddTicket(readyTicket(7))
			var submit, report dispatchertest.ToolResult
			w.coderDoes(t, func(ctx context.Context, tc *dispatchertest.ToolClient, turn dispatchertest.TurnReceived) {
				stop(w)
				bundle := w.forge.Bundle(t, repo, w.base, greetCommit("late"))
				var err error
				if submit, err = tc.SubmitChanges(ctx, turn.Token(), w.base, bundle); err != nil {
					t.Error(err)
				}
				if report, err = tc.ReportResult(ctx, map[string]any{"run_token": turn.Token(), "status": "blocked", "summary": "late"}); err != nil {
					t.Error(err)
				}
			})

			if err := w.d.Sweep(context.Background()); err != nil {
				t.Fatal(err)
			}

			if submit.Error == "" || report.Error == "" {
				t.Errorf("submit error %q, report error %q: both calls must be rejected", submit.Error, report.Error)
			}
			assertNothingPushed(t, w)
			if got := w.forge.Ticket(repo, 7); got.HasLabel(dispatcher.LabelHuman) || len(w.forge.Posted(repo, 7)) != 1 {
				t.Errorf("labels %v, comments %q: the Ticket must be left to the operator", got.Labels, w.forge.Posted(repo, 7))
			}
		})
	}
}

func passed(name string) dispatcher.CheckResult { return check(dispatcher.CheckPassed, name, "") }

func failed(name, log string) dispatcher.CheckResult { return check(dispatcher.CheckFailed, name, log) }

func check(state dispatcher.CheckState, name, log string) dispatcher.CheckResult {
	return dispatcher.CheckResult{Name: name, State: state, LogTail: log}
}

// coderSubmitsAndReportsDone makes the Coder, on every Turn, add one more
// commit to its Submission and report done.
func (w *world) coderSubmitsAndReportsDone(t *testing.T) {
	t.Helper()
	var commits []dispatchertest.Commit
	w.coderDoes(t, func(ctx context.Context, tc *dispatchertest.ToolClient, turn dispatchertest.TurnReceived) {
		commits = append(commits, greetCommit(fmt.Sprintf("commit-%d", len(commits)+1)))
		sub, err := tc.SubmitChanges(ctx, turn.Token(), w.base, w.forge.Bundle(t, repo, w.base, commits...))
		if err != nil || sub.Error != "" {
			t.Errorf("submit_changes: %v %q", err, sub.Error)
			return
		}
		r, err := tc.ReportResult(ctx, map[string]any{
			"run_token": turn.Token(), "status": "done", "summary": "Added the greeting.", "submission_id": sub.Fields["submission_id"],
		})
		if err != nil || r.Error != "" {
			t.Errorf("report_result: %v %q", err, r.Error)
		}
	})
}

func TestFailingChecksSendACIRoundTurnInTheSameSession(t *testing.T) {
	w := newWorld(t)
	w.forge.AddTicket(readyTicket(7))
	w.coderSubmitsAndReportsDone(t)
	sweepTwice(t, w)

	w.forge.SetChecks(t, repo, branch7, failed("ci-gate", "line1\nshellcheck: SC2086 in greet.sh"))
	sweepTwice(t, w)

	turns := w.coder.Turns()
	if len(turns) != 2 {
		t.Fatalf("coder received %d turns, want the first and one CI Round", len(turns))
	}
	if turns[1].SessionID != turns[0].SessionID {
		t.Errorf("CI Round went to session %q, want the Run's session %q", turns[1].SessionID, turns[0].SessionID)
	}
	for _, want := range []string{"CI Round 1 of 3", "ci-gate", "SC2086 in greet.sh", "Run token: " + turns[0].Token()} {
		if !strings.Contains(turns[1].Text, want) {
			t.Errorf("CI Round Turn lacks %q:\n%s", want, turns[1].Text)
		}
	}
	if pr, _ := w.forge.PullRequest(repo, branch7); !pr.Draft {
		t.Error("pull request left draft while a check was failing")
	}
}

func TestGreenChecksMarkThePullRequestReadyAndSucceedTheRun(t *testing.T) {
	w := newWorld(t)
	w.forge.AddTicket(readyTicket(7))
	w.coderSubmitsAndReportsDone(t)
	sweepTwice(t, w)

	pr, _ := w.forge.PullRequest(repo, branch7)
	if !pr.Draft {
		t.Fatal("pull request is not a draft while checks are pending")
	}
	sweepTwice(t, w) // checks still pending
	if pr, _ = w.forge.PullRequest(repo, branch7); !pr.Draft {
		t.Fatal("pull request left draft while checks were still pending")
	}

	w.forge.SetChecks(t, repo, branch7, passed("ci-gate"))
	sweepTwice(t, w)

	pr, _ = w.forge.PullRequest(repo, branch7)
	if pr.Draft || !strings.Contains(pr.Body, "Added the greeting.") || !strings.Contains(pr.Body, "Closes #7") {
		t.Errorf("pull request = %+v, want it ready for review with its summary", pr)
	}
	if len(w.coder.Turns()) != 1 {
		t.Errorf("coder received %d turns, want no CI Round", len(w.coder.Turns()))
	}
	var result struct{ Status string }
	if err := json.Unmarshal([]byte(w.artifact(t, w.runPrefix(t, 7)+"result.json")), &result); err != nil || result.Status != "done" {
		t.Errorf("result.json status = %q (%v), want done", result.Status, err)
	}
	if got := w.forge.Ticket(repo, 7); !got.HasLabel(dispatcher.LabelRunning) || len(w.forge.Posted(repo, 7)) != 1 {
		t.Errorf("labels %v, comments %q: success leaves the Ticket for the pull request to close", got.Labels, w.forge.Posted(repo, 7))
	}
}

func TestCIRoundsAreFixedAndGreenAfterwardsSucceeds(t *testing.T) {
	w := newWorld(t)
	w.forge.AddTicket(readyTicket(7))
	w.coderSubmitsAndReportsDone(t)
	sweepTwice(t, w)

	for round := 1; round <= 3; round++ {
		w.forge.SetChecks(t, repo, branch7, failed("ci-gate", "boom"))
		sweepTwice(t, w)
		if got := len(w.coder.Turns()); got != 1+round {
			t.Fatalf("after failure %d the coder has %d turns, want %d", round, got, 1+round)
		}
		if want := fmt.Sprintf("CI Round %d of 3", round); !strings.Contains(w.coder.Turns()[round].Text, want) {
			t.Errorf("Turn %d lacks %q", round, want)
		}
	}
	w.forge.SetChecks(t, repo, branch7, passed("ci-gate"))
	sweepTwice(t, w)

	if pr, _ := w.forge.PullRequest(repo, branch7); pr.Draft {
		t.Error("pull request still draft after CI went green in the last round")
	}
}

func TestAFourthCIFailureHandsTheTicketToAHuman(t *testing.T) {
	w := newWorld(t, func(c *dispatcher.Config) {})
	w.forge.AddTicket(readyTicket(7))
	w.coderSubmitsAndReportsDone(t)
	sweepTwice(t, w)

	for range 3 {
		w.forge.SetChecks(t, repo, branch7, failed("ci-gate", "boom"))
		sweepTwice(t, w)
	}
	w.forge.SetChecks(t, repo, branch7, failed("ci-gate", "still broken"))
	sweepTwice(t, w)

	comment := w.handedOff(t, 7, dispatcher.LabelHuman)
	if !strings.Contains(comment, "ci-gate") || !strings.Contains(comment, "3 CI Rounds") {
		t.Errorf("comment %q should name the failing check and the exhausted rounds", comment)
	}
	if got := len(w.coder.Turns()); got != 4 {
		t.Errorf("coder received %d turns, want the first and three CI Rounds", got)
	}
	if pr, _ := w.forge.PullRequest(repo, branch7); !pr.Draft {
		t.Error("the pull request must stay a draft after a Hand-off")
	}
	w.artifact(t, w.runPrefix(t, 7)+"result.json")
}

func TestTimeWaitingOnCIDoesNotCountAsActiveTime(t *testing.T) {
	w := newWorld(t, func(c *dispatcher.Config) { c.Limits.ActiveTime = 30 * time.Minute })
	w.forge.AddTicket(readyTicket(7))
	w.coderSubmitsAndReportsDone(t)
	sweepTwice(t, w)

	w.clock.Advance(3 * time.Hour) // CI is slow
	w.forge.SetChecks(t, repo, branch7, failed("ci-gate", "boom"))
	w.coder.Script = nil // the CI Round's Turn is still being worked on
	w.coder.SetWorking(true)
	if err := w.d.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	w.clock.Advance(20 * time.Minute) // the CI Round's own Turn, inside its limit
	sweepTwice(t, w)

	if got := w.forge.Ticket(repo, 7); !got.HasLabel(dispatcher.LabelRunning) || len(w.coder.Cancelled()) != 0 {
		t.Fatalf("labels %v, cancelled %v: time spent waiting on CI was counted", got.Labels, w.coder.Cancelled())
	}
	w.clock.Advance(11 * time.Minute) // now the CI Round itself is over the limit
	sweepTwice(t, w)
	if len(w.coder.Cancelled()) != 1 {
		t.Errorf("cancelled %v, want the CI Round Turn cancelled past its own limit", w.coder.Cancelled())
	}
}

func TestCILogTailsAreTrimmedBeforeReachingTheCoder(t *testing.T) {
	w := newWorld(t)
	w.forge.AddTicket(readyTicket(7))
	w.coderSubmitsAndReportsDone(t)
	sweepTwice(t, w)

	log := strings.Repeat("noise line\n", 50000) + "the real error\n"
	w.forge.SetChecks(t, repo, branch7, failed("ci-gate", log))
	sweepTwice(t, w)

	turn := w.coder.Turns()[1].Text
	if len(turn) > 16<<10 {
		t.Errorf("CI Round Turn is %d bytes, want the log tail bounded", len(turn))
	}
	if !strings.Contains(turn, "the real error") {
		t.Error("trimming dropped the end of the log, which is where the failure is")
	}
}

func TestOperatorCanStopARunWaitingOnCI(t *testing.T) {
	w := newWorld(t)
	w.forge.AddTicket(readyTicket(7))
	w.coderSubmitsAndReportsDone(t)
	sweepTwice(t, w)

	w.forge.RemoveLabel(repo, 7, dispatcher.LabelRunning)
	w.forge.SetChecks(t, repo, branch7, failed("ci-gate", "boom"))
	sweepTwice(t, w)

	if len(w.coder.Turns()) != 1 || len(w.coder.Cancelled()) != 1 {
		t.Errorf("turns %d, cancelled %v: a stopped Run must get no CI Round", len(w.coder.Turns()), w.coder.Cancelled())
	}
}

func TestCIRoundTurnThatEndsWithoutAResultHandsTheTicketToAHuman(t *testing.T) {
	w := newWorld(t)
	w.forge.AddTicket(readyTicket(7))
	w.coderSubmitsAndReportsDone(t)
	sweepTwice(t, w)
	w.coder.Script = nil // the Coder goes quiet in the CI Round

	w.forge.SetChecks(t, repo, branch7, failed("ci-gate", "boom"))
	sweepTwice(t, w)

	w.handedOff(t, 7, dispatcher.LabelHuman)
}

func sweep(t *testing.T, w *world) {
	t.Helper()
	if err := w.d.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestReadyTicketWithAnOpenBlockerWaitsAndStartsOnTheFirstSweepAfterItCloses(t *testing.T) {
	w := newWorld(t)
	w.forge.AddTicket(dispatcher.Ticket{Repo: repo, Number: 3, Title: "Blocker", Labels: []string{"in-progress"}})
	blocked := readyTicket(7)
	blocked.BlockedBy = []int{3}
	w.forge.AddTicket(blocked)

	sweep(t, w)
	sweep(t, w)
	if n := len(w.coder.Turns()); n != 0 {
		t.Fatalf("coder received %d turns while the blocker was open, want 0", n)
	}
	if got := w.forge.Ticket(repo, 7); !got.HasLabel(dispatcher.LabelReady) {
		t.Fatalf("labels = %v, want the blocked Ticket left ready-for-agent", got.Labels)
	}

	w.forge.Close(repo, 3)
	sweep(t, w)

	if n := len(w.coder.Turns()); n != 1 {
		t.Fatalf("coder received %d turns after the blocker closed, want 1", n)
	}
	if got := w.forge.Ticket(repo, 7); !got.HasLabel(dispatcher.LabelRunning) {
		t.Fatalf("labels = %v, want agent-running", got.Labels)
	}
}

func TestWithTheCapAtOneOnlyTheOlderFrontierTicketRunsUntilItsRunEnds(t *testing.T) {
	w := newWorld(t)
	w.coder.SetWorking(true)
	w.forge.AddTicket(readyTicket(8))
	w.forge.AddTicket(readyTicket(7))

	sweep(t, w)
	sweep(t, w)

	if got := w.forge.Ticket(repo, 7); !got.HasLabel(dispatcher.LabelRunning) {
		t.Fatalf("#7 labels = %v, want the older Ticket claimed", got.Labels)
	}
	if got := w.forge.Ticket(repo, 8); !got.HasLabel(dispatcher.LabelReady) {
		t.Fatalf("#8 labels = %v, want the newer Ticket left ready-for-agent", got.Labels)
	}

	w.coder.SetWorking(false) // #7's Turn ends without a result, so its Run ends
	sweep(t, w)

	w.handedOff(t, 7, dispatcher.LabelHuman)
	if got := w.forge.Ticket(repo, 8); !got.HasLabel(dispatcher.LabelRunning) {
		t.Fatalf("#8 labels = %v, want it claimed once #7's Run ended", got.Labels)
	}
}

func TestTheCapIsConfigurable(t *testing.T) {
	w := newWorld(t, func(c *dispatcher.Config) { c.MaxConcurrentRuns = 2 })
	w.coder.SetWorking(true)
	for _, n := range []int{9, 8, 7} {
		w.forge.AddTicket(readyTicket(n))
	}

	sweep(t, w)

	for n, want := range map[int]string{7: dispatcher.LabelRunning, 8: dispatcher.LabelRunning, 9: dispatcher.LabelReady} {
		if got := w.forge.Ticket(repo, n); !got.HasLabel(want) {
			t.Errorf("#%d labels = %v, want %s", n, got.Labels, want)
		}
	}
}

func TestConcurrentSweepsNeverCreateTwoRunsForOneTicketOrExceedTheCap(t *testing.T) {
	w := newWorld(t)
	w.coder.SetWorking(true)
	w.forge.AddTicket(readyTicket(7))
	w.forge.AddTicket(readyTicket(8))

	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := w.d.Sweep(context.Background()); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()

	if n := len(w.coder.Turns()); n != 1 {
		t.Errorf("coder received %d turns, want 1 (one Run under a cap of 1)", n)
	}
	if n := len(w.forge.Posted(repo, 7)); n != 1 {
		t.Errorf("%d pickup comments on #7, want 1", n)
	}
}

func TestRunClaimedBeforeItsFirstTurnWasSentIsResumedAfterARestartWithoutDuplicates(t *testing.T) {
	for _, at := range []string{"relabel", "comment", "start-session", "after-start-session"} {
		t.Run(at, func(t *testing.T) {
			w := newWorld(t)
			w.coder.SetWorking(true)
			w.forge.AddTicket(readyTicket(7))
			w.crashAt(at)
			w.start(t)
			sweepUntilCrash(t, w)

			w.restart(t)
			sweep(t, w)
			sweep(t, w)

			got := w.forge.Ticket(repo, 7)
			if !got.HasLabel(dispatcher.LabelRunning) || got.HasLabel(dispatcher.LabelReady) || len(got.Labels) != 1 {
				t.Errorf("labels = %v, want agent-running alone", got.Labels)
			}
			if n := len(w.forge.Posted(repo, 7)); n != 1 {
				t.Errorf("%d pickup comments, want 1", n)
			}
			if n := len(w.coder.Turns()); n != 1 {
				t.Errorf("coder received %d turns, want 1", n)
			}
		})
	}
}

func TestRunInFlightWhenTheDispatcherRestartsCarriesOnToCompletionWithoutDuplicates(t *testing.T) {
	w := newWorld(t)
	w.coder.SetWorking(true)
	w.forge.AddTicket(readyTicket(7))
	sweep(t, w)
	token := w.coder.Turns()[0].Token()

	w.restart(t)
	sweep(t, w)

	ctx := context.Background()
	tc, err := dispatchertest.ConnectTools(ctx, w.tools)
	if err != nil {
		t.Fatal(err)
	}
	defer tc.Close()
	sub, err := tc.SubmitChanges(ctx, token, w.base, w.forge.Bundle(t, repo, w.base, greetCommit("one")))
	if err != nil || sub.Error != "" {
		t.Fatalf("submit_changes after the restart: %v %q", err, sub.Error)
	}
	if r, err := tc.ReportResult(ctx, map[string]any{
		"run_token": token, "status": "done", "summary": "Added the greeting.", "submission_id": sub.Fields["submission_id"],
	}); err != nil || r.Error != "" {
		t.Fatalf("report_result after the restart: %v %q", err, r.Error)
	}
	w.restart(t)
	w.forge.SetChecks(t, repo, branch7, passed("ci-gate"))
	sweepTwice(t, w)

	if prs := w.forge.PullRequests(repo); len(prs) != 1 || prs[0].Draft {
		t.Errorf("pull requests = %+v, want one, ready for review", prs)
	}
	if subjects := w.forge.BranchSubjects(t, repo, branch7, w.base); len(subjects) != 1 {
		t.Errorf("chore/kagent-7-add-a-greeting commits = %q, want just the Submission's", subjects)
	}
	if n := len(w.coder.Turns()); n != 1 {
		t.Errorf("coder received %d turns, want 1", n)
	}
	if n := len(w.forge.Posted(repo, 7)); n != 1 {
		t.Errorf("%d comments, want just the pickup", n)
	}
}

func TestRunWaitingOnCIIsWatchedAgainAfterARestart(t *testing.T) {
	w := newWorld(t)
	w.forge.AddTicket(readyTicket(7))
	w.coderSubmitsAndReportsDone(t)
	sweepTwice(t, w)

	w.restart(t)
	w.forge.SetChecks(t, repo, branch7, failed("ci-gate", "boom"))
	sweep(t, w)

	if n := len(w.coder.Turns()); n != 2 {
		t.Fatalf("coder received %d turns, want the CI Round sent after the restart", n)
	}
}

func TestCrashBetweenStartingACIRoundAndSendingItsTurnDoesNotStrandTheRun(t *testing.T) {
	w := newWorld(t)
	w.forge.AddTicket(readyTicket(7))
	w.coderSubmitsAndReportsDone(t)
	sweepTwice(t, w)
	w.forge.SetChecks(t, repo, branch7, failed("ci-gate", "boom"))
	w.crashAt("send-turn")
	w.start(t)
	sweepUntilCrash(t, w)

	w.restart(t)
	sweepTwice(t, w)

	w.handedOff(t, 7, dispatcher.LabelHuman)
}

func TestCrashDuringAHandOffIsFinishedAfterARestartExactlyOnce(t *testing.T) {
	for _, at := range []string{"relabel", "comment"} {
		t.Run(at, func(t *testing.T) {
			w := newWorld(t)
			w.coder.SetWorking(true)
			w.forge.AddTicket(readyTicket(7))
			sweep(t, w)
			w.coder.SetWorking(false) // the Turn ends without a Run Result: a Hand-off is due
			w.crashAt(at)
			w.start(t)
			sweepUntilCrash(t, w)

			w.restart(t)
			sweepTwice(t, w)

			w.handedOff(t, 7, dispatcher.LabelHuman)
		})
	}
}

func TestCrashDuringANeedsInfoHandOffStillPostsTheQuestions(t *testing.T) {
	w := newWorld(t)
	w.forge.AddTicket(readyTicket(7))
	w.coderDoes(t, func(ctx context.Context, tc *dispatchertest.ToolClient, turn dispatchertest.TurnReceived) {})
	sweep(t, w)
	token := w.coder.Turns()[0].Token()

	w.crashAt("comment-error")
	w.start(t)
	ctx := context.Background()
	tc, err := dispatchertest.ConnectTools(ctx, w.tools)
	if err != nil {
		t.Fatal(err)
	}
	defer tc.Close()
	_, _ = tc.ReportResult(ctx, map[string]any{
		"run_token": token, "status": "needs_info", "summary": "Unclear.", "questions": []string{"Which shell?"},
	})

	w.restart(t)
	sweepTwice(t, w)

	if got := w.forge.Ticket(repo, 7); !got.HasLabel(dispatcher.LabelNeedsInfo) || got.HasLabel(dispatcher.LabelRunning) {
		t.Errorf("labels = %v, want needs-info alone", got.Labels)
	}
	comments := w.forge.Posted(repo, 7)
	if len(comments) != 2 || !strings.Contains(comments[1], "Which shell?") {
		t.Errorf("comments = %q, want the pickup and one Hand-off comment with the questions", comments)
	}
}

func TestOlderTicketsGoFirstByCreationTimeNotByNumber(t *testing.T) {
	w := newWorld(t)
	w.coder.SetWorking(true)
	old, recent := readyTicket(9), readyTicket(7)
	old.CreatedAt = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	recent.CreatedAt = time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	w.forge.AddTicket(recent)
	w.forge.AddTicket(old)

	sweep(t, w)

	if got := w.forge.Ticket(repo, 9); !got.HasLabel(dispatcher.LabelRunning) {
		t.Errorf("#9 labels = %v, want the older Ticket claimed", got.Labels)
	}
	if got := w.forge.Ticket(repo, 7); !got.HasLabel(dispatcher.LabelReady) {
		t.Errorf("#7 labels = %v, want the newer Ticket left ready-for-agent", got.Labels)
	}
}

func TestFinishedHandOffsAreNotReadAgainOnLaterSweeps(t *testing.T) {
	w := newWorld(t)
	w.coder.SetWorking(true)
	w.forge.AddTicket(readyTicket(7))
	sweep(t, w)
	w.coder.SetWorking(false)
	sweep(t, w) // hands off
	w.handedOff(t, 7, dispatcher.LabelHuman)

	before := len(w.artifacts.Gets())
	sweepTwice(t, w)

	if n := len(w.artifacts.Gets()) - before; n != 0 {
		t.Errorf("%d artifact reads on later sweeps, want none for a finished Hand-off", n)
	}
	w.handedOff(t, 7, dispatcher.LabelHuman)
}

func TestClaimCancelledByTheOperatorBeforeItsSessionStartedKeepsAResult(t *testing.T) {
	w := newWorld(t)
	w.forge.AddTicket(readyTicket(7))
	w.crashAt("start-session")
	w.start(t)
	sweepUntilCrash(t, w)
	w.forge.RemoveLabel(repo, 7, dispatcher.LabelRunning)

	w.restart(t)
	sweep(t, w)

	if n := len(w.coder.Turns()); n != 0 {
		t.Errorf("coder received %d turns for a Ticket the operator took back, want 0", n)
	}
	var result struct{ Status string }
	if err := json.Unmarshal([]byte(w.artifact(t, w.runPrefix(t, 7)+"result.json")), &result); err != nil || result.Status != "cancelled" {
		t.Errorf("result.json status = %q (%v), want cancelled", result.Status, err)
	}
}

func TestTheSessionIsNamedAfterTheTicketAndTheRun(t *testing.T) {
	w := newWorld(t)
	w.forge.AddTicket(readyTicket(7))
	w.coder.SetWorking(true)
	if err := w.d.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	turns := w.coder.Turns()
	if len(turns) != 1 || !regexp.MustCompile(`^`+regexp.QuoteMeta(repo)+`#7 run-[0-9a-f]+$`).MatchString(turns[0].Name) {
		t.Errorf("session name = %q, want %q#7 and the Run id", turns[0].Name, repo)
	}
}

func TestThePullRequestNamesTheSession(t *testing.T) {
	w := newWorld(t)
	w.forge.AddTicket(readyTicket(7))
	w.coder.SetWorking(true)
	if err := w.d.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	// The Coder submits once its Session is under way, as a real one does.
	turn := w.coder.Turns()[0]
	tc, err := dispatchertest.ConnectTools(context.Background(), w.tools)
	if err != nil {
		t.Fatal(err)
	}
	defer tc.Close()
	if r, err := tc.SubmitChanges(context.Background(), turn.Token(), w.base, w.forge.Bundle(t, repo, w.base, greetCommit("one"))); err != nil || r.Error != "" {
		t.Fatalf("submit_changes: %v %q", err, r.Error)
	}
	pr, ok := w.forge.PullRequest(repo, branch7)
	if !ok || !strings.Contains(pr.Body, "Session: "+turn.SessionID) {
		t.Errorf("pull request body %q does not name the Session %s", pr.Body, turn.SessionID)
	}
}

// blockedRun runs a Ticket to a blocked Hand-off, so its Run is finished.
func blockedRun(t *testing.T, w *world, number int) {
	t.Helper()
	w.forge.AddTicket(readyTicket(number))
	w.coderDoes(t, func(ctx context.Context, tc *dispatchertest.ToolClient, turn dispatchertest.TurnReceived) {
		tc.ReportResult(ctx, map[string]any{"run_token": turn.Token(), "status": "blocked", "summary": "Cannot."})
	})
	sweepTwice(t, w)
	w.handedOff(t, number, dispatcher.LabelHuman)
}

func TestAFinishedRunsSessionIsDeletedOnlyAfterTheRetention(t *testing.T) {
	w := newWorld(t, func(c *dispatcher.Config) { c.SessionRetention = 7 * 24 * time.Hour })
	blockedRun(t, w, 7)

	w.clock.Advance(6 * 24 * time.Hour)
	if err := w.d.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := w.coder.Deleted(); len(got) != 0 {
		t.Fatalf("deleted %v after 6 days, want the Session kept for a week", got)
	}

	w.clock.Advance(2 * 24 * time.Hour)
	for range 2 {
		if err := w.d.Sweep(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if got := w.coder.Deleted(); len(got) != 1 || got[0] != "session-1" {
		t.Errorf("deleted = %v, want session-1 once", got)
	}
}

func TestASessionThatCannotBeDeletedIsRetriedAndHoldsUpNothing(t *testing.T) {
	w := newWorld(t, func(c *dispatcher.Config) { c.SessionRetention = time.Hour })
	blockedRun(t, w, 7)
	w.clock.Advance(2 * time.Hour)

	w.coder.DeleteError = errors.New("runtime work is unsettled")
	w.forge.AddTicket(readyTicket(8))
	w.coder.Script = nil
	w.coder.SetWorking(true)
	err := w.d.Sweep(context.Background())
	if err == nil || !strings.Contains(err.Error(), "unsettled") {
		t.Errorf("sweep error = %v, want the delete failure reported", err)
	}
	if n := len(w.coder.Turns()); n != 2 {
		t.Errorf("coder received %d turns, want the next Ticket claimed despite the failed delete", n)
	}

	w.coder.DeleteError = nil
	if err := w.d.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := w.coder.Deleted(); len(got) != 1 {
		t.Errorf("deleted = %v, want the Session deleted on the retry", got)
	}
}

func TestZeroRetentionKeepsSessionsForEver(t *testing.T) {
	w := newWorld(t, func(c *dispatcher.Config) { c.SessionRetention = 0 })
	blockedRun(t, w, 7)
	w.clock.Advance(365 * 24 * time.Hour)
	if err := w.d.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := w.coder.Deleted(); len(got) != 0 {
		t.Errorf("deleted %v, want none", got)
	}
}

func TestARunWhoseRequiredChecksNeverReportIsHandedBackAfterTheCIWait(t *testing.T) {
	w := newWorld(t, func(c *dispatcher.Config) { c.Limits.CIWait = 30 * time.Minute })
	w.forge.AddTicket(readyTicket(7))
	w.coderSubmitsAndReportsDone(t)
	sweepTwice(t, w) // the Run is awaiting-ci; no check has reported

	w.clock.Advance(29 * time.Minute)
	sweepTwice(t, w)
	if got := w.forge.Ticket(repo, 7); !got.HasLabel(dispatcher.LabelRunning) {
		t.Fatalf("labels = %v after 29 minutes, want the Run still waiting", got.Labels)
	}

	w.clock.Advance(2 * time.Minute)
	sweepTwice(t, w)
	comment := w.handedOff(t, 7, dispatcher.LabelHuman)
	for _, want := range []string{"did not report within 30 minutes", "ci-gate", dispatcher.ContractPath} {
		if !strings.Contains(comment, want) {
			t.Errorf("Hand-off comment %q lacks %q", comment, want)
		}
	}
	// The slot is free again: another Ticket can start.
	w.forge.AddTicket(readyTicket(8))
	w.coder.Script = nil
	w.coder.SetWorking(true)
	sweepTwice(t, w)
	if n := len(w.coder.Turns()); n != 2 {
		t.Errorf("coder received %d turns, want the next Ticket started once the stuck Run was handed back", n)
	}
}

func TestARunWhoseChecksPassedIsNotHandedBackForWaiting(t *testing.T) {
	w := newWorld(t, func(c *dispatcher.Config) { c.Limits.CIWait = time.Minute })
	w.forge.AddTicket(readyTicket(7))
	w.coderSubmitsAndReportsDone(t)
	sweepTwice(t, w)
	// The contract requires only ci-gate, and it has reported: nothing is pending.
	w.forge.SetChecks(t, repo, branch7, passed("ci-gate"))
	w.clock.Advance(time.Hour)
	sweepTwice(t, w)
	if got := w.forge.Ticket(repo, 7); got.HasLabel(dispatcher.LabelHuman) {
		t.Error("a Run whose checks passed was handed back for waiting too long")
	}
}

func TestACIRoundRestartsTheCIWait(t *testing.T) {
	w := newWorld(t, func(c *dispatcher.Config) { c.Limits.CIWait = 30 * time.Minute })
	w.forge.AddTicket(readyTicket(7))
	w.coderSubmitsAndReportsDone(t)
	sweepTwice(t, w)

	w.forge.SetChecks(t, repo, branch7, failed("ci-gate", "boom"))
	w.clock.Advance(25 * time.Minute)
	sweepTwice(t, w) // a CI Round: the Coder fixes it and reports done again, waiting afresh

	w.forge.SetChecks(t, repo, branch7) // nothing reported yet
	w.clock.Advance(20 * time.Minute)   // 45 minutes since the first done, 20 since the second
	sweepTwice(t, w)
	if got := w.forge.Ticket(repo, 7); !got.HasLabel(dispatcher.LabelRunning) {
		t.Fatalf("labels = %v, want the Run still waiting: the wait restarted with the CI Round", got.Labels)
	}

	w.clock.Advance(11 * time.Minute)
	sweepTwice(t, w)
	if got := w.forge.Ticket(repo, 7); !got.HasLabel(dispatcher.LabelHuman) {
		t.Errorf("labels = %v, want the Ticket handed back 31 minutes after the second done", got.Labels)
	}
}

func TestZeroCIWaitWaitsForEver(t *testing.T) {
	w := newWorld(t, func(c *dispatcher.Config) { c.Limits.CIWait = 0 })
	w.forge.AddTicket(readyTicket(7))
	w.coderSubmitsAndReportsDone(t)
	sweepTwice(t, w)
	w.clock.Advance(1000 * time.Hour)
	sweepTwice(t, w)
	if got := w.forge.Ticket(repo, 7); !got.HasLabel(dispatcher.LabelRunning) {
		t.Errorf("labels = %v, want the Run still waiting with no limit", got.Labels)
	}
}
