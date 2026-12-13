package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// sender is kagent's A2A gateway (JSON-RPC binding, A2A 1.0).
type sender interface {
	Send(ctx context.Context, namespace, agent string, msg a2aMessage) (*sendResult, error)
	GetTask(ctx context.Context, namespace, agent, id string) (*a2aTask, error)
}

type a2aPart struct {
	Text string          `json:"text,omitempty"`
	Data json.RawMessage `json:"data,omitempty"`
}

type a2aMessage struct {
	MessageID string    `json:"messageId"`
	ContextID string    `json:"contextId,omitempty"`
	Role      string    `json:"role"`
	Parts     []a2aPart `json:"parts"`
}

type a2aTask struct {
	ID        string `json:"id"`
	ContextID string `json:"contextId"`
	Status    struct {
		State   string      `json:"state"`
		Message *a2aMessage `json:"message"`
	} `json:"status"`
	Artifacts []struct {
		Parts []a2aPart `json:"parts"`
	} `json:"artifacts"`
	History []a2aMessage `json:"history"`
}

type sendResult struct {
	Task    *a2aTask    `json:"task"`
	Message *a2aMessage `json:"message"`
}

// rpcError is a JSON-RPC error from the gateway.
type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    []struct {
		Reason   string            `json:"reason"`
		Metadata map[string]string `json:"metadata"`
	} `json:"data"`
}

func (e *rpcError) Error() string { return fmt.Sprintf("A2A error %d: %s", e.Code, e.Message) }

// notAccepted is kagent's proof that a message was never accepted because the
// Session is still starting: the same message may be sent again.
func (e *rpcError) notAccepted() bool {
	for _, d := range e.Data {
		if d.Metadata["reason"] == "KAGENT_SEND_NOT_ACCEPTED" {
			return true
		}
	}
	return false
}

type a2aClient struct {
	baseURL string // http://kagent-controller.kagent.svc.cluster.local:8083
	userID  string
	http    *http.Client
}

func (c *a2aClient) call(ctx context.Context, namespace, agent, method string, params, out any) error {
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("%s/agents/%s/%s", c.baseURL, namespace, agent), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("A2A-Version", "1.0")
	// Smoke Sessions are kept apart from people's: kagent partitions by caller.
	req.Header.Set("X-User-Id", c.userID)
	hc := c.http
	if hc == nil {
		hc = &http.Client{}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("A2A %s: %s: %s", method, resp.Status, strings.TrimSpace(string(raw)))
	}
	var env struct {
		Result json.RawMessage `json:"result"`
		Error  *rpcError       `json:"error"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("A2A %s: decode: %w", method, err)
	}
	if env.Error != nil {
		return env.Error
	}
	return json.Unmarshal(env.Result, out)
}

func (c *a2aClient) Send(ctx context.Context, namespace, agent string, msg a2aMessage) (*sendResult, error) {
	var res sendResult
	if err := c.call(ctx, namespace, agent, "SendMessage", map[string]any{"message": msg}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (c *a2aClient) GetTask(ctx context.Context, namespace, agent, id string) (*a2aTask, error) {
	var t a2aTask
	if err := c.call(ctx, namespace, agent, "GetTask", map[string]any{"id": id}, &t); err != nil {
		return nil, err
	}
	return &t, nil
}

// sessionAPI is kagent's SessionService (gRPC only).
type sessionAPI interface {
	Create(ctx context.Context, namespace, agent, requestID string) (string, error)
	Delete(ctx context.Context, id string) error
}

const maxAnswer = 4000

// ask sends prompt to the agent in a new Session and returns its answer. The
// Session is deleted afterwards, so a smoke check leaves no sandbox behind.
func ask(ctx context.Context, a2a sender, sessions sessionAPI, namespace, agent, prompt string, timeout time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	requestID := fmt.Sprintf("smoke-%s-%d", agent, time.Now().UnixNano())
	sessionID, err := sessions.Create(ctx, namespace, agent, requestID)
	if err != nil {
		return "", fmt.Errorf("could not open a Session: %w", err)
	}
	defer func() {
		// The check's own deadline may have passed; cleanup gets its own.
		dctx, dcancel := context.WithTimeout(context.WithoutCancel(ctx), 60*time.Second)
		defer dcancel()
		if err := sessions.Delete(dctx, sessionID); err != nil {
			slog.Warn("could not delete the smoke Session", "session", sessionID, "error", err)
		}
	}()

	msg := a2aMessage{MessageID: requestID, ContextID: sessionID, Role: "ROLE_USER", Parts: []a2aPart{{Text: prompt}}}
	var res *sendResult
	for {
		res, err = a2a.Send(ctx, namespace, agent, msg)
		var rerr *rpcError
		if err == nil || !errors.As(err, &rerr) || !rerr.notAccepted() {
			break
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("the Session never accepted the prompt within %s (kagent: %s)", timeout, rerr.Message)
		case <-time.After(time.Second):
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("no answer within %s: the Session never started a turn (kagent's Substrate worker pool may be full) or the model did not reply", timeout)
		}
		return "", err
	}
	if res.Message != nil {
		return checkAnswer(partsText(res.Message.Parts))
	}
	task := res.Task
	if task == nil {
		return "", errors.New("the gateway returned neither a task nor a message")
	}
	for !terminal(task.Status.State) {
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("no answer within %s (task %s is %s)", timeout, task.ID, task.Status.State)
		case <-time.After(2 * time.Second):
		}
		if task, err = a2a.GetTask(ctx, namespace, agent, task.ID); err != nil {
			return "", err
		}
	}
	switch task.Status.State {
	case "TASK_STATE_COMPLETED":
		return checkAnswer(taskText(task))
	case "TASK_STATE_INPUT_REQUIRED", "TASK_STATE_AUTH_REQUIRED":
		return "", fmt.Errorf("the agent asked for input instead of answering (%s): %s", task.Status.State, oneLine(statusText(task)))
	default:
		why := statusText(task)
		if why == "" {
			why = "no message"
		}
		return "", fmt.Errorf("the agent's turn ended %s: %s", strings.TrimPrefix(task.Status.State, "TASK_STATE_"), oneLine(why))
	}
}

func terminal(state string) bool {
	switch state {
	case "TASK_STATE_COMPLETED", "TASK_STATE_FAILED", "TASK_STATE_CANCELED", "TASK_STATE_REJECTED",
		"TASK_STATE_INPUT_REQUIRED", "TASK_STATE_AUTH_REQUIRED":
		return true
	}
	return false
}

func checkAnswer(text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", errors.New("the agent's answer was empty")
	}
	if len(text) > maxAnswer {
		text = text[:maxAnswer] + "..."
	}
	return text, nil
}

func partsText(parts []a2aPart) string {
	var out []string
	for _, p := range parts {
		switch {
		case p.Text != "":
			out = append(out, p.Text)
		case len(p.Data) > 0:
			out = append(out, string(p.Data))
		}
	}
	return strings.Join(out, "\n")
}

func statusText(t *a2aTask) string {
	if t.Status.Message == nil {
		return ""
	}
	return partsText(t.Status.Message.Parts)
}

// taskText is the agent's answer: its artifacts, else its final status
// message, else its last message in the history.
func taskText(t *a2aTask) string {
	var out []string
	for _, a := range t.Artifacts {
		if s := partsText(a.Parts); s != "" {
			out = append(out, s)
		}
	}
	if len(out) > 0 {
		return strings.Join(out, "\n")
	}
	if s := statusText(t); s != "" {
		return s
	}
	for i := len(t.History) - 1; i >= 0; i-- {
		if t.History[i].Role == "ROLE_AGENT" {
			return partsText(t.History[i].Parts)
		}
	}
	return ""
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 500 {
		s = s[:500] + "..."
	}
	return s
}
