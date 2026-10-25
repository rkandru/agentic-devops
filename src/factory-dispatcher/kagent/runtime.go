// Package kagent is the production AgentRuntime: Coders are kagent Sessions,
// driven over A2A (gRPC) with completion pushed by signed callback.
package kagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	a2agrpc "github.com/a2aproject/a2a-go/v2/a2agrpc/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/rkandru/agentic-devops/src/factory-dispatcher/dispatcher"
)

// Config configures the Runtime.
type Config struct {
	// Addr is the host:port of kagent's controller, which serves A2A and the
	// session API over gRPC (plaintext, no auth in phase 1).
	Addr string
	// Namespace is where the Coder Agents live.
	Namespace string
	// CallbackBase is the in-cluster URL the controller can reach this
	// process's Handler at, with no trailing slash.
	CallbackBase string
	// Issuer is the push callback JWT issuer, the controller's own URL.
	Issuer string
	// JWKSURL defaults to Issuer + /.well-known/jwks.json.
	JWKSURL string
	// Wake is called when a verified callback says a Turn has stopped.
	Wake func()

	DialOptions []grpc.DialOption
	HTTPClient  *http.Client
	Now         func() time.Time
}

// Runtime implements dispatcher.AgentRuntime on kagent.
type Runtime struct {
	conn         *grpc.ClientConn
	a2a          a2aclient.Transport
	namespace    string
	callbackBase string
	verifier     *pushVerifier
	wake         func()

	mu     sync.Mutex
	agents map[string]string // tenant ("namespace/name") by session id
}

var _ dispatcher.AgentRuntime = (*Runtime)(nil)

// New connects to kagent. The connection is lazy, so an unreachable controller
// shows up on the first call.
func New(cfg Config) (*Runtime, error) {
	if cfg.Addr == "" || cfg.Namespace == "" || cfg.CallbackBase == "" || cfg.Issuer == "" {
		return nil, errors.New("kagent runtime: Addr, Namespace, CallbackBase and Issuer are required")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 15 * time.Second}
	}
	if cfg.JWKSURL == "" {
		cfg.JWKSURL = strings.TrimRight(cfg.Issuer, "/") + "/.well-known/jwks.json"
	}
	opts := append([]grpc.DialOption{grpc.WithTransportCredentials(insecure.NewCredentials())}, cfg.DialOptions...)
	conn, err := grpc.NewClient(cfg.Addr, opts...)
	if err != nil {
		return nil, err
	}
	return &Runtime{
		conn: conn, a2a: a2agrpc.NewGRPCTransport(conn),
		namespace: cfg.Namespace, callbackBase: strings.TrimRight(cfg.CallbackBase, "/"),
		verifier: &pushVerifier{issuer: cfg.Issuer, jwksURL: cfg.JWKSURL, http: cfg.HTTPClient, now: cfg.Now},
		wake:     cfg.Wake, agents: map[string]string{},
	}, nil
}

// Close releases the connection.
func (r *Runtime) Close() error { return r.conn.Close() }

func (r *Runtime) callbackURL(sessionID string) string { return r.callbackBase + pushPath + sessionID }

// StartSession implements dispatcher.AgentRuntime. The Run id is the session
// request id, so repeating the call finds the Session; if that Session already
// has a Turn it is returned without sending another.
func (r *Runtime) StartSession(ctx context.Context, agent, runID, firstTurn string) (string, error) {
	s, err := createSession(ctx, r.conn, r.namespace, agent, runID, "run "+runID)
	if err != nil {
		return "", err
	}
	tenant := r.namespace + "/" + agent
	r.remember(s.ID, tenant)
	tasks, err := r.tasks(ctx, tenant, s.ID, false)
	if err != nil {
		return "", err
	}
	if len(tasks) > 0 {
		return s.ID, nil
	}
	if err := r.send(ctx, tenant, s.ID, firstTurn); err != nil {
		return "", err
	}
	return s.ID, nil
}

// SendTurn implements dispatcher.AgentRuntime.
func (r *Runtime) SendTurn(ctx context.Context, sessionID, turn string) error {
	tenant, err := r.tenant(ctx, sessionID)
	if err != nil {
		return err
	}
	return r.send(ctx, tenant, sessionID, turn)
}

// send starts a Turn and returns without waiting for the Coder: completion
// comes by callback, and by polling if the callback is lost.
func (r *Runtime) send(ctx context.Context, tenant, sessionID, text string) error {
	msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(text))
	msg.ContextID = sessionID
	_, err := r.a2a.SendMessage(ctx, a2aclient.ServiceParams{}, &a2a.SendMessageRequest{
		Tenant:  tenant,
		Message: msg,
		Config: &a2a.SendMessageConfig{
			ReturnImmediately: true,
			PushConfig:        &a2a.PushConfig{URL: r.callbackURL(sessionID)},
		},
	})
	if err != nil {
		return fmt.Errorf("send turn to session %s: %w", sessionID, err)
	}
	return nil
}

// TurnStatus implements dispatcher.AgentRuntime from the state of the
// Session's newest task.
func (r *Runtime) TurnStatus(ctx context.Context, sessionID string) (dispatcher.TurnStatus, error) {
	task, err := r.newestTask(ctx, sessionID)
	if err != nil {
		return dispatcher.TurnStatus{}, err
	}
	if task == nil {
		return dispatcher.TurnStatus{State: dispatcher.TurnWorking}, nil
	}
	switch task.Status.State {
	case a2a.TaskStateCompleted, a2a.TaskStateInputRequired, a2a.TaskStateAuthRequired:
		return dispatcher.TurnStatus{State: dispatcher.TurnEnded}, nil
	case a2a.TaskStateFailed, a2a.TaskStateRejected, a2a.TaskStateCanceled:
		why := messageText(task.Status.Message)
		if why == "" {
			why = strings.ToLower(strings.TrimPrefix(string(task.Status.State), "TASK_STATE_"))
		}
		return dispatcher.TurnStatus{State: dispatcher.TurnFailed, Error: why}, nil
	}
	return dispatcher.TurnStatus{State: dispatcher.TurnWorking}, nil
}

// CancelSession implements dispatcher.AgentRuntime: it cancels the task of the
// Session's current Turn. A Turn that already stopped needs no cancelling.
func (r *Runtime) CancelSession(ctx context.Context, sessionID string) error {
	tenant, err := r.tenant(ctx, sessionID)
	if err != nil {
		return err
	}
	task, err := r.newestTask(ctx, sessionID)
	if err != nil || task == nil || task.Status.State.Terminal() {
		return err
	}
	if _, err := r.a2a.CancelTask(ctx, a2aclient.ServiceParams{}, &a2a.CancelTaskRequest{Tenant: tenant, ID: task.ID}); err != nil {
		// The task may have stopped between the read and the cancel.
		if again, rerr := r.newestTask(ctx, sessionID); rerr == nil && again != nil && again.Status.State.Terminal() {
			return nil
		}
		return fmt.Errorf("cancel task %s: %w", task.ID, err)
	}
	return nil
}

// Transcript implements dispatcher.AgentRuntime: every Turn of the Session, in
// order, with the messages and artifacts the controller kept.
func (r *Runtime) Transcript(ctx context.Context, sessionID string) ([]byte, error) {
	tenant, err := r.tenant(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	tasks, err := r.tasks(ctx, tenant, sessionID, true)
	if err != nil {
		return nil, err
	}
	var b strings.Builder
	for i, t := range tasks {
		fmt.Fprintf(&b, "## Turn %d (task %s, %s)\n\n", i+1, t.ID, t.Status.State)
		for _, m := range t.History {
			fmt.Fprintf(&b, "### %s\n\n%s\n\n", strings.ToLower(strings.TrimPrefix(string(m.Role), "ROLE_")), partsText(m.Parts))
		}
		for _, a := range t.Artifacts {
			fmt.Fprintf(&b, "### artifact %s\n\n%s\n\n", a.Name, partsText(a.Parts))
		}
		if why := messageText(t.Status.Message); why != "" {
			fmt.Fprintf(&b, "### status\n\n%s\n\n", why)
		}
	}
	return []byte(b.String()), nil
}

func (r *Runtime) remember(sessionID, tenant string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.agents[sessionID] = tenant
}

// tenant finds the agent a Session runs on, asking kagent if this process has
// not seen the Session (it was started before a restart).
func (r *Runtime) tenant(ctx context.Context, sessionID string) (string, error) {
	r.mu.Lock()
	t, ok := r.agents[sessionID]
	r.mu.Unlock()
	if ok {
		return t, nil
	}
	s, err := getSession(ctx, r.conn, sessionID)
	if err != nil {
		return "", err
	}
	if s.AgentName == "" {
		return "", fmt.Errorf("session %s names no agent", sessionID)
	}
	t = s.AgentNamespace + "/" + s.AgentName
	r.remember(sessionID, t)
	return t, nil
}

// tasks lists the Session's tasks, oldest first. Task ids are time-ordered.
func (r *Runtime) tasks(ctx context.Context, tenant, sessionID string, withHistory bool) ([]*a2a.Task, error) {
	var all []*a2a.Task
	for token := ""; ; {
		resp, err := r.a2a.ListTasks(ctx, a2aclient.ServiceParams{}, &a2a.ListTasksRequest{
			Tenant: tenant, ContextID: sessionID, PageSize: 100, PageToken: token, IncludeArtifacts: withHistory,
		})
		if err != nil {
			return nil, fmt.Errorf("list tasks of session %s: %w", sessionID, err)
		}
		all = append(all, resp.Tasks...)
		if resp.NextPageToken == "" {
			break
		}
		token = resp.NextPageToken
	}
	slices.SortFunc(all, func(a, b *a2a.Task) int { return strings.Compare(string(a.ID), string(b.ID)) })
	return all, nil
}

func (r *Runtime) newestTask(ctx context.Context, sessionID string) (*a2a.Task, error) {
	tenant, err := r.tenant(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	tasks, err := r.tasks(ctx, tenant, sessionID, false)
	if err != nil || len(tasks) == 0 {
		return nil, err
	}
	return tasks[len(tasks)-1], nil
}

func messageText(m *a2a.Message) string {
	if m == nil {
		return ""
	}
	return partsText(m.Parts)
}

func partsText(parts a2a.ContentParts) string {
	var out []string
	for _, p := range parts {
		switch {
		case p.Text() != "":
			out = append(out, p.Text())
		case p.Data() != nil:
			if data, err := json.Marshal(p.Data()); err == nil {
				out = append(out, string(data))
			}
		}
	}
	return strings.Join(out, "\n")
}
