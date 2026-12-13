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
		{"tier is not built yet", []string{"tier"}, exitUsage, "", "not built yet (ticket 03)"},
		{"teams is not built yet", []string{"teams"}, exitUsage, "", "not built yet (ticket 03)"},
		{"catalog-info is not built yet", []string{"catalog-info"}, exitUsage, "", "not built yet (ticket 03)"},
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
