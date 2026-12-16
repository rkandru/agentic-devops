// Package builder is the agent-builder: the Agent Onboarding tools (list the
// Catalog, read an agent, draft, validate, open the PR) over the same agentspec
// packages CI and the Agent PR Workflow use, so no front door can disagree.
// Its only write is dispatching the Agent PR Workflow.
package builder

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/rkandru/agentic-devops/src/agentspec/spec"
	"github.com/rkandru/agentic-devops/src/agentspec/specwrite"
	"github.com/rkandru/agentic-devops/src/agentspec/tier"
)

// Dispatcher starts the Agent PR Workflow with these inputs.
type Dispatcher interface {
	Dispatch(ctx context.Context, inputs map[string]string) error
}

// Builder serves the tools.
type Builder struct {
	Source     Source
	Dispatcher Dispatcher
	Repo       string // owner/name, for links
	Workflow   string // the Agent PR Workflow's file name
	WorkDir    string // scratch space for validation
}

// requesterRE is the workflow's own check (scripts/agent-pr/agent-pr.sh REQUESTER_RE).
var requesterRE = regexp.MustCompile(`^[Uu]ser:([a-z0-9]([-a-z0-9]*[a-z0-9])?/)?[A-Za-z0-9]([-A-Za-z0-9._]*[A-Za-z0-9])?$`)

// ---- list_catalog

type CatalogTool struct {
	Name   string `json:"name"`
	Access string `json:"access"`
}

type CatalogMcpServer struct {
	Name        string        `json:"name"`
	Description string        `json:"description"`
	Tools       []CatalogTool `json:"tools"`
}

type CatalogExternal struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Origin      string `json:"origin"`
	Access      string `json:"access"`
}

type CatalogRuntime struct {
	Name           string `json:"name"`
	Description    string `json:"description"`
	HarnessType    string `json:"harness_type"`
	RequiresReview bool   `json:"requires_review"`
}

type CatalogSkill struct {
	Name     string   `json:"name"`
	Versions []string `json:"versions"`
}

type CatalogTeam struct {
	Name         string  `json:"name"`
	BudgetCapUsd float64 `json:"budget_cap_usd"`
	KeyPath      string  `json:"key_path"` // where a team's own model key goes (model.keyRef prefix)
}

type CatalogView struct {
	Branch              string             `json:"branch"`
	Commit              string             `json:"commit,omitempty"`
	McpServers          []CatalogMcpServer `json:"mcp_servers"`
	ExternalServices    []CatalogExternal  `json:"external_services"`
	Runtimes            []CatalogRuntime   `json:"runtimes"`
	CentralSkills       []CatalogSkill     `json:"central_skills"`
	SkillSources        []string           `json:"external_skill_sources"`
	Teams               []CatalogTeam      `json:"teams"`
	DefaultBudgetCapUsd float64            `json:"default_budget_cap_usd"`
	Notes               []string           `json:"notes"`
}

// ListCatalog returns everything an Agent Spec may refer to.
func (b *Builder) ListCatalog(ctx context.Context) (*CatalogView, error) {
	snap, err := b.Source.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	c := snap.Catalog
	v := &CatalogView{
		Branch: snap.Branch, Commit: snap.Commit,
		McpServers: []CatalogMcpServer{}, ExternalServices: []CatalogExternal{}, Runtimes: []CatalogRuntime{},
		CentralSkills: []CatalogSkill{}, SkillSources: []string{}, Teams: []CatalogTeam{},
		DefaultBudgetCapUsd: c.Policy.DefaultBudgetCapUsd,
		Notes: []string{
			"Use only these names. A tool, server, external service, runtime, skill or team not listed here does not exist.",
			"Low-risk (auto-merge) needs: only read tools and read external services, the default model or a key under the team's key_path, a budget within the cap, a non-byo runtime and no unapproved external skill.",
			"Leave model out to use the platform default model.",
		},
	}
	for _, n := range sortedKeys(c.McpServers) {
		s := c.McpServers[n]
		tools := make([]CatalogTool, 0, len(s.Spec.Tools))
		for _, t := range s.Spec.Tools {
			tools = append(tools, CatalogTool{t.Name, t.Access})
		}
		v.McpServers = append(v.McpServers, CatalogMcpServer{n, s.Spec.Description, tools})
	}
	for _, n := range sortedKeys(c.ExternalServices) {
		e := c.ExternalServices[n]
		v.ExternalServices = append(v.ExternalServices, CatalogExternal{n, e.Spec.Description, e.Spec.Origin, e.Spec.Access})
	}
	for _, n := range sortedKeys(c.Runtimes) {
		r := c.Runtimes[n]
		v.Runtimes = append(v.Runtimes, CatalogRuntime{n, r.Spec.Description, r.Spec.HarnessType, r.Spec.RequiresReview})
	}
	for _, n := range sortedKeys(c.Skills.Skills) {
		v.CentralSkills = append(v.CentralSkills, CatalogSkill{n, sortedKeys(c.Skills.Skills[n])})
	}
	for _, s := range c.SkillSources {
		v.SkillSources = append(v.SkillSources, s.URL)
	}
	for _, n := range sortedKeys(c.Teams) {
		t := c.Teams[n]
		capUsd := t.BudgetCapUsd
		if capUsd <= 0 {
			capUsd = c.Policy.DefaultBudgetCapUsd
		}
		v.Teams = append(v.Teams, CatalogTeam{n, capUsd, "agents/" + n + "/"})
	}
	return v, nil
}

// ---- get_agent_spec

type AgentSpecView struct {
	Team     string `json:"team"`
	Agent    string `json:"agent"`
	Path     string `json:"path"`
	Branch   string `json:"branch"`
	Commit   string `json:"commit,omitempty"`
	BaseSHA  string `json:"base_sha"` // git blob SHA of agent.yaml: pass it to open_pr for update and delete
	SpecYAML string `json:"spec_yaml"`
	SpecJSON string `json:"spec_json"` // the same Agent Spec as JSON, ready to edit and pass back
	Prompt   string `json:"prompt"`
}

// GetAgentSpec reads an existing agent at the configured branch.
func (b *Builder) GetAgentSpec(ctx context.Context, team, agent string) (*AgentSpecView, error) {
	if err := checkNames(team, agent); err != nil {
		return nil, err
	}
	snap, err := b.Source.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	rel := path.Join("agents", team, agent, "agent.yaml")
	raw, err := os.ReadFile(filepath.Join(snap.Dir, filepath.FromSlash(rel)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("agent %s/%s does not exist on branch %s (no %s)", team, agent, snap.Branch, rel)
	}
	if err != nil {
		return nil, err
	}
	f, err := spec.Parse(rel, raw)
	if err != nil {
		return nil, err
	}
	js, err := json.Marshal(f.Raw)
	if err != nil {
		return nil, err
	}
	v := &AgentSpecView{
		Team: team, Agent: agent, Path: rel, Branch: snap.Branch, Commit: snap.Commit,
		BaseSHA: specwrite.BlobSHA(raw), SpecYAML: string(raw), SpecJSON: string(js),
	}
	if p := f.Spec.Spec.Prompt; p != "" && filepath.IsLocal(p) && !strings.ContainsAny(p, `/\`) {
		if text, err := os.ReadFile(filepath.Join(snap.Dir, "agents", team, agent, p)); err == nil {
			v.Prompt = string(text)
		}
	}
	return v, nil
}

// ---- draft_agent_spec

type DraftTools struct {
	Server string   `json:"server" jsonschema:"a Catalog MCP server name"`
	Allow  []string `json:"allow" jsonschema:"the tools this agent may call on that server, by name (no 'all tools')"`
}

type DraftSkill struct {
	Name    string `json:"name" jsonschema:"a central skill name from list_catalog"`
	Version string `json:"version" jsonschema:"one of that skill's versions"`
}

type DraftModel struct {
	Provider string `json:"provider" jsonschema:"model provider, e.g. anthropic or openai"`
	Name     string `json:"name" jsonschema:"model name"`
	KeyRef   string `json:"key_ref" jsonschema:"OpenBao/Vault path of the team's own key, under agents/<team>/"`
}

type DraftInput struct {
	Team             string       `json:"team" jsonschema:"the owning team, registered in the Catalog"`
	Agent            string       `json:"agent" jsonschema:"the agent's name: lowercase letters, digits and '-'"`
	Description      string       `json:"description" jsonschema:"one line saying what the agent does"`
	Runtime          string       `json:"runtime,omitempty" jsonschema:"a Catalog runtime (default kagent)"`
	Model            *DraftModel  `json:"model,omitempty" jsonschema:"leave out to use the platform default model"`
	Skills           []DraftSkill `json:"skills,omitempty" jsonschema:"central skills"`
	Tools            []DraftTools `json:"tools,omitempty" jsonschema:"MCP tool allowlists, one entry per server"`
	ExternalServices []string     `json:"external_services,omitempty" jsonschema:"Catalog external services"`
	MonthlyBudgetUsd *float64     `json:"monthly_budget_usd,omitempty" jsonschema:"declared monthly budget in USD"`
	SmokePrompt      string       `json:"smoke_prompt,omitempty" jsonschema:"a prompt the post-deploy smoke check sends"`
}

type DraftOutput struct {
	SpecJSON string `json:"spec_json"`
	Next     string `json:"next"`
}

// Draft builds an Agent Spec from structured arguments. It checks nothing
// against the Catalog and writes nothing: validate does the checking.
func (b *Builder) Draft(in DraftInput) (*DraftOutput, error) {
	if err := checkNames(in.Team, in.Agent); err != nil {
		return nil, err
	}
	runtime := in.Runtime
	if runtime == "" {
		runtime = "kagent"
	}
	s := map[string]any{"description": in.Description, "runtime": runtime}
	if m := in.Model; m != nil {
		s["model"] = omitEmpty(map[string]any{"provider": m.Provider, "name": m.Name, "keyRef": m.KeyRef})
	}
	s["prompt"] = specwrite.DefaultPrompt
	if len(in.Skills) > 0 {
		var skills []any
		for _, sk := range in.Skills {
			skills = append(skills, map[string]any{"central": map[string]any{"name": sk.Name, "version": sk.Version}})
		}
		s["skills"] = skills
	}
	if len(in.Tools) > 0 {
		var tools []any
		for _, t := range in.Tools {
			allow := t.Allow
			if allow == nil {
				allow = []string{}
			}
			tools = append(tools, map[string]any{"server": t.Server, "allow": allow})
		}
		s["tools"] = tools
	}
	if len(in.ExternalServices) > 0 {
		s["externalServices"] = in.ExternalServices
	}
	if in.MonthlyBudgetUsd != nil {
		s["limits"] = map[string]any{"monthlyBudgetUsd": *in.MonthlyBudgetUsd}
	}
	if in.SmokePrompt != "" {
		s["smoke"] = map[string]any{"prompt": in.SmokePrompt}
	}
	doc := map[string]any{
		"apiVersion": "platform.agentic/v1",
		"kind":       "Agent",
		"metadata":   map[string]any{"name": in.Agent, "team": in.Team},
		"spec":       s,
	}
	js, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	return &DraftOutput{SpecJSON: string(js), Next: "write the system prompt, then call validate with this spec_json and the prompt"}, nil
}

// ---- validate

type ValidateInput struct {
	Op       string `json:"op,omitempty" jsonschema:"create (default), update or delete"`
	Team     string `json:"team" jsonschema:"the owning team"`
	Agent    string `json:"agent" jsonschema:"the agent's name"`
	SpecJSON string `json:"spec_json,omitempty" jsonschema:"the Agent Spec as a JSON object (create, update)"`
	Prompt   string `json:"prompt,omitempty" jsonschema:"the agent's system prompt text (create, update)"`
	BaseSHA  string `json:"base_sha,omitempty" jsonschema:"update, delete: base_sha from get_agent_spec"`
}

type Reason struct {
	Rule    string `json:"rule"`
	Message string `json:"message"`
}

type ValidateOutput struct {
	Valid     bool     `json:"valid"`
	Errors    []string `json:"errors"`
	Tier      string   `json:"tier,omitempty"` // low-risk | needs-platform-review; empty when not valid
	Reasons   []Reason `json:"reasons"`        // why it needs platform review
	Checks    []string `json:"checks"`         // the low-risk rules that held
	Warnings  []string `json:"warnings"`
	AgentYAML string   `json:"agent_yaml,omitempty"` // the agent.yaml the PR would contain
	Branch    string   `json:"branch"`
	Commit    string   `json:"commit,omitempty"`
	TierNote  string   `json:"tier_note"`
}

// Validate checks a draft exactly as the Agent PR Workflow and CI will: it
// writes it with agentspec's writer into a scratch copy of the agent's folder
// (which applies the base_sha and exists/missing checks), then runs agentspec
// validate and the Risk Tier rules against the real Catalog.
func (b *Builder) Validate(ctx context.Context, in ValidateInput) (*ValidateOutput, error) {
	op := in.Op
	if op == "" {
		op = specwrite.OpCreate
	}
	snap, err := b.Source.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	out := &ValidateOutput{Errors: []string{}, Reasons: []Reason{}, Checks: []string{}, Warnings: []string{}, Branch: snap.Branch, Commit: snap.Commit,
		TierNote: "low-risk auto-merges once CI is green; needs-platform-review waits for a DevOps CODEOWNER. CI recomputes the tier on the PR."}
	if err := checkNames(in.Team, in.Agent); err != nil {
		out.Errors = append(out.Errors, err.Error())
		return out, nil
	}

	scratch, err := os.MkdirTemp(b.WorkDir, "validate-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(scratch)
	rel := path.Join("agents", in.Team, in.Agent)
	if err := copyDir(filepath.Join(snap.Dir, filepath.FromSlash(rel)), filepath.Join(scratch, filepath.FromSlash(rel))); err != nil {
		return nil, err
	}
	// The team folder itself, so create sees whether the team folder exists.
	if err := os.MkdirAll(filepath.Join(scratch, "agents", in.Team), 0o700); err != nil {
		return nil, err
	}

	_, err = specwrite.Apply(scratch, snap.Order, specwrite.Request{
		Op: op, Team: in.Team, Agent: in.Agent, SpecJSON: []byte(in.SpecJSON), Prompt: []byte(in.Prompt), BaseSHA: in.BaseSHA,
	})
	if specwrite.IsRefusal(err) {
		out.Errors = append(out.Errors, err.Error())
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	if op == specwrite.OpDelete {
		out.Valid, out.Tier = true, tier.LowRisk
		out.Checks = append(out.Checks, "deleting an agent's folder is low-risk")
		return out, nil
	}

	specFile := filepath.Join(scratch, filepath.FromSlash(rel), "agent.yaml")
	f, err := spec.Load(specFile)
	if err != nil {
		out.Errors = append(out.Errors, err.Error())
		return out, nil
	}
	yml, _ := os.ReadFile(specFile)
	out.AgentYAML = string(yml)
	for _, p := range spec.Validate(f, snap.Schema, snap.Catalog) {
		out.Errors = append(out.Errors, p.String())
	}
	if len(out.Errors) > 0 {
		return out, nil
	}
	reasons, checks, warnings := tier.Spec(&f.Spec, in.Team, snap.Catalog)
	out.Valid = true
	out.Tier = tier.LowRisk
	if len(reasons) > 0 {
		out.Tier = tier.NeedsPlatformReview
	}
	for _, r := range reasons {
		out.Reasons = append(out.Reasons, Reason{r.Rule, r.Message})
	}
	out.Checks = append(out.Checks, checks...)
	out.Warnings = append(out.Warnings, warnings...)
	return out, nil
}

// ---- open_pr

type OpenPRInput struct {
	Op        string `json:"op,omitempty" jsonschema:"create (default), update or delete"`
	Team      string `json:"team" jsonschema:"the owning team"`
	Agent     string `json:"agent" jsonschema:"the agent's name"`
	SpecJSON  string `json:"spec_json,omitempty" jsonschema:"the validated Agent Spec as a JSON object (create, update)"`
	Prompt    string `json:"prompt,omitempty" jsonschema:"the agent's system prompt text (create, update)"`
	BaseSHA   string `json:"base_sha,omitempty" jsonschema:"update, delete: base_sha from get_agent_spec"`
	Requester string `json:"requester,omitempty" jsonschema:"required: who is asking, as a Backstage user ref like user:default/jdoe (recorded in the PR; not yet authenticated)"`
	DryRun    bool   `json:"dry_run,omitempty" jsonschema:"ask the workflow to print the PR it would open and write nothing"`
}

type OpenPROutput struct {
	Dispatched bool     `json:"dispatched"`
	Op         string   `json:"op"`
	Agent      string   `json:"agent"`
	Tier       string   `json:"tier"`
	Reasons    []Reason `json:"reasons"`
	Requester  string   `json:"requester"`
	BaseBranch string   `json:"base_branch"`
	DryRun     bool     `json:"dry_run"`
	RunsURL    string   `json:"runs_url"`
	Next       string   `json:"next"`
}

// ErrNoCredential is returned by a Dispatcher with no GitHub credential.
var ErrNoCredential = errors.New("the builder has no GitHub credential yet, so it cannot open pull requests: a platform admin must run scripts/agent-builder-app-wizard.sh (docs/runbooks/agent-builder.md). Nothing was dispatched")

// OpenPR validates the request again and, only if it is valid, dispatches the
// Agent PR Workflow, the builder's one write. The workflow re-checks
// everything, including base_sha, and opens the pull request.
func (b *Builder) OpenPR(ctx context.Context, in OpenPRInput, trustedRequester string) (*OpenPROutput, error) {
	requester := in.Requester
	if trustedRequester != "" {
		if requester != "" && !strings.EqualFold(requester, trustedRequester) {
			return nil, fmt.Errorf("requester %q does not match the caller's identity %q", requester, trustedRequester)
		}
		requester = trustedRequester
	}
	if !requesterRE.MatchString(requester) || len(requester) > 200 {
		return nil, fmt.Errorf("requester must be the Backstage user entity ref of the person asking, like user:default/jdoe (got %q)", requester)
	}
	v, err := b.Validate(ctx, ValidateInput{Op: in.Op, Team: in.Team, Agent: in.Agent, SpecJSON: in.SpecJSON, Prompt: in.Prompt, BaseSHA: in.BaseSHA})
	if err != nil {
		return nil, err
	}
	if !v.Valid {
		return nil, fmt.Errorf("not dispatched: the Agent Spec does not validate. Fix these and validate again:\n- %s", strings.Join(v.Errors, "\n- "))
	}
	op := in.Op
	if op == "" {
		op = specwrite.OpCreate
	}
	inputs := map[string]string{
		"op": op, "team": in.Team, "agent": in.Agent, "requester": requester,
		"base_branch": v.Branch, "dry_run": fmt.Sprint(in.DryRun),
	}
	if op != specwrite.OpDelete {
		inputs["spec_json"], inputs["prompt"] = in.SpecJSON, in.Prompt
	}
	if op != specwrite.OpCreate {
		inputs["base_sha"] = in.BaseSHA
	}
	if err := b.Dispatcher.Dispatch(ctx, inputs); err != nil {
		return nil, err
	}
	return &OpenPROutput{
		Dispatched: true, Op: op, Agent: in.Team + "/" + in.Agent, Tier: v.Tier, Reasons: v.Reasons,
		Requester: requester, BaseBranch: v.Branch, DryRun: in.DryRun,
		RunsURL: fmt.Sprintf("https://github.com/%s/actions/workflows/%s", b.Repo, b.Workflow),
		Next:    fmt.Sprintf("the Agent PR Workflow run 'agent-pr %s %s/%s' opens the pull request in a minute; it refuses with a message in the run if anything changed meanwhile", op, in.Team, in.Agent),
	}, nil
}

// ---- helpers

func checkNames(team, agent string) error {
	if err := specwrite.CheckName("team", team); err != nil {
		return err
	}
	if err := specwrite.CheckName("agent", agent); err != nil {
		return err
	}
	if n := team + "-" + agent; len(n) > spec.MaxClusterNameLen {
		return fmt.Errorf("the cluster name %q is %d characters; <team>-<agent> must be at most %d", n, len(n), spec.MaxClusterNameLen)
	}
	return nil
}

func sortedKeys[V any](m map[string]V) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

func omitEmpty(m map[string]any) map[string]any {
	for k, v := range m {
		if v == "" {
			delete(m, k)
		}
	}
	return m
}

// copyDir copies the regular files directly in src (an agent folder has no
// subfolders) into dst. A missing src copies nothing.
func copyDir(src, dst string) error {
	entries, err := os.ReadDir(src)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return err
	}
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(src, e.Name()))
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dst, e.Name()), data, 0o600); err != nil {
			return err
		}
	}
	return nil
}
