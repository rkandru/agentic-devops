package catalog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadFixtureCatalog(t *testing.T) {
	c, err := Load("../testdata/catalog")
	if err != nil {
		t.Fatal(err)
	}
	if got := c.McpServers["jenkins-mcp"].ToolNames(); strings.Join(got, ",") != "get_build,get_build_log,trigger_build" {
		t.Errorf("jenkins-mcp tools = %v", got)
	}
	if tool, _ := c.McpServers["jenkins-mcp"].Tool("trigger_build"); tool.Access != "write" {
		t.Errorf("trigger_build access = %q", tool.Access)
	}
	if c.ExternalServices["artifactory-read"].Spec.Access != "read" {
		t.Error("artifactory-read is not read")
	}
	if !c.Runtimes["byo"].Spec.RequiresReview || c.Runtimes["kagent"].Spec.RequiresReview {
		t.Error("only byo requires review")
	}
	if v := c.Skills.Skills["diagnosing-bugs"]["v1.2"]; v.Commit == "" || !strings.HasPrefix(v.OCI, "ghcr.io/") {
		t.Errorf("diagnosing-bugs v1.2 = %+v", v)
	}
	if v := c.Skills.Skills["triage"]["v1.0"]; v.Commit == "" || v.Path != "skills/triage" || v.OCI != "" {
		t.Errorf("triage v1.0 = %+v", v)
	}
	if _, ok := c.SkillSource("https://github.com/org/skills.git"); !ok {
		t.Error("skill source match ignores .git")
	}
	if c.Teams["demo"].SecretPath != "agents/demo" || c.Policy.DefaultBudgetCapUsd != 50 {
		t.Errorf("teams/policy = %+v %+v", c.Teams, c.Policy)
	}
}

func TestLoadRejectsABrokenCatalog(t *testing.T) {
	for _, tc := range []struct {
		name, file, content, want string
	}{
		{"name differs from file", "mcp/jenkins-mcp.yaml",
			"apiVersion: platform.agentic/v1\nkind: McpServer\nmetadata: {name: jenkins}\n", `metadata.name "jenkins" must match the file name "jenkins-mcp"`},
		{"wrong kind", "external/github-api-read.yaml",
			"apiVersion: platform.agentic/v1\nkind: McpServer\nmetadata: {name: github-api-read}\n", "want apiVersion platform.agentic/v1 kind ExternalService"},
		{"wrong apiVersion", "policy.yaml",
			"apiVersion: v1\nkind: Policy\n", "want apiVersion platform.agentic/v1 kind Policy"},
		{"skill commit not a SHA", "skills.yaml",
			"apiVersion: platform.agentic/v1\nkind: SkillIndex\nrepo: https://x\nskills: {a: {v1.0: {commit: main, path: a}}}\n", "a v1.0: commit must be a quoted 40-character SHA"},
		{"skill with neither commit nor oci", "skills.yaml",
			"apiVersion: platform.agentic/v1\nkind: SkillIndex\nrepo: https://x\nskills: {a: {v1.0: {path: a}}}\n", "a v1.0: set oci (and optionally its provenance commit) or commit"},
		{"oci not pinned by digest", "skills.yaml",
			"apiVersion: platform.agentic/v1\nkind: SkillIndex\nrepo: https://x\nskills: {a: {v1.0: {oci: ghcr.io/x/a:latest, commit: 2cfb071471b3677fb3a58693c9872b8c4a16f9ba}}}\n", "oci must be pinned by digest"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := copyCatalog(t)
			if err := os.WriteFile(filepath.Join(dir, tc.file), []byte(tc.content), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := Load(dir)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want ...%s...", err, tc.want)
			}
		})
	}
}

func copyCatalog(t *testing.T) string {
	t.Helper()
	dst := t.TempDir()
	if err := os.CopyFS(dst, os.DirFS("../testdata/catalog")); err != nil {
		t.Fatal(err)
	}
	return dst
}
