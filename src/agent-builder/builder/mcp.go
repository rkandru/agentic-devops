package builder

import (
	"context"
	"log"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// maxRequestBytes caps one MCP request (an Agent Spec and a prompt).
const maxRequestBytes = 1 << 20

// value turns a tool's pointer result into the value the SDK marshals.
func value[T any](v *T, err error) (*mcp.CallToolResult, T, error) {
	var zero T
	if err != nil || v == nil {
		return nil, zero, err
	}
	return nil, *v, nil
}

// Handler serves the builder's tools as an MCP server over streamable HTTP.
// requesterHeader, when set, names an HTTP header a trusted proxy in front of
// the server sets to the caller's user (agentgateway, once caller identity
// exists); its value then wins over the requester argument.
func (b *Builder) Handler(requesterHeader string) http.Handler {
	server := mcp.NewServer(&mcp.Implementation{Name: "agent-builder", Version: "0.1.0"}, nil)
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}

	mcp.AddTool(server, &mcp.Tool{
		Name: "list_catalog",
		Description: "List everything an Agent Spec may use: Catalog MCP servers with each tool tagged read or write, " +
			"external services, runtimes, central skills and their versions, allowlisted external skill repos, and registered teams " +
			"with their budget caps. Call this first; only names it returns exist.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, CatalogView, error) {
		return value(b.ListCatalog(ctx))
	})

	mcp.AddTool(server, &mcp.Tool{
		Name: "get_agent_spec",
		Description: "Read an existing agent's Agent Spec and prompt from the repo, with base_sha (the git blob SHA of its agent.yaml). " +
			"Use it before editing or deleting an agent, and pass base_sha to validate and open_pr.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in struct {
		Team  string `json:"team" jsonschema:"the owning team"`
		Agent string `json:"agent" jsonschema:"the agent's name"`
	}) (*mcp.CallToolResult, AgentSpecView, error) {
		return value(b.GetAgentSpec(ctx, in.Team, in.Agent))
	})

	mcp.AddTool(server, &mcp.Tool{
		Name: "draft_agent_spec",
		Description: "Build an Agent Spec (JSON) from structured fields. It writes nothing and checks nothing against the Catalog: " +
			"call validate next. Leave model out for the platform default model.",
		Annotations: readOnly,
	}, func(_ context.Context, _ *mcp.CallToolRequest, in DraftInput) (*mcp.CallToolResult, DraftOutput, error) {
		return value(b.Draft(in))
	})

	mcp.AddTool(server, &mcp.Tool{
		Name: "validate",
		Description: "Check an Agent Spec and prompt exactly as CI will (agentspec validate against the live Catalog) and compute its Risk Tier: " +
			"low-risk (auto-merges on green CI) or needs-platform-review, with the reasons. Writes nothing. " +
			"For update and delete pass base_sha from get_agent_spec. Show the tier and reasons to the person before open_pr.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in ValidateInput) (*mcp.CallToolResult, ValidateOutput, error) {
		return value(b.Validate(ctx, in))
	})

	mcp.AddTool(server, &mcp.Tool{
		Name: "open_pr",
		Description: "Open the pull request for a create, update or delete by dispatching the Agent PR Workflow, the only way the builder writes anything. " +
			"It validates again and refuses an invalid spec. Only call it after the person has seen the validate result (tier and reasons) and said yes. " +
			"requester is the person asking, as user:default/<name>.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(false), OpenWorldHint: ptr(true)},
	}, func(ctx context.Context, req *mcp.CallToolRequest, in OpenPRInput) (*mcp.CallToolResult, OpenPROutput, error) {
		trusted := ""
		if requesterHeader != "" && req.Extra != nil && req.Extra.Header != nil {
			if h := strings.TrimSpace(req.Extra.Header.Get(requesterHeader)); h != "" {
				trusted = h
				if !strings.HasPrefix(strings.ToLower(h), "user:") {
					trusted = "user:default/" + h
				}
			}
		}
		v, err := b.OpenPR(ctx, in, trusted)
		requester := in.Requester
		if trusted != "" {
			requester = trusted
		}
		if err != nil {
			log.Printf("open_pr refused: op=%q agent=%s/%s requester=%q trusted=%t: %v", in.Op, in.Team, in.Agent, requester, trusted != "", err)
		} else {
			log.Printf("open_pr dispatched: op=%s agent=%s requester=%q trusted=%t tier=%s dry_run=%t", v.Op, v.Agent, v.Requester, trusted != "", v.Tier, v.DryRun)
		}
		return value(v, err)
	})

	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxRequestBytes)
		h.ServeHTTP(w, r)
	})
}

func ptr[T any](v T) *T { return &v }
