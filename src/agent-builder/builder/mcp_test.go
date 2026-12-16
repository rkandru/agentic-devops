package builder

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type headerTransport struct {
	header, value string
}

func (h headerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if h.header != "" {
		r.Header.Set(h.header, h.value)
	}
	return http.DefaultTransport.RoundTrip(r)
}

func connect(t *testing.T, url string, rt http.RoundTripper) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: url, HTTPClient: &http.Client{Transport: rt}, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func call(t *testing.T, cs *mcp.ClientSession, name string, args any) (*mcp.CallToolResult, map[string]any) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if res.StructuredContent != nil {
		b, _ := json.Marshal(res.StructuredContent)
		json.Unmarshal(b, &out)
	}
	return res, out
}

func text(res *mcp.CallToolResult) string {
	var parts []string
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			parts = append(parts, tc.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func TestMCPTools(t *testing.T) {
	f := newFixture(t)
	srv := httptest.NewServer(f.b.Handler("X-Platform-User"))
	t.Cleanup(srv.Close) // after the sessions' own cleanups close them
	cs := connect(t, srv.URL, http.DefaultTransport)

	tools, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tl := range tools.Tools {
		names = append(names, tl.Name)
		if tl.Name != "open_pr" && (tl.Annotations == nil || !tl.Annotations.ReadOnlyHint) {
			t.Errorf("%s is not marked read-only", tl.Name)
		}
	}
	sort.Strings(names)
	if got := strings.Join(names, " "); got != "draft_agent_spec get_agent_spec list_catalog open_pr validate" {
		t.Errorf("tools = %s", got)
	}

	res, out := call(t, cs, "list_catalog", map[string]any{})
	if res.IsError || len(out["mcp_servers"].([]any)) != 2 {
		t.Errorf("list_catalog: %s", text(res))
	}
	res, out = call(t, cs, "get_agent_spec", map[string]any{"team": "demo", "agent": "hello"})
	if res.IsError || out["base_sha"] == "" {
		t.Errorf("get_agent_spec: %s", text(res))
	}
	res, out = call(t, cs, "draft_agent_spec", map[string]any{
		"team": "ci", "agent": "jenkins-triage", "description": "Summarises failed Jenkins builds",
		"tools": []any{map[string]any{"server": "jenkins-mcp", "allow": []string{"get_build", "get_build_log"}}},
	})
	if res.IsError {
		t.Fatalf("draft: %s", text(res))
	}
	spec := out["spec_json"].(string)
	res, out = call(t, cs, "validate", map[string]any{"team": "ci", "agent": "jenkins-triage", "spec_json": spec, "prompt": jenkinsPrompt})
	if res.IsError || out["valid"] != true || out["tier"] != "low-risk" {
		t.Errorf("validate: %s", text(res))
	}

	// open_pr: the header names the requester; the call reaches the dispatcher.
	hcs := connect(t, srv.URL, headerTransport{"X-Platform-User", "jdoe"})
	res, out = call(t, hcs, "open_pr", map[string]any{"team": "ci", "agent": "jenkins-triage", "spec_json": spec, "prompt": jenkinsPrompt})
	if res.IsError || out["requester"] != "user:default/jdoe" || f.d.calls[0]["requester"] != "user:default/jdoe" {
		t.Errorf("open_pr: %s %v", text(res), f.d.calls)
	}

	// Without a credential the tool fails with the reason, as a tool error.
	f.d.err = ErrNoCredential
	res, _ = call(t, cs, "open_pr", map[string]any{"team": "ci", "agent": "jenkins-triage", "spec_json": spec, "prompt": jenkinsPrompt, "requester": "user:default/jdoe"})
	if !res.IsError || !strings.Contains(text(res), "no GitHub credential") {
		t.Errorf("open_pr without credential: %v %s", res.IsError, text(res))
	}
}
