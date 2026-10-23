package dispatcher_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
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
	forge *dispatchertest.FakeForge
	coder *dispatchertest.ScriptedCoder
	clock *dispatchertest.FakeClock
	d     *dispatcher.Dispatcher
	base  string
}

func newWorld(t *testing.T, mutate ...func(*dispatcher.Config)) *world {
	t.Helper()
	w := &world{
		forge: dispatchertest.NewFakeForge(),
		coder: &dispatchertest.ScriptedCoder{},
		clock: dispatchertest.NewFakeClock(),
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
	w.d = dispatcher.New(cfg, w.forge, w.coder, dispatchertest.NewMemStore(), store, w.clock)
	return w
}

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
func TestTicketWithAnActiveRunIsNotClaimedAgainWhenTheLabelChangeWasLost(t *testing.T) {
	w := newWorld(t)
	w.forge.AddTicket(readyTicket(7))
	if err := w.d.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	// The label change is lost, as if the Dispatcher crashed before it.
	if err := w.forge.ReplaceLabel(context.Background(), repo, 7, dispatcher.LabelRunning, dispatcher.LabelReady); err != nil {
		t.Fatal(err)
	}

	if err := w.d.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}

	if n := len(w.coder.Turns()); n != 1 {
		t.Errorf("coder received %d turns, want 1", n)
	}
}

func TestServeSweepsOnTheConfiguredInterval(t *testing.T) {
	w := newWorld(t, func(c *dispatcher.Config) { c.SweepInterval = 10 * time.Second })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.d.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("Serve returned %v", err)
		}
	})
	w.forge.AddTicket(readyTicket(7))

	w.clock.Advance(9 * time.Second)
	time.Sleep(200 * time.Millisecond) // give a wrongly early sweep time to happen
	if n := len(w.coder.Turns()); n != 0 {
		t.Fatalf("coder received %d turns before the sweep interval elapsed, want none", n)
	}

	w.clock.Advance(1 * time.Second)
	waitFor(t, func() bool { return len(w.coder.Turns()) == 1 }, "the ticket to be claimed after the interval")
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
