package dispatchertest

import (
	"context"
	"fmt"
	"regexp"
	"sync"
)

// TurnReceived is one Turn the scripted Coder was sent.
type TurnReceived struct {
	Agent     string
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

	mu    sync.Mutex
	turns []TurnReceived
}

// StartSession records the first Turn, runs Script and returns a fresh Session id.
func (c *ScriptedCoder) StartSession(ctx context.Context, agent, firstTurn string) (string, error) {
	c.mu.Lock()
	id := fmt.Sprintf("session-%d", len(c.turns)+1)
	turn := TurnReceived{Agent: agent, SessionID: id, Text: firstTurn}
	c.turns = append(c.turns, turn)
	script := c.Script
	c.mu.Unlock()
	if script != nil {
		script(ctx, turn)
	}
	return id, nil
}

// Turns returns every Turn received so far, oldest first.
func (c *ScriptedCoder) Turns() []TurnReceived {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]TurnReceived(nil), c.turns...)
}
