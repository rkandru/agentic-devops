package dispatchertest

import (
	"context"
	"fmt"
	"sync"
)

// TurnReceived is one Turn the scripted Coder was sent.
type TurnReceived struct {
	Agent     string
	SessionID string
	Text      string
}

// ScriptedCoder is the fake AgentRuntime: it records every Turn it is sent.
// Later tickets give it behaviour (calling the factory tools); for now it
// only listens.
type ScriptedCoder struct {
	mu    sync.Mutex
	turns []TurnReceived
}

// StartSession records the first Turn and returns a fresh Session id.
func (c *ScriptedCoder) StartSession(_ context.Context, agent, firstTurn string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	id := fmt.Sprintf("session-%d", len(c.turns)+1)
	c.turns = append(c.turns, TurnReceived{Agent: agent, SessionID: id, Text: firstTurn})
	return id, nil
}

// Turns returns every Turn received so far, oldest first.
func (c *ScriptedCoder) Turns() []TurnReceived {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]TurnReceived(nil), c.turns...)
}
