package change

import (
	"reflect"
	"strings"
	"testing"
)

func TestGuard(t *testing.T) {
	for _, tc := range []struct {
		name   string
		paths  []string
		agent  bool
		agents []Agent
		want   []string // substrings, one per problem
	}{
		{"one agent", []string{"agents/demo/hello/agent.yaml", "agents/demo/hello/prompt.md"}, true,
			[]Agent{{"demo", "hello"}}, nil},
		{"two agents of one team", []string{"agents/demo/a/agent.yaml", "./agents/demo/b/prompt.md"}, true,
			[]Agent{{"demo", "a"}, {"demo", "b"}}, nil},
		{"delete", []string{"agents/demo/hello/agent.yaml", "agents/demo/hello/catalog-info.yaml", "agents/demo/hello/prompt.md"}, true,
			[]Agent{{"demo", "hello"}}, nil},
		{"not an agent change", []string{"README.md", "catalog/teams.yaml"}, false, nil, nil},
		{"agents and another path", []string{"agents/demo/hello/agent.yaml", "README.md"}, true,
			[]Agent{{"demo", "hello"}}, []string{"README.md is outside agents/"}},
		{"agents and CODEOWNERS", []string{"CODEOWNERS", "agents/demo/hello/agent.yaml"}, true,
			[]Agent{{"demo", "hello"}}, []string{"CODEOWNERS is outside agents/"}},
		{"two teams", []string{"agents/demo/a/agent.yaml", "agents/platform/b/agent.yaml"}, true,
			[]Agent{{"demo", "a"}, {"platform", "b"}}, []string{"touches 2 teams' folders (demo, platform)"}},
		{"file beside the team folders", []string{"agents/README.md"}, true, nil,
			[]string{"agents/README.md is not a file directly inside an agent folder"}},
		{"file in a team folder", []string{"agents/demo/notes.md"}, true, nil,
			[]string{"agents/demo/notes.md is not a file directly inside"}},
		{"nested folder", []string{"agents/demo/hello/sub/x.md"}, true, nil,
			[]string{"agents/demo/hello/sub/x.md is not a file directly inside"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := Parse(tc.paths)
			if s.IsAgentChange() != tc.agent {
				t.Errorf("IsAgentChange = %v, want %v", s.IsAgentChange(), tc.agent)
			}
			if !reflect.DeepEqual(s.Agents, tc.agents) {
				t.Errorf("Agents = %v, want %v", s.Agents, tc.agents)
			}
			got := s.Guard()
			if len(got) != len(tc.want) {
				t.Fatalf("Guard = %q, want %d problem(s)", got, len(tc.want))
			}
			for i, w := range tc.want {
				if !strings.Contains(got[i], w) {
					t.Errorf("problem %d = %q, want ...%s...", i, got[i], w)
				}
			}
		})
	}
}

func TestRead(t *testing.T) {
	got, err := Read(strings.NewReader("a\n\n  b  \n"))
	if err != nil || !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Errorf("Read = %q, %v", got, err)
	}
}
