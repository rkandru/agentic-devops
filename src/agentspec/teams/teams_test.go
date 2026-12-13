package teams

import (
	"strconv"
	"strings"
	"testing"

	"github.com/rkandru/agentic-devops/src/agentspec/catalog"
)

func TestMatch(t *testing.T) {
	for _, tc := range []struct {
		pattern, path string
		want          bool
	}{
		{"*", "agents/demo/hello/agent.yaml", true},
		{"/agents/", "agents/demo/hello/agent.yaml", true},
		{"/agents/demo/", "agents/demo/hello/agent.yaml", true},
		{"/agents/demo/", "agents/demonic/x/agent.yaml", false},
		{"/agents/demo/", "agents/demo", false},
		{"/CODEOWNERS", "CODEOWNERS", true},
		{"/catalog/", "CODEOWNERS", false},
		{"*.yaml", "agents/demo/hello/agent.yaml", true},
		{"*.md", "agents/demo/hello/agent.yaml", false},
		{"agents/", "x/agents/y", true},
		{"/docs/*", "docs/a.md", true},
		{"/docs/*", "docs/b/a.md", false},
		{"**/hello", "agents/demo/hello/agent.yaml", true},
		{"/agents/**/agent.yaml", "agents/demo/hello/agent.yaml", true},
		{"/agents/*/hello/", "agents/demo/hello/prompt.md", true},
		{"hello", "agents/demo/hello/agent.yaml", true},
	} {
		if got := Match(tc.pattern, tc.path); got != tc.want {
			t.Errorf("Match(%q, %q) = %v, want %v", tc.pattern, tc.path, got, tc.want)
		}
	}
}

const goodOwners = `# comment
*                   @devops
/CODEOWNERS         @devops
/agents/            @devops
/agents/platform/   @platform-gh @devops   # trailing comment
/agents/demo/       @org/demo-team @devops
`

func cat() *catalog.Catalog {
	return &catalog.Catalog{Teams: map[string]catalog.Team{
		"platform": {GithubTeam: "platform-gh"},
		"demo":     {GithubTeam: "org/demo-team"},
	}}
}

func TestCheck(t *testing.T) {
	for _, tc := range []struct {
		name       string
		codeowners string
		dirs       []string
		want       []string
	}{
		{"agree", goodOwners, []string{"demo", "platform"}, nil},
		{"team without a line", strings.Replace(goodOwners, "/agents/demo/       @org/demo-team @devops\n", "", 1), nil,
			[]string{`team demo is registered in catalog/teams.yaml but CODEOWNERS has no "/agents/demo/" line (add: /agents/demo/ @org/demo-team @devops)`}},
		{"line for an unregistered team", goodOwners + "/agents/ghost/ @devops\n", nil,
			[]string{"7: /agents/ghost/ gives an owner to team ghost, which is not registered"}},
		{"wrong githubTeam", strings.Replace(goodOwners, "@org/demo-team", "@org/other", 1), nil,
			[]string{"6: /agents/demo/ must name the team's githubTeam @org/demo-team"}},
		{"DevOps missing", strings.Replace(goodOwners, "@platform-gh @devops", "@platform-gh", 1), nil,
			[]string{"5: /agents/platform/ must also name DevOps @devops"}},
		{"overridden by a later line", goodOwners + "*.yaml @someone\n", nil,
			[]string{"7: *.yaml comes after /agents/demo/ (line 6) and overrides it", "7: *.yaml comes after /agents/platform/ (line 5)"}},
		{"per-agent line", goodOwners + "/agents/demo/hello/ @devops\n", nil,
			[]string{"7: /agents/demo/hello/: lines under agents/ must have the form /agents/<team>/"}},
		{"duplicate", goodOwners + "/agents/demo/ @org/demo-team @devops\n", nil,
			[]string{"7: /agents/demo/ appears more than once (first at line 6)"}},
		{"unregistered folder", goodOwners, []string{"demo", "nope"}, []string{"agents/nope/ exists but team nope is not registered"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Check(cat(), Parse([]byte(tc.codeowners)), "CODEOWNERS", tc.dirs)
			var lines []string
			for _, p := range got {
				lines = append(lines, strings.TrimPrefix(strconv.Itoa(p.Line)+": "+p.Message, "0: "))
			}
			if len(lines) != len(tc.want) {
				t.Fatalf("problems:\n%s\nwant %d", strings.Join(lines, "\n"), len(tc.want))
			}
			for i, w := range tc.want {
				if !strings.Contains(lines[i], w) {
					t.Errorf("problem %d = %q, want ...%s...", i, lines[i], w)
				}
			}
		})
	}
}
