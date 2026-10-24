package dispatchertest

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ToolClient is the Coder's end of the factory tools: a real MCP client over
// streamable HTTP.
type ToolClient struct{ session *mcp.ClientSession }

// ConnectTools opens an MCP session to the factory tools at url.
func ConnectTools(ctx context.Context, url string) (*ToolClient, error) {
	client := mcp.NewClient(&mcp.Implementation{Name: "scripted-coder", Version: "test"}, nil)
	s, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: url}, nil)
	if err != nil {
		return nil, err
	}
	return &ToolClient{session: s}, nil
}

// Close ends the MCP session.
func (c *ToolClient) Close() { _ = c.session.Close() }

// ToolResult is what a tool call came back with.
type ToolResult struct {
	// Error is the tool's error text, empty on success.
	Error string
	// Fields is the tool's structured output.
	Fields map[string]any
}

// SubmitChanges calls submit_changes.
func (c *ToolClient) SubmitChanges(ctx context.Context, token, base string, bundle []byte) (ToolResult, error) {
	return c.call(ctx, "submit_changes", map[string]any{
		"run_token":   token,
		"base_commit": base,
		"bundle":      base64.StdEncoding.EncodeToString(bundle),
	})
}

// ReportResult calls report_result with arbitrary arguments, so tests can send
// invalid ones.
func (c *ToolClient) ReportResult(ctx context.Context, args map[string]any) (ToolResult, error) {
	return c.call(ctx, "report_result", args)
}

func (c *ToolClient) call(ctx context.Context, name string, args map[string]any) (ToolResult, error) {
	res, err := c.session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		// Argument errors caught by the tool's input schema are protocol errors.
		return ToolResult{Error: err.Error()}, nil
	}
	out := ToolResult{}
	if res.IsError {
		var texts []string
		for _, c := range res.Content {
			if t, ok := c.(*mcp.TextContent); ok {
				texts = append(texts, t.Text)
			}
		}
		out.Error = strings.Join(texts, "\n")
		return out, nil
	}
	if res.StructuredContent != nil {
		raw, err := json.Marshal(res.StructuredContent)
		if err != nil {
			return out, fmt.Errorf("structured output: %w", err)
		}
		if err := json.Unmarshal(raw, &out.Fields); err != nil {
			return out, err
		}
	}
	return out, nil
}

// ToolNames lists the tools the Coder can see.
func (c *ToolClient) ToolNames(ctx context.Context) ([]string, error) {
	var names []string
	for t, err := range c.session.Tools(ctx, nil) {
		if err != nil {
			return nil, err
		}
		names = append(names, t.Name)
	}
	sort.Strings(names)
	return names, nil
}
