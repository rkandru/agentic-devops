// Package tier computes the Risk Tier of a change to agents/ (spec "Risk
// Tier", ADR 0012). A change is low-risk only if every agent it touches is;
// anything the rules cannot show to be read-only and within the defaults needs
// platform review.
package tier

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/rkandru/agentic-devops/src/agentspec/catalog"
	"github.com/rkandru/agentic-devops/src/agentspec/change"
	"github.com/rkandru/agentic-devops/src/agentspec/spec"
)

// The two tiers, which are also the pull request labels.
const (
	LowRisk             = "low-risk"
	NeedsPlatformReview = "needs-platform-review"
)

// Rule names, stable for machines (the JSON output).
const (
	RuleWriteTool        = "write-tool"
	RuleWriteExternal    = "write-external-service"
	RuleForeignKeyRef    = "foreign-key-ref"
	RuleOverBudget       = "over-budget"
	RuleReviewRuntime    = "byo-runtime"
	RuleUnapprovedSkill  = "unapproved-external-skill"
	RuleUnknown          = "not-in-catalog"
	RuleUnregisteredTeam = "unregistered-team"
	RuleUnreadable       = "unreadable-spec"
	RulePathGuard        = "path-guard"
	RuleNoAgent          = "no-agent-folder"
)

// Reason is one rule a change breaks, which makes it needs-platform-review.
type Reason struct {
	Agent   string `json:"agent,omitempty"` // <team>-<agent>; empty for the change as a whole
	Rule    string `json:"rule"`
	Message string `json:"message"`
}

func (r Reason) String() string {
	if r.Agent == "" {
		return r.Message
	}
	return r.Agent + ": " + r.Message
}

// Agent is the tier of one agent folder the change touches.
type Agent struct {
	change.Agent
	ClusterName string `json:"name"`
	// Op is "delete" when agent.yaml is gone after the change, else "apply".
	Op   string `json:"op"`
	Tier string `json:"tier"`
	// Owner is the team's githubTeam from catalog/teams.yaml (a user or
	// org/team slug); empty for an unregistered team.
	Owner   string   `json:"owner,omitempty"`
	Reasons []Reason `json:"reasons"`
	// Checks say why each low-risk rule held, for the PR comment.
	Checks []string `json:"checks"`
	// Warnings never change the tier (see GitSkillsLoad).
	Warnings []string `json:"warnings"`
}

// Result is the tier of the whole change.
type Result struct {
	Tier    string   `json:"tier"`
	Agents  []Agent  `json:"agents"`
	Reasons []Reason `json:"reasons"` // every reason, the change's own and each agent's
	Owners  []string `json:"owners"`  // the distinct owners of the touched teams
}

// GitSkillsLoad is false while kagent (1.0.0-alpha16) fetches git skills inside
// the agent's golden runtime, which has no network, so any git skill makes the
// Agent fail (contracts.md, ticket 02). It is a platform defect, not a risk, so
// it adds a warning, not a reason: an unapproved commit already needs review,
// and DevOps approving a commit sees the warning on the pull request.
const GitSkillsLoad = false

// GitSkillWarning is the warning for one git skill while GitSkillsLoad is false.
func GitSkillWarning(at, url string) string {
	return fmt.Sprintf("%s: git skill %s cannot load on kagent 1.0.0-alpha16 (git skills are fetched inside the agent's runtime, which has no network), so the Agent will not become Ready; use a central skill", at, url)
}

// Evaluate computes the tier of the change set, reading each touched agent's
// files under repo as they are after the change.
func Evaluate(repo string, cat *catalog.Catalog, set change.Set) Result {
	var res Result
	for _, p := range set.Guard() {
		res.Reasons = append(res.Reasons, Reason{Rule: RulePathGuard, Message: p})
	}
	if len(set.Agents) == 0 {
		res.Reasons = append(res.Reasons, Reason{Rule: RuleNoAgent, Message: "the change touches no agent folder agents/<team>/<agent>/, so it is not an agent change"})
	}
	owners := map[string]bool{}
	for _, a := range set.Agents {
		ar := evaluateFolder(repo, cat, a)
		if ar.Owner != "" && !owners[ar.Owner] {
			owners[ar.Owner] = true
			res.Owners = append(res.Owners, ar.Owner)
		}
		res.Reasons = append(res.Reasons, ar.Reasons...)
		res.Agents = append(res.Agents, ar)
	}
	sort.Strings(res.Owners)
	res.Tier = LowRisk
	if len(res.Reasons) > 0 {
		res.Tier = NeedsPlatformReview
	}
	if res.Agents == nil {
		res.Agents = []Agent{}
	}
	if res.Reasons == nil {
		res.Reasons = []Reason{}
	}
	if res.Owners == nil {
		res.Owners = []string{}
	}
	return res
}

func evaluateFolder(repo string, cat *catalog.Catalog, a change.Agent) Agent {
	ar := Agent{Agent: a, ClusterName: a.ClusterName(), Op: "apply", Reasons: []Reason{}, Checks: []string{}, Warnings: []string{}}
	team, registered := cat.Teams[a.Team]
	if registered {
		ar.Owner = team.GithubTeam
	} else {
		ar.Reasons = append(ar.Reasons, Reason{ar.ClusterName, RuleUnregisteredTeam,
			fmt.Sprintf("team %q is not registered in catalog/teams.yaml, so its folder has no owner but DevOps", a.Team)})
	}
	path := filepath.Join(repo, filepath.FromSlash(a.Dir()), "agent.yaml")
	f, err := spec.Load(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		ar.Op = "delete"
		ar.Checks = append(ar.Checks, "deletes the agent (agent.yaml is removed)")
	case err != nil:
		ar.Reasons = append(ar.Reasons, Reason{ar.ClusterName, RuleUnreadable, fmt.Sprintf("cannot read %s/agent.yaml: %v", a.Dir(), trimPath(err, path))})
	default:
		r, checks, warnings := Spec(&f.Spec, a.Team, cat)
		for _, m := range r {
			m.Agent = ar.ClusterName
			ar.Reasons = append(ar.Reasons, m)
		}
		ar.Checks = append(ar.Checks, checks...)
		ar.Warnings = append(ar.Warnings, warnings...)
	}
	ar.Tier = LowRisk
	if len(ar.Reasons) > 0 {
		ar.Tier = NeedsPlatformReview
	}
	return ar
}

func trimPath(err error, path string) string {
	return strings.TrimPrefix(strings.TrimPrefix(err.Error(), path), ": ")
}

// Spec applies the Risk Tier rules to one Agent Spec of team. It returns the
// broken rules (none means low-risk), what held, and warnings.
func Spec(s *spec.Spec, team string, cat *catalog.Catalog) (reasons []Reason, checks, warnings []string) {
	add := func(rule, format string, args ...any) {
		reasons = append(reasons, Reason{Rule: rule, Message: fmt.Sprintf(format, args...)})
	}
	if s.Metadata.Team != "" && s.Metadata.Team != team {
		add(RuleUnregisteredTeam, "metadata.team %q is not the folder's team %q", s.Metadata.Team, team)
	}

	// Tools: every allowed tool is tagged read in the Catalog.
	before, nTools := len(reasons), 0
	for _, t := range s.Spec.Tools {
		srv, ok := cat.McpServers[t.Server]
		if !ok {
			add(RuleUnknown, "MCP server %q is not in the Catalog, so its tools cannot be shown to be read-only", t.Server)
			continue
		}
		for _, name := range t.Allow {
			tool, ok := srv.Tool(name)
			switch {
			case !ok:
				add(RuleUnknown, "tool %q is not on MCP server %s in the Catalog", name, t.Server)
			case tool.Access != "read":
				add(RuleWriteTool, "tool %s on %s is tagged %q in the Catalog (only read tools are low-risk)", name, t.Server, tool.Access)
			default:
				nTools++
			}
		}
	}
	if len(reasons) == before {
		checks = append(checks, fmt.Sprintf("%d MCP tool(s), all tagged read", nTools))
	}

	// External services: every one is tagged read.
	before, nExt := len(reasons), 0
	for _, e := range s.Spec.External {
		svc, ok := cat.ExternalServices[e]
		switch {
		case !ok:
			add(RuleUnknown, "external service %q is not in the Catalog", e)
		case svc.Spec.Access != "read":
			add(RuleWriteExternal, "external service %s is tagged %q in the Catalog (only read services are low-risk)", e, svc.Spec.Access)
		default:
			nExt++
		}
	}
	if len(reasons) == before {
		checks = append(checks, fmt.Sprintf("%d external service(s), all tagged read", nExt))
	}

	// Model: the default, or a key under the team's own path.
	switch m := s.Spec.Model; {
	case m == nil:
		checks = append(checks, "the platform default model")
	case !spec.KeyUnderTeam(m.KeyRef, team):
		add(RuleForeignKeyRef, "model.keyRef %q is outside the team's path agents/%s/", m.KeyRef, team)
	default:
		checks = append(checks, fmt.Sprintf("the team's own model key (%s)", m.KeyRef))
	}

	// Budget: at most the team's cap, or the default cap. An Agent Spec with no
	// declared budget is within the defaults (budgets are not enforced in v1).
	limit := cat.Policy.DefaultBudgetCapUsd
	capFrom := "catalog/policy.yaml defaultBudgetCapUsd"
	if t, ok := cat.Teams[team]; ok && t.BudgetCapUsd > 0 {
		limit, capFrom = t.BudgetCapUsd, "team "+team+"'s budgetCapUsd"
	}
	switch b := s.Spec.Limits.MonthlyBudgetUsd; {
	case b == nil:
		checks = append(checks, "no monthly budget declared")
	case *b > limit:
		add(RuleOverBudget, "monthlyBudgetUsd %s is over the cap of %s (%s)", money(*b), money(limit), capFrom)
	default:
		checks = append(checks, fmt.Sprintf("monthly budget %s within the cap of %s", money(*b), money(limit)))
	}

	// Runtime: not byo, nor any runtime the Catalog marks for review.
	switch rt, ok := cat.Runtimes[s.Spec.Runtime]; {
	case s.Spec.Runtime == "byo" || (ok && (rt.Spec.HarnessType == "byo" || rt.Spec.RequiresReview)):
		add(RuleReviewRuntime, "runtime %q is a bring-your-own runtime, which always needs platform review", s.Spec.Runtime)
	case !ok:
		add(RuleUnknown, "runtime %q is not in the Catalog", s.Spec.Runtime)
	default:
		checks = append(checks, fmt.Sprintf("shared runtime %s", s.Spec.Runtime))
	}

	// External skills: the source and commit were approved before.
	for i, sk := range s.Spec.Skills {
		if sk.Git == nil {
			continue
		}
		at := fmt.Sprintf("spec.skills[%d]", i)
		src, ok := cat.SkillSource(sk.Git.URL)
		switch {
		case !ok:
			add(RuleUnapprovedSkill, "%s: skill repo %s is not on catalog/skill-sources.yaml", at, sk.Git.URL)
		case !contains(src.ApprovedCommits, sk.Git.Commit):
			add(RuleUnapprovedSkill, "%s: commit %s of %s is not yet approved in catalog/skill-sources.yaml (a first-time external skill)", at, sk.Git.Commit, sk.Git.URL)
		default:
			checks = append(checks, fmt.Sprintf("%s: approved external skill commit", at))
		}
		if !GitSkillsLoad {
			warnings = append(warnings, GitSkillWarning(at, sk.Git.URL))
		}
	}
	return reasons, checks, warnings
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func money(v float64) string {
	return "$" + strconv.FormatFloat(v, 'f', -1, 64)
}
