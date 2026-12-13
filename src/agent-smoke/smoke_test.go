package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func agentWith(gen, observed int64, desired, latest string, conds ...condition) *agentObject {
	a := &agentObject{}
	a.Metadata.Generation = gen
	a.Status.ObservedGeneration = observed
	a.Status.DesiredRevision, a.Status.LatestSuccessfulRevision = desired, latest
	a.Status.Conditions = conds
	return a
}

func cond(typ, status, reason, msg string, gen int64) condition {
	return condition{Type: typ, Status: status, Reason: reason, Message: msg, ObservedGeneration: gen}
}

// Conditions as kagent 1.0.0-alpha16 reported them for an Agent whose
// ModelConfig names a Secret that does not exist (a missing team key).
var missingKey = agentWith(1, 1, "", "",
	cond("Accepted", "True", "Accepted", "Agent explicitly selects its template and harness", 1),
	cond("ResolvedRefs", "False", "ReferenceResolutionFailed", `resolve ModelConfig "demo-x-model": secret demo-x-model not found`, 1),
	cond("Compatible", "False", "Blocked", "blocked by ResolvedRefs", 1),
	cond("Ready", "False", "Blocked", "blocked by ResolvedRefs", 1),
)

func TestAgentState(t *testing.T) {
	ready := cond("Ready", "True", "Ready", "ActorTemplate golden snapshot is ready", 2)
	for _, tc := range []struct {
		name      string
		st        agentState
		wantReady bool
		wantWhy   string
	}{
		{"missing", agentState{}, false, "does not exist"},
		{"ready", agentState{true, agentWith(2, 2, "r2", "r2", ready)}, true, "Ready"},
		{"missing key names the secret", agentState{true, missingKey}, false, "secret demo-x-model not found"},
		{"Ready from an older generation", agentState{true, agentWith(3, 3, "", "", ready)}, false, "Ready is from generation 2"},
		{"generation not observed", agentState{true, agentWith(3, 2, "", "", cond("Ready", "True", "Ready", "", 3))}, false, "has not observed generation 3"},
		{"new revision still building", agentState{true, agentWith(2, 2, "r3", "r2", ready)}, false, "still building"},
		{"crashed", agentState{true, agentWith(1, 1, "", "", cond("Ready", "False", "GoldenActorCrashed", "golden actor exited 1", 1))}, false, "GoldenActorCrashed"},
		{"no status", agentState{true, agentWith(1, 0, "", "")}, false, "not observed generation 1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.st.ready(); got != tc.wantReady {
				t.Errorf("ready = %v", got)
			}
			if got := tc.st.describe(); !strings.Contains(got, tc.wantWhy) {
				t.Errorf("describe = %q, want ...%s...", got, tc.wantWhy)
			}
		})
	}
	// The cause comes before Ready's "blocked by".
	if why := (agentState{true, missingKey}).describe(); !strings.HasPrefix(why, "ResolvedRefs=False") {
		t.Errorf("describe = %q", why)
	}
}

type fakeKube struct {
	mu    sync.Mutex
	reads []*agentObject // returned in turn; the last one repeats
	err   error
	n     int
}

func (f *fakeKube) GetAgent(context.Context, string, string) (*agentObject, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	if len(f.reads) == 0 {
		return nil, errNotFound
	}
	a := f.reads[min(f.n, len(f.reads)-1)]
	f.n++
	return a, nil
}

func TestWaitReady(t *testing.T) {
	ready := agentWith(1, 1, "r", "r", cond("Ready", "True", "Ready", "", 1))
	pending := agentWith(1, 1, "r", "", cond("Ready", "False", "ActorTemplatePending", "building", 1))
	ctx := context.Background()

	k := &fakeKube{reads: []*agentObject{pending, ready, pending, ready, ready}}
	if _, err := waitReady(ctx, k, "kagent", "a", time.Second, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if k.n != 5 {
		t.Errorf("returned after %d reads; want two Ready reads in a row (5)", k.n)
	}

	_, err := waitReady(ctx, &fakeKube{reads: []*agentObject{missingKey}}, "kagent", "a", 50*time.Millisecond, time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "secret demo-x-model not found") {
		t.Errorf("err = %v", err)
	}
	_, err = waitReady(ctx, &fakeKube{err: errors.New("403 Forbidden")}, "kagent", "a", 50*time.Millisecond, time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "could not read the Agent: 403") {
		t.Errorf("err = %v", err)
	}
}

type fakeSender struct {
	mu        sync.Mutex
	responses []func(a2aMessage) (*sendResult, error)
	sent      []a2aMessage
	tasks     []*a2aTask
}

func (f *fakeSender) Send(_ context.Context, _, _ string, m a2aMessage) (*sendResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, m)
	r := f.responses[min(len(f.sent)-1, len(f.responses)-1)]
	return r(m)
}

func (f *fakeSender) GetTask(context.Context, string, string, string) (*a2aTask, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t := f.tasks[0]
	if len(f.tasks) > 1 {
		f.tasks = f.tasks[1:]
	}
	return t, nil
}

type fakeSessions struct {
	created, deleted []string
	createErr        error
}

func (f *fakeSessions) Create(_ context.Context, _, _, req string) (string, error) {
	if f.createErr != nil {
		return "", f.createErr
	}
	f.created = append(f.created, req)
	return "sess-1", nil
}

func (f *fakeSessions) Delete(_ context.Context, id string) error {
	f.deleted = append(f.deleted, id)
	return nil
}

func task(state, text string) *a2aTask {
	t := &a2aTask{ID: "t1"}
	t.Status.State = state
	if text != "" {
		t.Status.Message = &a2aMessage{Role: "ROLE_AGENT", Parts: []a2aPart{{Text: text}}}
	}
	return t
}

var notAccepted = &rpcError{Code: -32004, Message: "input was not accepted; retry after the session becomes available",
	Data: []struct {
		Reason   string            `json:"reason"`
		Metadata map[string]string `json:"metadata"`
	}{{Reason: "UNSUPPORTED_OPERATION", Metadata: map[string]string{"reason": "KAGENT_SEND_NOT_ACCEPTED"}}}}

func TestAsk(t *testing.T) {
	ctx := context.Background()
	t.Run("retries until the Session accepts, then answers", func(t *testing.T) {
		s := &fakeSender{responses: []func(a2aMessage) (*sendResult, error){
			func(a2aMessage) (*sendResult, error) { return nil, notAccepted },
			func(a2aMessage) (*sendResult, error) {
				return &sendResult{Task: task("TASK_STATE_COMPLETED", "Hello there!")}, nil
			},
		}}
		ss := &fakeSessions{}
		got, err := ask(ctx, s, ss, "kagent", "demo-hello", "Say hello", 10*time.Second)
		if err != nil || got != "Hello there!" {
			t.Fatalf("ask = %q, %v", got, err)
		}
		if len(s.sent) != 2 || s.sent[0].MessageID != s.sent[1].MessageID || s.sent[0].ContextID != "sess-1" {
			t.Errorf("sent %+v; want the same message twice, in the Session", s.sent)
		}
		if len(ss.deleted) != 1 || ss.deleted[0] != "sess-1" {
			t.Errorf("deleted %v", ss.deleted)
		}
	})
	t.Run("model error fails with its text", func(t *testing.T) {
		s := &fakeSender{responses: []func(a2aMessage) (*sendResult, error){func(a2aMessage) (*sendResult, error) {
			return &sendResult{Task: task("TASK_STATE_FAILED", `llm error response (code STREAM_ERROR): "OpenAI API error: 401 Unauthorized"`)}, nil
		}}}
		ss := &fakeSessions{}
		_, err := ask(ctx, s, ss, "kagent", "a", "hi", time.Second)
		if err == nil || !strings.Contains(err.Error(), "ended FAILED") || !strings.Contains(err.Error(), "401 Unauthorized") {
			t.Errorf("err = %v", err)
		}
		if len(ss.deleted) != 1 {
			t.Error("Session not deleted after a failure")
		}
	})
	t.Run("empty answer fails", func(t *testing.T) {
		s := &fakeSender{responses: []func(a2aMessage) (*sendResult, error){func(a2aMessage) (*sendResult, error) {
			return &sendResult{Task: task("TASK_STATE_COMPLETED", "  ")}, nil
		}}}
		if _, err := ask(ctx, s, &fakeSessions{}, "kagent", "a", "hi", time.Second); err == nil || !strings.Contains(err.Error(), "empty") {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("polls a working task to its end, answer from artifacts", func(t *testing.T) {
		done := task("TASK_STATE_COMPLETED", "")
		done.Artifacts = []struct {
			Parts []a2aPart `json:"parts"`
		}{{Parts: []a2aPart{{Text: "I can use check_datasources_health."}}}}
		s := &fakeSender{
			responses: []func(a2aMessage) (*sendResult, error){func(a2aMessage) (*sendResult, error) {
				return &sendResult{Task: task("TASK_STATE_WORKING", "")}, nil
			}},
			tasks: []*a2aTask{task("TASK_STATE_WORKING", ""), done},
		}
		got, err := ask(ctx, s, &fakeSessions{}, "kagent", "a", "hi", 10*time.Second)
		if err != nil || got != "I can use check_datasources_health." {
			t.Errorf("ask = %q, %v", got, err)
		}
	})
	t.Run("never accepted", func(t *testing.T) {
		s := &fakeSender{responses: []func(a2aMessage) (*sendResult, error){func(a2aMessage) (*sendResult, error) { return nil, notAccepted }}}
		_, err := ask(ctx, s, &fakeSessions{}, "kagent", "a", "hi", 1500*time.Millisecond)
		if err == nil || !strings.Contains(err.Error(), "never accepted") {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("asks for input", func(t *testing.T) {
		s := &fakeSender{responses: []func(a2aMessage) (*sendResult, error){func(a2aMessage) (*sendResult, error) {
			return &sendResult{Task: task("TASK_STATE_INPUT_REQUIRED", "Approve tool call?")}, nil
		}}}
		if _, err := ask(ctx, s, &fakeSessions{}, "kagent", "a", "hi", time.Second); err == nil || !strings.Contains(err.Error(), "asked for input") {
			t.Errorf("err = %v", err)
		}
	})
}

func TestA2AClient(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/agents/kagent/demo-hello" || r.Header.Get("X-User-Id") != "agent-smoke" {
			t.Errorf("request %s user %q", r.URL.Path, r.Header.Get("X-User-Id"))
		}
		var req struct {
			Method string `json:"method"`
			Params struct {
				Message a2aMessage `json:"message"`
			} `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Method != "SendMessage" || req.Params.Message.Role != "ROLE_USER" || req.Params.Message.Parts[0].Text != "hi" {
			t.Errorf("request %+v", req)
		}
		if calls == 1 {
			// Verbatim from kagent 1.0.0-alpha16.
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"error":{"code":-32004,"message":"input was not accepted; retry after the session becomes available","data":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","domain":"a2a-protocol.org","metadata":{"reason":"KAGENT_SEND_NOT_ACCEPTED","retryAfterMs":"100"},"reason":"UNSUPPORTED_OPERATION"}]}}`))
			return
		}
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"task":{"id":"t","contextId":"c","status":{"message":{"parts":[{"text":"llm error response (code STREAM_ERROR): \"OpenAI API error: 401 Unauthorized\""}],"role":"ROLE_AGENT"},"state":"TASK_STATE_FAILED"}}}}`))
	}))
	defer srv.Close()
	c := &a2aClient{baseURL: srv.URL, userID: "agent-smoke"}
	_, err := c.Send(context.Background(), "kagent", "demo-hello", a2aMessage{MessageID: "m", Role: "ROLE_USER", Parts: []a2aPart{{Text: "hi"}}})
	var rerr *rpcError
	if !errors.As(err, &rerr) || !rerr.notAccepted() {
		t.Fatalf("err = %v", err)
	}
	res, err := c.Send(context.Background(), "kagent", "demo-hello", a2aMessage{MessageID: "m", Role: "ROLE_USER", Parts: []a2aPart{{Text: "hi"}}})
	if err != nil || res.Task.Status.State != "TASK_STATE_FAILED" || !strings.Contains(statusText(res.Task), "401") {
		t.Fatalf("res = %+v, %v", res, err)
	}
}

func TestRunExitCodes(t *testing.T) {
	ready := agentWith(1, 1, "", "", cond("Ready", "True", "Ready", "", 1))
	base := config{Agent: "demo-hello", Namespace: "kagent", Phase: "PostSync", ReadyTimeout: time.Second, ReplyTimeout: time.Second, Poll: time.Millisecond}
	ok := &fakeSender{responses: []func(a2aMessage) (*sendResult, error){func(a2aMessage) (*sendResult, error) {
		return &sendResult{Task: task("TASK_STATE_COMPLETED", "hi")}, nil
	}}}
	rec := &recorder{}
	for _, tc := range []struct {
		name   string
		cfg    func(c *config)
		kube   *fakeKube
		want   int
		report string
	}{
		{"ready, no prompt", func(*config) {}, &fakeKube{reads: []*agentObject{ready}}, exitPassed, "Ready (no smoke prompt set)."},
		{"ready and answers", func(c *config) { c.Prompt = "Say hi" }, &fakeKube{reads: []*agentObject{ready}}, exitPassed, "Ready, answered:"},
		{"never ready", func(*config) {}, &fakeKube{reads: []*agentObject{missingKey}}, exitFailed, "Agent not Ready after 1s."},
		{"sync failed: reports, passes", func(c *config) { c.Phase = "SyncFail" }, &fakeKube{reads: []*agentObject{missingKey}}, exitPassed, "Sync failed before the smoke check could run."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base
			tc.cfg(&cfg)
			if got := run(context.Background(), cfg, tc.kube, ok, &fakeSessions{}, rec); got != tc.want {
				t.Errorf("exit = %d, want %d", got, tc.want)
			}
			if rec.last.Summary != tc.report {
				t.Errorf("reported %q", rec.last.Summary)
			}
		})
	}
	// A reporting failure never changes the verdict.
	if got := run(context.Background(), base, &fakeKube{reads: []*agentObject{ready}}, ok, &fakeSessions{}, &recorder{err: errNoCredential}); got != exitPassed {
		t.Errorf("exit = %d with no credential", got)
	}
}

type recorder struct {
	last result
	err  error
}

func (r *recorder) Report(_ context.Context, _ config, res result) error {
	r.last = res
	return r.err
}
