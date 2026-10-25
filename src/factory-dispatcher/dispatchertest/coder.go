package dispatchertest

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"

	"github.com/rkandru/agentic-devops/src/factory-dispatcher/dispatcher"
)

// TurnReceived is one Turn the scripted Coder was sent.
type TurnReceived struct {
	Agent     string
	Name      string // what the Session was called
	SessionID string
	Text      string
}

// Token returns the Run token the Turn carries.
func (t TurnReceived) Token() string {
	m := regexp.MustCompile(`(?m)^Run token: (\S+)$`).FindStringSubmatch(t.Text)
	if m == nil {
		return ""
	}
	return m[1]
}

// ScriptedCoder is the fake AgentRuntime: it records every Turn it is sent and,
// if Script is set, plays the Coder's side of it before StartSession returns.
type ScriptedCoder struct {
	// Script, if set, runs for every Turn received.
	Script func(ctx context.Context, turn TurnReceived)
	// StartError, if set, makes StartSession fail.
	StartError error
	// SendError, if set, makes SendTurn fail.
	SendError error
	// DeleteError, if set, makes DeleteSession fail.
	DeleteError error
	// Failure, if set, makes every Turn end in this error.
	Failure string

	mu        sync.Mutex
	turns     []TurnReceived
	working   bool
	cancelled []string
	deleted   []string
	byRun     map[string]string // Session id by Run id
}

// SetWorking makes Turns report as still working (or as over again).
func (c *ScriptedCoder) SetWorking(working bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.working = working
}

// TurnStatus reports every Turn as over, once Script has returned, unless it
// is held working or Failure is set.
func (c *ScriptedCoder) TurnStatus(context.Context, string) (dispatcher.TurnStatus, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case c.working:
		return dispatcher.TurnStatus{State: dispatcher.TurnWorking}, nil
	case c.Failure != "":
		return dispatcher.TurnStatus{State: dispatcher.TurnFailed, Error: c.Failure}, nil
	}
	return dispatcher.TurnStatus{State: dispatcher.TurnEnded}, nil
}

// StartSession records the first Turn, runs Script and returns a fresh Session
// id. Like the real runtime it is idempotent per Run: a second call for a Run
// that already has a Session returns that Session and sends nothing.
func (c *ScriptedCoder) StartSession(ctx context.Context, agent, runID, name, firstTurn string) (string, error) {
	if c.StartError != nil {
		return "", c.StartError
	}
	c.mu.Lock()
	if id, ok := c.byRun[runID]; ok {
		c.mu.Unlock()
		return id, nil
	}
	id := fmt.Sprintf("session-%d", len(c.turns)+1)
	if c.byRun == nil {
		c.byRun = map[string]string{}
	}
	c.byRun[runID] = id
	turn := TurnReceived{Agent: agent, SessionID: id, Name: name, Text: firstTurn}
	c.turns = append(c.turns, turn)
	script := c.Script
	c.mu.Unlock()
	if script != nil {
		script(ctx, turn)
	}
	return id, nil
}

// SendTurn records a later Turn in an existing Session and runs Script.
func (c *ScriptedCoder) SendTurn(ctx context.Context, sessionID, text string) error {
	c.mu.Lock()
	if c.SendError != nil {
		c.mu.Unlock()
		return c.SendError
	}
	turn := TurnReceived{SessionID: sessionID, Text: text}
	c.turns = append(c.turns, turn)
	script := c.Script
	c.mu.Unlock()
	if script != nil {
		script(ctx, turn)
	}
	return nil
}

// Turns returns every Turn received so far, oldest first.
func (c *ScriptedCoder) Turns() []TurnReceived {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]TurnReceived(nil), c.turns...)
}

// Transcript returns the Turns of a Session, one after another. The Script runs
// inside StartSession, before the Dispatcher has been told the Session's id, so
// an empty id means the Session currently being started.
func (c *ScriptedCoder) Transcript(_ context.Context, sessionID string) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var b strings.Builder
	for _, t := range c.turns {
		if sessionID == "" || t.SessionID == sessionID {
			fmt.Fprintf(&b, "[%s] %s\n", t.SessionID, t.Text)
		}
	}
	if b.Len() == 0 {
		return nil, fmt.Errorf("no session %q", sessionID)
	}
	return []byte(b.String()), nil
}

// CancelSession records that the Dispatcher cancelled a Session's task.
func (c *ScriptedCoder) CancelSession(_ context.Context, sessionID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cancelled = append(c.cancelled, sessionID)
	return nil
}

// Cancelled returns the Sessions the Dispatcher has cancelled, in order.
func (c *ScriptedCoder) Cancelled() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.cancelled...)
}

// DeleteSession records the Session as deleted, unless DeleteError is set.
func (c *ScriptedCoder) DeleteSession(_ context.Context, sessionID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.DeleteError != nil {
		return c.DeleteError
	}
	c.deleted = append(c.deleted, sessionID)
	return nil
}

// Deleted returns the Sessions the Dispatcher has deleted, in order.
func (c *ScriptedCoder) Deleted() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.deleted...)
}
