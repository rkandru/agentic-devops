package kagent

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2apb/v1"
	"github.com/a2aproject/a2a-go/v2/a2apb/v1/pbconv"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/dynamicpb"

	"github.com/rkandru/agentic-devops/src/factory-dispatcher/dispatcher"
)

// fakeKagent is a kagent controller: sessions, and A2A tasks that stay in
// whatever state a test sets.
type fakeKagent struct {
	a2apb.UnimplementedA2AServiceServer

	mu         sync.Mutex
	sessions   map[string]session // by id
	byReq      map[string]string  // session id by request id
	tasks      map[string][]*a2a.Task
	sends      []*a2a.SendMessageRequest
	cancels    []a2a.TaskID
	deletedIDs []string
	names      map[string]string
	next       int
}

func (f *fakeKagent) sessionService() *grpc.ServiceDesc {
	return &grpc.ServiceDesc{
		ServiceName: "kagent.api.v1.SessionService",
		HandlerType: (*any)(nil),
		Methods: []grpc.MethodDesc{
			{MethodName: "CreateSession", Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
				req := newSessionMsg("CreateSessionRequest")
				if err := dec(req); err != nil {
					return nil, err
				}
				f.mu.Lock()
				defer f.mu.Unlock()
				id, ok := f.byReq[getString(req, "request_id")]
				if !ok {
					f.next++
					id = fmt.Sprintf("sess-%d", f.next)
					agent := getMessage(req, "agent")
					f.tasks[id] = nil // the A2A side knows a Session once it exists
					if f.names == nil {
						f.names = map[string]string{}
					}
					f.names[id] = getString(req, "name")
					f.sessions[id] = session{ID: id, ContextID: id, AgentNamespace: getString(agent, "namespace"), AgentName: getString(agent, "name")}
					f.byReq[getString(req, "request_id")] = id
				}
				return f.sessionResponse("CreateSessionResponse", f.sessions[id]), nil
			}},
			{MethodName: "DeleteSession", Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
				req := newSessionMsg("DeleteSessionRequest")
				if err := dec(req); err != nil {
					return nil, err
				}
				f.mu.Lock()
				defer f.mu.Unlock()
				id := getString(req, "session_id")
				s, ok := f.sessions[id]
				if !ok {
					return nil, status.Error(codes.NotFound, "no such session")
				}
				delete(f.sessions, id)
				delete(f.tasks, id)
				f.deletedIDs = append(f.deletedIDs, id)
				return f.sessionResponse("DeleteSessionResponse", s), nil
			}},
			{MethodName: "GetSession", Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
				req := newSessionMsg("GetSessionRequest")
				if err := dec(req); err != nil {
					return nil, err
				}
				f.mu.Lock()
				defer f.mu.Unlock()
				s, ok := f.sessions[getString(req, "session_id")]
				if !ok {
					return nil, fmt.Errorf("no such session")
				}
				return f.sessionResponse("GetSessionResponse", s), nil
			}},
		},
	}
}

func (f *fakeKagent) sessionResponse(name string, s session) *dynamicpb.Message {
	resp := newSessionMsg(name)
	sm := newSessionMsg("Session")
	setString(sm, "id", s.ID)
	setString(sm, "context_id", s.ContextID)
	ref := newSessionMsg("ResourceReference")
	setString(ref, "namespace", s.AgentNamespace)
	setString(ref, "name", s.AgentName)
	sm.Set(sm.Descriptor().Fields().ByName("agent"), valueOfMessage(ref))
	resp.Set(resp.Descriptor().Fields().ByName("session"), valueOfMessage(sm))
	return resp
}

func (f *fakeKagent) SendMessage(_ context.Context, pb *a2apb.SendMessageRequest) (*a2apb.SendMessageResponse, error) {
	req, err := pbconv.FromProtoSendMessageRequest(pb)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.tasks[req.Message.ContextID]; !ok {
		return nil, fmt.Errorf("task not found")
	}
	f.sends = append(f.sends, req)
	f.next++
	task := &a2a.Task{
		ID: a2a.TaskID(fmt.Sprintf("task-%03d", f.next)), ContextID: req.Message.ContextID,
		History: []*a2a.Message{req.Message},
		Status:  a2a.TaskStatus{State: a2a.TaskStateWorking},
	}
	f.tasks[req.Message.ContextID] = append(f.tasks[req.Message.ContextID], task)
	return pbconv.ToProtoSendMessageResponse(task)
}

func (f *fakeKagent) ListTasks(_ context.Context, pb *a2apb.ListTasksRequest) (*a2apb.ListTasksResponse, error) {
	req, err := pbconv.FromProtoListTasksRequest(pb)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return pbconv.ToProtoListTasksResponse(&a2a.ListTasksResponse{Tasks: append([]*a2a.Task(nil), f.tasks[req.ContextID]...)})
}

func (f *fakeKagent) CancelTask(_ context.Context, pb *a2apb.CancelTaskRequest) (*a2apb.Task, error) {
	req, err := pbconv.FromProtoCancelTaskRequest(pb)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancels = append(f.cancels, req.ID)
	for _, ts := range f.tasks {
		for _, t := range ts {
			if t.ID == req.ID {
				t.Status.State = a2a.TaskStateCanceled
				return pbconv.ToProtoTask(t)
			}
		}
	}
	return nil, fmt.Errorf("task not found")
}

// setState moves the newest task of a session to state.
func (f *fakeKagent) setState(sessionID string, state a2a.TaskState, message string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ts := f.tasks[sessionID]
	t := ts[len(ts)-1]
	t.Status.State = state
	if message != "" {
		t.Status.Message = a2a.NewMessage(a2a.MessageRoleAgent, a2a.NewTextPart(message))
	}
}

type env struct {
	k      *fakeKagent
	r      *Runtime
	pub    ed25519.PublicKey
	priv   ed25519.PrivateKey
	wakes  chan struct{}
	issuer string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	k := &fakeKagent{sessions: map[string]session{}, byReq: map[string]string{}, tasks: map[string][]*a2a.Task{}}
	srv := grpc.NewServer()
	a2apb.RegisterA2AServiceServer(srv, k)
	srv.RegisterService(k.sessionService(), k)
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(lis)
	t.Cleanup(srv.Stop)

	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	jwks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{
			{"kty": "OKP", "crv": "Ed25519", "alg": "EdDSA", "kid": "k1", "x": base64.RawURLEncoding.EncodeToString(pub)}}})
	}))
	t.Cleanup(jwks.Close)

	e := &env{k: k, pub: pub, priv: priv, wakes: make(chan struct{}, 10), issuer: "http://kagent-controller.test:8083"}
	e.r = e.newRuntime(t, lis.Addr().String(), jwks.URL)
	return e
}

func (e *env) newRuntime(t *testing.T, addr, jwksURL string) *Runtime {
	r, err := New(Config{Addr: addr, Namespace: "kagent", CallbackBase: "http://dispatcher.test:8081",
		Issuer: e.issuer, JWKSURL: jwksURL, Wake: func() { e.wakes <- struct{}{} }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	return r
}

func (e *env) token(t *testing.T, aud string, mutate func(claims map[string]any, header map[string]any)) string {
	t.Helper()
	claims := map[string]any{"iss": e.issuer, "aud": []string{aud}, "taskId": "x",
		"exp": time.Now().Add(5 * time.Minute).Unix(), "nbf": time.Now().Add(-time.Second).Unix()}
	header := map[string]any{"alg": "EdDSA", "kid": "k1", "typ": "JWT"}
	if mutate != nil {
		mutate(claims, header)
	}
	enc := base64.RawURLEncoding
	h, _ := json.Marshal(header)
	c, _ := json.Marshal(claims)
	signing := enc.EncodeToString(h) + "." + enc.EncodeToString(c)
	return signing + "." + enc.EncodeToString(ed25519.Sign(e.priv, []byte(signing)))
}

func (e *env) post(t *testing.T, session, token, state string) int {
	t.Helper()
	body := fmt.Sprintf(`{"statusUpdate":{"contextId":%q,"status":{"state":%q},"taskId":"x"}}`, session, state)
	req := httptest.NewRequest("POST", "/push/"+session, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	e.r.Handler().ServeHTTP(rec, req)
	return rec.Code
}

func TestStartSessionSendsOnceAndRegistersACallback(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id, err := e.r.StartSession(ctx, "coder", "run-1", "a name", "do the thing")
	if err != nil {
		t.Fatal(err)
	}
	again, err := e.r.StartSession(ctx, "coder", "run-1", "a name", "do the thing")
	if err != nil || again != id {
		t.Fatalf("second start = %q, %v; want %q", again, err, id)
	}
	if n := len(e.k.sends); n != 1 {
		t.Fatalf("sent %d messages, want 1", n)
	}
	s := e.k.sends[0]
	if s.Tenant != "kagent/coder" || s.Message.ContextID != id || s.Message.Parts[0].Text() != "do the thing" {
		t.Errorf("send = %+v", s)
	}
	if !s.Config.ReturnImmediately || s.Config.PushConfig == nil || s.Config.PushConfig.URL != "http://dispatcher.test:8081/push/"+id {
		t.Errorf("config = %+v", s.Config)
	}
}

func TestTurnStatusFollowsTheNewestTask(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id, err := e.r.StartSession(ctx, "coder", "run-1", "a name", "go")
	if err != nil {
		t.Fatal(err)
	}
	status := func() dispatcher.TurnStatus {
		s, err := e.r.TurnStatus(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	if s := status(); s.State != dispatcher.TurnWorking {
		t.Errorf("state = %v, want working", s)
	}
	e.k.setState(id, a2a.TaskStateCompleted, "")
	if s := status(); s.State != dispatcher.TurnEnded {
		t.Errorf("state = %v, want ended", s)
	}
	// A later Turn is a new task, so the Session is working again.
	if err := e.r.SendTurn(ctx, id, "fix CI"); err != nil {
		t.Fatal(err)
	}
	if s := status(); s.State != dispatcher.TurnWorking {
		t.Errorf("after SendTurn state = %v, want working", s)
	}
	e.k.setState(id, a2a.TaskStateFailed, "model quota exceeded")
	if s := status(); s.State != dispatcher.TurnFailed || s.Error != "model quota exceeded" {
		t.Errorf("state = %+v, want failed with the reason", s)
	}
}

func TestCancelTargetsTheCurrentTurnsTask(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id, _ := e.r.StartSession(ctx, "coder", "run-1", "a name", "go")
	e.k.setState(id, a2a.TaskStateCompleted, "")
	if err := e.r.SendTurn(ctx, id, "round 2"); err != nil {
		t.Fatal(err)
	}
	if err := e.r.CancelSession(ctx, id); err != nil {
		t.Fatal(err)
	}
	if len(e.k.cancels) != 1 || e.k.cancels[0] != e.k.tasks[id][1].ID {
		t.Errorf("cancelled %v, want only the second Turn's task", e.k.cancels)
	}
	// Cancelling again, with nothing running, is not an error and cancels nothing.
	if err := e.r.CancelSession(ctx, id); err != nil {
		t.Fatal(err)
	}
	if len(e.k.cancels) != 1 {
		t.Errorf("cancels = %v", e.k.cancels)
	}
}

func TestARestartedDispatcherFindsTheAgentOfAnExistingSession(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id, _ := e.r.StartSession(ctx, "coder", "run-1", "a name", "go")
	e.k.setState(id, a2a.TaskStateCompleted, "")

	fresh := e.newRuntime(t, e.r.conn.Target(), "unused")
	if err := fresh.SendTurn(ctx, id, "round 2"); err != nil {
		t.Fatal(err)
	}
	if got := e.k.sends[len(e.k.sends)-1].Tenant; got != "kagent/coder" {
		t.Errorf("tenant = %q", got)
	}
}

func TestTranscriptHasEveryTurn(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id, _ := e.r.StartSession(ctx, "coder", "run-1", "a name", "first instruction")
	e.k.setState(id, a2a.TaskStateCompleted, "")
	e.r.SendTurn(ctx, id, "second instruction")
	out, err := e.r.Transcript(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"first instruction", "second instruction", "Turn 1", "Turn 2"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("transcript missing %q:\n%s", want, out)
		}
	}
}

func TestAcceptedPushCallbacksAreLogged(t *testing.T) {
	e := newEnv(t)
	var buf strings.Builder
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	url := "http://dispatcher.test:8081/push/sess-7"
	if got := e.post(t, "sess-7", e.token(t, url, nil), "TASK_STATE_COMPLETED"); got != 200 {
		t.Fatalf("status %d", got)
	}
	if got := buf.String(); !strings.Contains(got, "push callback for session sess-7: TASK_STATE_COMPLETED") {
		t.Errorf("log = %q, want the accepted callback", got)
	}
}

func TestPushCallbacksAreVerified(t *testing.T) {
	e := newEnv(t)
	url := "http://dispatcher.test:8081/push/sess-1"
	woke := func() bool {
		select {
		case <-e.wakes:
			return true
		case <-time.After(50 * time.Millisecond):
			return false
		}
	}
	cases := []struct {
		name   string
		token  string
		state  string
		status int
		wake   bool
	}{
		{"valid and completed", e.token(t, url, nil), "TASK_STATE_COMPLETED", 200, true},
		{"valid but still working", e.token(t, url, nil), "TASK_STATE_WORKING", 200, false},
		{"no token", "", "TASK_STATE_COMPLETED", 401, false},
		{"wrong audience", e.token(t, "http://dispatcher.test:8081/push/other", nil), "TASK_STATE_COMPLETED", 401, false},
		{"wrong issuer", e.token(t, url, func(c, _ map[string]any) { c["iss"] = "http://evil" }), "TASK_STATE_COMPLETED", 401, false},
		{"expired", e.token(t, url, func(c, _ map[string]any) { c["exp"] = time.Now().Add(-time.Hour).Unix() }), "TASK_STATE_COMPLETED", 401, false},
		{"alg none", e.token(t, url, func(_, h map[string]any) { h["alg"] = "none" }), "TASK_STATE_COMPLETED", 401, false},
		{"unknown key", e.token(t, url, func(_, h map[string]any) { h["kid"] = "other" }), "TASK_STATE_COMPLETED", 401, false},
		{"tampered", e.token(t, url, nil)[:len(e.token(t, url, nil))-3] + "AAA", "TASK_STATE_COMPLETED", 401, false},
	}
	for _, c := range cases {
		if got := e.post(t, "sess-1", c.token, c.state); got != c.status {
			t.Errorf("%s: status %d, want %d", c.name, got, c.status)
		}
		if got := woke(); got != c.wake {
			t.Errorf("%s: woke = %v, want %v", c.name, got, c.wake)
		}
	}
}

func TestDeleteSessionRemovesItAndToleratesOneThatIsGone(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id, _ := e.r.StartSession(ctx, "coder", "run-1", "rkandru/factory-sandbox#1 run-1", "go")
	if err := e.r.DeleteSession(ctx, id); err != nil {
		t.Fatal(err)
	}
	if len(e.k.deletedIDs) != 1 || e.k.deletedIDs[0] != id {
		t.Errorf("deleted = %v, want %s", e.k.deletedIDs, id)
	}
	if err := e.r.DeleteSession(ctx, id); err != nil {
		t.Errorf("deleting a Session that is gone: %v", err)
	}
}

func TestStartSessionNamesTheSession(t *testing.T) {
	e := newEnv(t)
	id, err := e.r.StartSession(context.Background(), "coder", "run-9", "rkandru/factory-sandbox#1 run-9", "go")
	if err != nil {
		t.Fatal(err)
	}
	if got := e.k.names[id]; got != "rkandru/factory-sandbox#1 run-9" {
		t.Errorf("session name = %q", got)
	}
}
