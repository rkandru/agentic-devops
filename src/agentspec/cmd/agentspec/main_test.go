package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	repo := []string{"--repo", "../../../..", "--catalog", "../../testdata/catalog"}
	for _, tc := range []struct {
		name   string
		args   []string
		code   int
		stdout string
		stderr string
	}{
		{"no command", nil, exitUsage, "", "usage: agentspec"},
		{"unknown command", []string{"lint"}, exitUsage, "", `unknown command "lint"`},
		{"valid spec", append(append([]string{"validate"}, repo...), "../../testdata/agents/ci/jenkins-triage/agent.yaml"),
			exitOK, "agent.yaml: ok (ci-jenkins-triage)", ""},
		{"invalid spec", append(append([]string{"validate"}, repo...), "../../testdata/agents/demo/hello/agent.yaml", "../../testdata/invalid/ci/unknown-tool/agent.yaml"),
			exitInvalid, `spec.tools[0].allow[1]: tool "delete_build" does not exist`, ""},
		{"missing file", append(append([]string{"validate"}, repo...), "nope/agent.yaml"), exitInvalid, "no such file", ""},
		{"no files", []string{"validate"}, exitUsage, "", "usage: agentspec validate"},
		{"bad catalog", []string{"validate", "--repo", "../../../..", "--catalog", "nope", "x.yaml"}, exitUsage, "", "agentspec validate: catalog:"},
		{"git skill warning", append(append([]string{"validate"}, repo...), "../../testdata/agents/ci/external-skill/agent.yaml"),
			exitOK, "warning: spec.skills[0]: git skill https://github.com/org/skills cannot load on kagent 1.0.0-alpha16", ""},
		{"paths ok", []string{"paths", "agents/demo/hello/agent.yaml", "agents/demo/hello/prompt.md"}, exitOK, "ok: 2 file(s) in team demo", ""},
		{"paths not an agent change", []string{"paths", "README.md"}, exitOK, "not an agent change", ""},
		{"paths outside agents", []string{"paths", "agents/demo/hello/agent.yaml", "CODEOWNERS"}, exitInvalid, "CODEOWNERS is outside agents/", ""},
		{"paths none", []string{"paths"}, exitUsage, "", "usage: agentspec paths"},
		{"tier low-risk", []string{"tier", "--repo", "../../testdata", "--catalog", "../../testdata/catalog", "agents/ci/tool-allowlist"}, exitOK, "low-risk\n", ""},
		{"tier json", []string{"tier", "--repo", "../../testdata", "--catalog", "../../testdata/catalog", "--format", "json", "agents/ci/tool-allowlist/agent.yaml"},
			exitOK, `"tier": "low-risk"`, ""},
		{"tier reasons", []string{"tier", "--repo", "../../testdata", "--catalog", "../../testdata/catalog", "agents/ci/jenkins-triage", "agents/ci/tool-allowlist", "README.md"},
			exitOK, "needs-platform-review\n- README.md is outside agents/", ""},
		{"tier markdown", []string{"tier", "--repo", "../../testdata", "--catalog", "../../testdata/catalog", "--format", "markdown", "README.md", "agents/ci/tool-allowlist"},
			exitOK, "### Risk Tier: `needs-platform-review`", ""},
		{"tier bad format", []string{"tier", "--format", "xml", "x"}, exitUsage, "", "unknown --format"},
		{"teams on the repo", []string{"teams", "--repo", "../../../.."}, exitOK, "ok: 2 team(s)", ""},
		{"teams devops", []string{"teams", "--repo", "../../../..", "--devops"}, exitOK, "rkandru\n", ""},
		{"teams mismatch", []string{"teams", "--repo", "../../../..", "--catalog", "../../testdata/catalog"}, exitInvalid, "team ci is registered in catalog/teams.yaml but CODEOWNERS has no", ""},
		{"catalog-info prints", []string{"catalog-info", "--repo", "../../testdata", "--catalog", "../../testdata/catalog", "agents/ci/jenkins-triage"},
			exitOK, "owner: group:ci", ""},
		{"catalog-info missing", []string{"catalog-info", "--repo", "../../testdata", "--catalog", "../../testdata/catalog", "--check", "agents/ci/jenkins-triage"},
			exitInvalid, "catalog-info.yaml: missing", ""},
		{"catalog-info of the real hello is current", []string{"catalog-info", "--repo", "../../../..", "--check", "agents/demo/hello"},
			exitOK, "agents/demo/hello/catalog-info.yaml: ok", ""},
		{"render", []string{"render", "--repo", "../../../..", "agents/demo/hello"}, exitOK, "name: demo-hello-prompt", ""},
		{"render removed agent", []string{"render", "--repo", "../../../..", "agents/demo/gone"}, exitOK, "", ""},
		{"render bad path", []string{"render", "catalog/x"}, exitUsage, "", "is not agents/<team>/<agent>"},
		{"catalog-info removed agent", []string{"catalog-info", "--repo", "../../testdata", "--catalog", "../../testdata/catalog", "--check", "agents/ci/gone"},
			exitOK, "ok (agent removed)", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			code := run(tc.args, &out, &errOut)
			if code != tc.code {
				t.Errorf("exit = %d, want %d\nstdout: %s\nstderr: %s", code, tc.code, out.String(), errOut.String())
			}
			if !strings.Contains(out.String(), tc.stdout) {
				t.Errorf("stdout %q lacks %q", out.String(), tc.stdout)
			}
			if !strings.Contains(errOut.String(), tc.stderr) {
				t.Errorf("stderr %q lacks %q", errOut.String(), tc.stderr)
			}
		})
	}
}
