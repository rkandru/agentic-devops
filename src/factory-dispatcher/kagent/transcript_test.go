package kagent

import (
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
)

func art(at time.Time, parts ...*a2a.Part) *a2a.Artifact {
	return &a2a.Artifact{Parts: parts, Metadata: map[string]any{timelineKey: at.Format(time.RFC3339Nano)}}
}

func TestTranscriptJoinsStreamedFragmentsAndShowsToolCalls(t *testing.T) {
	t0 := time.Date(2026, 10, 25, 13, 26, 0, 0, time.UTC)
	at := func(s float64) time.Time { return t0.Add(time.Duration(s * float64(time.Second))) }
	bundle := strings.Repeat("A", 5000)
	task := &a2a.Task{
		ID: "task-1", Status: a2a.TaskStatus{State: a2a.TaskStateCompleted},
		History: []*a2a.Message{a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("Ticket: add --upper"))},
		Artifacts: []*a2a.Artifact{
			// Listed out of order on purpose: the timeline decides.
			art(at(5), a2a.NewDataPart(map[string]any{"id": "exec-1", "name": "command_execution",
				"response": map[string]any{"isError": true, "result": map[string]any{"exitCode": float64(1), "output": "cat: no such file\n"}}})),
			art(at(0.1), a2a.NewTextPart("I")),
			art(at(0.2), a2a.NewTextPart("’ll")),
			art(at(0.3), a2a.NewTextPart(" inspect")),
			art(at(4), a2a.NewDataPart(map[string]any{"id": "exec-1", "args": map[string]any{"command": "cat /data/codex/AGENTS.md", "cwd": "/data/workspace"}})),
			art(at(6), a2a.NewTextPart("Found")),
			art(at(6.1), a2a.NewTextPart(" it.")),
			art(at(7), a2a.NewDataPart(map[string]any{"name": "submit_changes", "arguments": map[string]any{"run_token": "tok", "bundle": bundle}})),
		},
	}
	got := string(renderTranscript([]*a2a.Task{task}))

	for _, want := range []string{
		"## Turn 1 (task task-1, TASK_STATE_COMPLETED)",
		"### user\n\nTicket: add --upper",
		"I’ll inspect\n",
		"$ cat /data/codex/AGENTS.md\n",
		"← exit 1\ncat: no such file\n",
		"Found it.\n",
		"→ submit_changes ",
		"[5000 characters]",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("transcript lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, bundle) {
		t.Error("the whole bundle is in the transcript")
	}
	// The story reads in time order even though the artifacts were listed out of it.
	order := []string{"I’ll inspect", "$ cat /data/codex/AGENTS.md", "← exit 1", "Found it.", "→ submit_changes"}
	last := -1
	for _, s := range order {
		i := strings.Index(got, s)
		if i < last {
			t.Errorf("%q is out of order in:\n%s", s, got)
		}
		last = i
	}
}

func TestTranscriptClipsLongToolOutputKeepingHeadAndTail(t *testing.T) {
	out := strings.Repeat("a", 4000) + "THE-END"
	task := &a2a.Task{ID: "t", Artifacts: []*a2a.Artifact{
		art(time.Now(), a2a.NewDataPart(map[string]any{"response": map[string]any{"result": map[string]any{"exitCode": float64(0), "output": out}}})),
	}}
	got := string(renderTranscript([]*a2a.Task{task}))
	if !strings.Contains(got, "THE-END") || !strings.Contains(got, "characters left out") || len(got) > 4000 {
		t.Errorf("clipped output wrong (len %d):\n%.300s", len(got), got)
	}
}

func TestTranscriptKeepsListedOrderWhenThereIsNoTimeline(t *testing.T) {
	task := &a2a.Task{ID: "t", Artifacts: []*a2a.Artifact{
		{Parts: a2a.ContentParts{a2a.NewTextPart("one ")}},
		{Parts: a2a.ContentParts{a2a.NewTextPart("two")}},
	}}
	if got := string(renderTranscript([]*a2a.Task{task})); !strings.Contains(got, "one two") {
		t.Errorf("transcript = %q", got)
	}
}
