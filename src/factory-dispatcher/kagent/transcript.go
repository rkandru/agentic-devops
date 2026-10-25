package kagent

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
)

const (
	// timelineKey orders a Task's artifacts: kagent streams the Coder's output
	// as one artifact per fragment or tool event, stamped with where it falls.
	timelineKey = "kagent.dev/a2a/timeline-position"
	// maxToolOutput bounds a tool result in the transcript: the head and the tail are kept.
	maxToolOutput  = 3000
	toolOutputTail = 600
	// maxJSONString bounds a string inside a tool call's arguments, such as a
	// base64 git bundle.
	maxJSONString = 200
)

// renderTranscript turns a Session's Tasks into readable text: for each Turn,
// the instruction, then what the Coder said and did in order. The Coder's
// words arrive as many tiny artifacts, which are joined back into paragraphs,
// and its tool calls and their results are shown on their own lines.
func renderTranscript(tasks []*a2a.Task) []byte {
	var b strings.Builder
	for i, t := range tasks {
		fmt.Fprintf(&b, "## Turn %d (task %s, %s)\n\n", i+1, t.ID, t.Status.State)
		for _, m := range t.History {
			fmt.Fprintf(&b, "### %s\n\n%s\n\n", strings.ToLower(strings.TrimPrefix(string(m.Role), "ROLE_")), partsText(m.Parts))
		}
		writeTimeline(&b, t.Artifacts)
		if why := messageText(t.Status.Message); why != "" {
			fmt.Fprintf(&b, "### status\n\n%s\n\n", why)
		}
	}
	return []byte(b.String())
}

func writeTimeline(b *strings.Builder, artifacts []*a2a.Artifact) {
	ordered := slices.Clone(artifacts)
	slices.SortStableFunc(ordered, func(x, y *a2a.Artifact) int {
		tx, ty := timelinePosition(x), timelinePosition(y)
		if tx.IsZero() || ty.IsZero() {
			return 0 // no position to go by: keep the order given
		}
		return tx.Compare(ty)
	})
	if len(ordered) > 0 {
		b.WriteString("### agent\n\n")
	}
	var prose strings.Builder // text fragments waiting to be written as one paragraph
	flush := func() {
		if s := strings.TrimSpace(prose.String()); s != "" {
			b.WriteString(s + "\n\n")
		}
		prose.Reset()
	}
	for _, a := range ordered {
		for _, p := range a.Parts {
			if text := p.Text(); text != "" {
				prose.WriteString(text)
				continue
			}
			if data := p.Data(); data != nil {
				flush()
				b.WriteString(describeToolEvent(data) + "\n\n")
			}
		}
	}
	flush()
}

func timelinePosition(a *a2a.Artifact) time.Time {
	s, _ := a.Metadata[timelineKey].(string)
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

// describeToolEvent shows one tool call or tool result. A call carries args
// (or arguments); a result carries a response. Anything else is shown as it is.
func describeToolEvent(data any) string {
	m, ok := data.(map[string]any)
	if !ok {
		return "· " + shortJSON(data)
	}
	name, _ := m["name"].(string)
	if args, ok := firstOf(m, "args", "arguments"); ok {
		if am, ok := args.(map[string]any); ok {
			if cmd, ok := am["command"].(string); ok && len(am) <= 2 {
				return "$ " + cmd
			}
		}
		return fmt.Sprintf("→ %s %s", name, shortJSON(args))
	}
	if resp, ok := m["response"]; ok {
		return "← " + describeResult(resp)
	}
	return "· " + shortJSON(data)
}

func firstOf(m map[string]any, keys ...string) (any, bool) {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			return v, true
		}
	}
	return nil, false
}

// describeResult shows a command result as its exit code and output, and any
// other result as JSON.
func describeResult(resp any) string {
	rm, ok := resp.(map[string]any)
	if !ok {
		return shortJSON(resp)
	}
	failed, _ := rm["isError"].(bool)
	res, ok := rm["result"].(map[string]any)
	if !ok {
		return shortJSON(resp)
	}
	output, hasOutput := res["output"].(string)
	var head string
	if code, ok := res["exitCode"].(float64); ok {
		head = fmt.Sprintf("exit %d", int(code))
	} else if failed {
		head = "error"
	} else {
		head = "ok"
	}
	if !hasOutput {
		return head + " " + shortJSON(res)
	}
	return head + "\n" + clip(strings.TrimRight(output, "\n"))
}

// clip keeps the head and the tail of long tool output.
func clip(s string) string {
	if len(s) <= maxToolOutput {
		return s
	}
	cut := len(s) - (maxToolOutput - toolOutputTail) - toolOutputTail
	return s[:maxToolOutput-toolOutputTail] + fmt.Sprintf("\n… [%d characters left out] …\n", cut) + s[len(s)-toolOutputTail:]
}

// shortJSON renders v as JSON with long strings cut, so a base64 bundle or a
// pasted file does not fill the transcript.
func shortJSON(v any) string {
	out, err := json.Marshal(shorten(v))
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(out)
}

func shorten(v any) any {
	switch x := v.(type) {
	case string:
		if len(x) > maxJSONString {
			return fmt.Sprintf("%s… [%d characters]", x[:maxJSONString], len(x))
		}
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = shorten(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = shorten(e)
		}
		return out
	}
	return v
}
