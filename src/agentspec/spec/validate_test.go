package spec

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rkandru/agentic-devops/src/agentspec/catalog"
)

const (
	schemaPath  = "../../../schemas/agent-spec.schema.json"
	catalogPath = "../testdata/catalog"
)

func fixtures(t *testing.T) (*Schema, *catalog.Catalog) {
	t.Helper()
	s, err := LoadSchema(schemaPath)
	if err != nil {
		t.Fatal(err)
	}
	c, err := catalog.Load(catalogPath)
	if err != nil {
		t.Fatal(err)
	}
	return s, c
}

func validateFile(t *testing.T, path string) []Problem {
	t.Helper()
	s, c := fixtures(t)
	f, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return Validate(f, s, c)
}

func TestValidFixturesValidate(t *testing.T) {
	paths, _ := filepath.Glob("../testdata/agents/*/*/agent.yaml")
	if len(paths) < 7 {
		t.Fatalf("found only %d valid fixtures", len(paths))
	}
	for _, p := range paths {
		if ps := validateFile(t, p); len(ps) != 0 {
			t.Errorf("%s: want valid, got %v", p, ps)
		}
	}
}

// Each validation rule has one failing fixture under testdata/invalid, and
// each fixture breaks exactly one rule.
func TestEachRuleHasAFailingFixture(t *testing.T) {
	for _, tc := range []struct {
		rule, fixture, path, message string
	}{
		{"schema: unknown field", "ci/unknown-field", "spec", "additional properties 'tool' not allowed"},
		{"schema: required field", "ci/missing-runtime", "spec", "missing property 'runtime'"},
		{"schema: a SHA YAML reads as a number", "ci/unquoted-numeric-sha", "spec.skills[0].git.commit", "put the value in quotes"},
		{"team registered", "nope/unregistered-team", "metadata.team", `team "nope" is not registered in catalog/teams.yaml`},
		{"name matches folder", "ci/folder-mismatch", "metadata.name", `"folder-mismatch-other" must match the agent's folder "folder-mismatch"`},
		{"name at most 63", "ci/a-very-long-agent-name-that-pushes-the-cluster-name-past-63-chr", "metadata.name", "is 66 characters; <team>-<agent> must be at most 63"},
		{"prompt file exists", "ci/missing-prompt", "spec.prompt", `prompt file "prompt.md" is missing`},
		{"runtime in Catalog", "ci/unknown-runtime", "spec.runtime", `runtime "lambda" is not in the Catalog`},
		{"MCP server in Catalog", "ci/unknown-server", "spec.tools[0].server", `MCP server "jira-mcp" is not in the Catalog`},
		{"tool exists on server", "ci/unknown-tool", "spec.tools[0].allow[1]", `tool "delete_build" does not exist on MCP server jenkins-mcp`},
		{"allow list not empty", "ci/empty-allow", "spec.tools[0].allow", "there is no 'all tools'"},
		{"server listed once", "ci/duplicate-server", "spec.tools[1].server", `MCP server "jenkins-mcp" is already listed at spec.tools[0]`},
		{"external service in Catalog", "ci/unknown-external", "spec.externalServices[0]", `external service "slack-write" is not in the Catalog`},
		{"keyRef under team", "ci/foreign-key", "spec.model.keyRef", "must be under your team's path agents/ci/"},
		{"keyRef cannot climb out", "ci/key-escapes-team", "spec.model.keyRef", "must be under your team's path agents/ci/"},
		{"central skill in Catalog", "ci/unknown-central-skill", "spec.skills[0].central.name", `central skill "summarising" is not in catalog/skills.yaml`},
		{"central skill version in Catalog", "ci/unknown-skill-version", "spec.skills[0].central.version", `has no version "v9.9"`},
		{"git skill pinned (branch)", "ci/unpinned-git-skill", "spec.skills[0].git.commit", `"main" must be pinned to a full 40-character commit SHA`},
		{"git skill pinned (short SHA)", "ci/short-sha-skill", "spec.skills[0].git.commit", `"2cfb071" must be pinned to a full 40-character commit SHA`},
		{"git skill repo allowlisted", "ci/unlisted-skill-repo", "spec.skills[0].git.url", "is not on the allowlist in catalog/skill-sources.yaml"},
		{"skill names distinct", "ci/duplicate-skill-name", "spec.skills[1]", `skill name "diagnosing-bugs" is already used by spec.skills[0]`},
	} {
		t.Run(tc.rule, func(t *testing.T) {
			ps := validateFile(t, filepath.Join("../testdata/invalid", tc.fixture, "agent.yaml"))
			if len(ps) != 1 {
				t.Fatalf("want exactly one problem, got %d: %v", len(ps), ps)
			}
			if ps[0].Path != tc.path || !strings.Contains(ps[0].Message, tc.message) {
				t.Errorf("got %q, want %s: ...%s...", ps[0], tc.path, tc.message)
			}
		})
	}
}

func TestEveryInvalidFixtureIsCovered(t *testing.T) {
	paths, _ := filepath.Glob("../testdata/invalid/*/*/agent.yaml")
	src, err := os.ReadFile("validate_test.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range paths {
		rel, _ := filepath.Rel("../testdata/invalid", filepath.Dir(p))
		if !strings.Contains(string(src), `"`+filepath.ToSlash(rel)+`"`) {
			t.Errorf("fixture %s has no test case", rel)
		}
	}
}

func TestKeyUnderTeam(t *testing.T) {
	for _, tc := range []struct {
		keyRef, team string
		want         bool
	}{
		{"agents/ci/anthropic", "ci", true},
		{"agents/ci/models/anthropic", "ci", true},
		{"agents/ci/", "ci", false},
		{"agents/ci", "ci", false},
		{"agents/cicd/anthropic", "ci", false},
		{"agents/platform/anthropic", "ci", false},
		{"platform/anthropic", "ci", false},
		{"agents/ci/../platform/x", "ci", false},
		{"agents/ci/./x", "ci", false},
		{"agents/ci//x", "ci", false},
		{"agents//x", "", false},
	} {
		if got := keyUnderTeam(tc.keyRef, tc.team); got != tc.want {
			t.Errorf("keyUnderTeam(%q, %q) = %v, want %v", tc.keyRef, tc.team, got, tc.want)
		}
	}
}

func TestGitSkillName(t *testing.T) {
	for _, tc := range []struct {
		skill GitSkill
		want  string
	}{
		{GitSkill{URL: "https://github.com/org/skills", Path: "jenkins"}, "jenkins"},
		{GitSkill{URL: "https://github.com/org/skills", Path: "tools/jenkins"}, "jenkins"},
		{GitSkill{URL: "https://github.com/org/skills"}, "skills"},
		{GitSkill{URL: "https://github.com/org/skills.git"}, "skills"},
		{GitSkill{URL: "https://github.com/org/skills/"}, "skills"},
	} {
		if got := tc.skill.Name(); got != tc.want {
			t.Errorf("%+v.Name() = %q, want %q", tc.skill, got, tc.want)
		}
	}
}

func TestFieldPath(t *testing.T) {
	for ptr, want := range map[string]string{
		"":                       "",
		"/spec":                  "spec",
		"/spec/tools/0/allow/1":  "spec.tools[0].allow[1]",
		"/spec/skills/2/git/url": "spec.skills[2].git.url",
		"/a~1b/c~0d":             "a/b.c~d",
	} {
		if got := fieldPath(ptr); got != want {
			t.Errorf("fieldPath(%q) = %q, want %q", ptr, got, want)
		}
	}
}
