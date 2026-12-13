package tier

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rkandru/agentic-devops/src/agentspec/catalog"
	"github.com/rkandru/agentic-devops/src/agentspec/change"
)

const approved = "2cfb071471b3677fb3a58693c9872b8c4a16f9ba"

// lowRisk is a read-only agent of team ci within every default (fixture
// Catalog: ci's cap is 100). Each case below changes one line of it.
const lowRisk = `apiVersion: platform.agentic/v1
kind: Agent
metadata:
  name: triage
  team: ci
spec:
  description: Reads Jenkins builds
  runtime: kagent
  prompt: prompt.md
  tools:
    - server: jenkins-mcp
      allow: [get_build, get_build_log]
  externalServices: [artifactory-read]
  limits:
    monthlyBudgetUsd: 100
`

func loadCatalog(t *testing.T) *catalog.Catalog {
	t.Helper()
	cat, err := catalog.Load("../testdata/catalog")
	if err != nil {
		t.Fatal(err)
	}
	return cat
}

// writeAgent writes agents/<team>/<name>/agent.yaml (and prompt.md) into repo.
func writeAgent(t *testing.T, repo, team, name, specYAML string) {
	t.Helper()
	dir := filepath.Join(repo, "agents", team, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for f, body := range map[string]string{"agent.yaml": specYAML, "prompt.md": "hi\n"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// Each Risk Tier rule has one case that flips low-risk to needs-platform-review.
func TestEachRuleFlipsTheTier(t *testing.T) {
	cat := loadCatalog(t)
	for _, tc := range []struct {
		name, old, new string
		rule, message  string // "" rule: stays low-risk
	}{
		{"low-risk", "", "", "", ""},
		{"write tool", "allow: [get_build, get_build_log]", "allow: [get_build, trigger_build]",
			RuleWriteTool, `tool trigger_build on jenkins-mcp is tagged "write"`},
		{"write external service", "[artifactory-read]", "[artifactory-read, artifactory-write]",
			RuleWriteExternal, `external service artifactory-write is tagged "write"`},
		{"own key", "  prompt: prompt.md\n", "  prompt: prompt.md\n  model: {provider: anthropic, name: m, keyRef: agents/ci/anthropic}\n", "", ""},
		{"foreign keyRef", "  prompt: prompt.md\n", "  prompt: prompt.md\n  model: {provider: anthropic, name: m, keyRef: agents/platform/anthropic}\n",
			RuleForeignKeyRef, `"agents/platform/anthropic" is outside the team's path agents/ci/`},
		{"keyRef escaping the team", "  prompt: prompt.md\n", "  prompt: prompt.md\n  model: {provider: anthropic, name: m, keyRef: agents/ci/../platform/k}\n",
			RuleForeignKeyRef, "outside the team's path"},
		{"budget at the cap", "", "", "", ""},
		{"budget over the cap", "monthlyBudgetUsd: 100", "monthlyBudgetUsd: 100.5",
			RuleOverBudget, "monthlyBudgetUsd $100.5 is over the cap of $100 (team ci's budgetCapUsd)"},
		{"no budget", "  limits:\n    monthlyBudgetUsd: 100\n", "", "", ""},
		{"byo runtime", "runtime: kagent", "runtime: byo",
			RuleReviewRuntime, `runtime "byo" is a bring-your-own runtime`},
		{"approved external skill", "  prompt: prompt.md\n", "  prompt: prompt.md\n  skills:\n    - git: {url: https://github.com/org/skills, commit: " + approved + "}\n", "", ""},
		{"unapproved external skill commit", "  prompt: prompt.md\n", "  prompt: prompt.md\n  skills:\n    - git: {url: https://github.com/org/skills, commit: " + strings.Repeat("a", 40) + "}\n",
			RuleUnapprovedSkill, "is not yet approved in catalog/skill-sources.yaml"},
		{"external skill repo not allowlisted", "  prompt: prompt.md\n", "  prompt: prompt.md\n  skills:\n    - git: {url: https://github.com/evil/skills, commit: " + approved + "}\n",
			RuleUnapprovedSkill, "skill repo https://github.com/evil/skills is not on catalog/skill-sources.yaml"},
		{"central skill", "  prompt: prompt.md\n", "  prompt: prompt.md\n  skills:\n    - central: {name: diagnosing-bugs, version: v1.2}\n", "", ""},
		{"unknown tool", "get_build_log]", "delete_everything]", RuleUnknown, `tool "delete_everything" is not on MCP server jenkins-mcp`},
		{"unknown server", "server: jenkins-mcp", "server: nope-mcp", RuleUnknown, `MCP server "nope-mcp" is not in the Catalog`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := t.TempDir()
			body := lowRisk
			if tc.old != "" {
				if !strings.Contains(body, tc.old) {
					t.Fatalf("base spec lacks %q", tc.old)
				}
				body = strings.Replace(body, tc.old, tc.new, 1)
			}
			writeAgent(t, repo, "ci", "triage", body)
			res := Evaluate(repo, cat, change.Parse([]string{"agents/ci/triage/agent.yaml"}))
			if tc.rule == "" {
				if res.Tier != LowRisk {
					t.Fatalf("tier = %s, reasons %v; want low-risk", res.Tier, res.Reasons)
				}
				return
			}
			if res.Tier != NeedsPlatformReview {
				t.Fatalf("tier = %s, want needs-platform-review", res.Tier)
			}
			if len(res.Reasons) != 1 {
				t.Fatalf("reasons = %v, want exactly one", res.Reasons)
			}
			r := res.Reasons[0]
			if r.Rule != tc.rule || r.Agent != "ci-triage" || !strings.Contains(r.Message, tc.message) {
				t.Errorf("reason = %+v, want rule %s with ...%s...", r, tc.rule, tc.message)
			}
		})
	}
}

func TestDeletingAnAgentIsLowRisk(t *testing.T) {
	repo := t.TempDir() // the folder is gone after the change
	res := Evaluate(repo, loadCatalog(t), change.Parse([]string{
		"agents/ci/triage/agent.yaml", "agents/ci/triage/prompt.md", "agents/ci/triage/catalog-info.yaml"}))
	if res.Tier != LowRisk || len(res.Agents) != 1 || res.Agents[0].Op != "delete" {
		t.Fatalf("got %+v, want one low-risk delete", res)
	}
	if got := res.Owners; len(got) != 1 || got[0] != "rkandru" {
		t.Errorf("owners = %v", got)
	}
}

func TestChangeLevelReasons(t *testing.T) {
	cat := loadCatalog(t)
	repo := t.TempDir()
	writeAgent(t, repo, "ci", "triage", lowRisk)
	writeAgent(t, repo, "demo", "hello", strings.ReplaceAll(lowRisk, "team: ci", "team: demo"))
	for _, tc := range []struct {
		name  string
		paths []string
		rule  string
		want  string
	}{
		{"another path", []string{"agents/ci/triage/agent.yaml", "CODEOWNERS"}, RulePathGuard, "CODEOWNERS is outside agents/"},
		{"two teams", []string{"agents/ci/triage/agent.yaml", "agents/demo/hello/prompt.md"}, RulePathGuard, "touches 2 teams"},
		{"no agent folder", []string{"README.md"}, RuleNoAgent, "touches no agent folder"},
		{"unregistered team (deleted)", []string{"agents/nope/x/agent.yaml"}, RuleUnregisteredTeam, `team "nope" is not registered`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := Evaluate(repo, cat, change.Parse(tc.paths))
			if res.Tier != NeedsPlatformReview {
				t.Fatalf("tier = %s, want needs-platform-review", res.Tier)
			}
			found := false
			for _, r := range res.Reasons {
				found = found || (r.Rule == tc.rule && strings.Contains(r.Message, tc.want))
			}
			if !found {
				t.Errorf("reasons %v lack %s ...%s...", res.Reasons, tc.rule, tc.want)
			}
		})
	}
}

// While kagent cannot load git skills, each one is warned about without
// changing the tier.
func TestGitSkillWarning(t *testing.T) {
	repo := t.TempDir()
	writeAgent(t, repo, "ci", "triage", strings.Replace(lowRisk, "  prompt: prompt.md\n",
		"  prompt: prompt.md\n  skills:\n    - git: {url: https://github.com/org/skills, commit: "+approved+"}\n", 1))
	res := Evaluate(repo, loadCatalog(t), change.Parse([]string{"agents/ci/triage/agent.yaml"}))
	if res.Tier != LowRisk {
		t.Fatalf("tier = %s %v", res.Tier, res.Reasons)
	}
	if w := res.Agents[0].Warnings; len(w) != 1 || !strings.Contains(w[0], "cannot load on kagent 1.0.0-alpha16") {
		t.Errorf("warnings = %q", w)
	}
}

func TestUnreadableSpec(t *testing.T) {
	repo := t.TempDir()
	writeAgent(t, repo, "ci", "triage", "spec: [unclosed\n")
	res := Evaluate(repo, loadCatalog(t), change.Parse([]string{"agents/ci/triage/agent.yaml"}))
	if res.Tier != NeedsPlatformReview || res.Reasons[0].Rule != RuleUnreadable {
		t.Errorf("got %+v", res)
	}
}
