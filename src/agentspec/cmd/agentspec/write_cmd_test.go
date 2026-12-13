package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rkandru/agentic-devops/src/agentspec/specwrite"
)

func TestWrite(t *testing.T) {
	repo := t.TempDir()
	schema, err := filepath.Abs("../../../../schemas/agent-spec.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	in := t.TempDir()
	specFile := filepath.Join(in, "spec.json")
	promptFile := filepath.Join(in, "prompt.txt")
	os.WriteFile(specFile, []byte(`{"spec":{"description":"d","runtime":"kagent"}}`), 0o644)
	os.WriteFile(promptFile, []byte("Hello $(whoami)"), 0o644)
	base := []string{"write", "--repo", repo, "--schema", schema}
	runIt := func(args ...string) (int, string, string) {
		var out, errOut bytes.Buffer
		code := run(append(append([]string{}, base...), args...), &out, &errOut)
		return code, out.String(), errOut.String()
	}

	code, out, errOut := runIt("--op", "create", "--team=demo", "--agent=x", "--spec", specFile, "--prompt", promptFile)
	if code != exitOK || !strings.Contains(out, "wrote agents/demo/x/agent.yaml\nwrote agents/demo/x/prompt.md") {
		t.Fatalf("create: %d %q %q", code, out, errOut)
	}
	if b, _ := os.ReadFile(filepath.Join(repo, "agents/demo/x/prompt.md")); string(b) != "Hello $(whoami)\n" {
		t.Errorf("prompt %q", b)
	}

	code, _, errOut = runIt("--op", "create", "--team=demo", "--agent=x", "--spec", specFile, "--prompt", promptFile)
	if code != exitInvalid || !strings.Contains(errOut, "refused: agent demo/x already exists") {
		t.Errorf("second create: %d %q", code, errOut)
	}

	code, _, errOut = runIt("--op", "delete", "--team=demo", "--agent=x", "--base-sha", strings.Repeat("0", 40))
	if code != exitInvalid || !strings.Contains(errOut, specwrite.StaleMessage) {
		t.Errorf("stale delete: %d %q", code, errOut)
	}

	b, _ := os.ReadFile(filepath.Join(repo, "agents/demo/x/agent.yaml"))
	code, out, _ = runIt("--op", "delete", "--team=demo", "--agent=x", "--base-sha", specwrite.BlobSHA(b))
	if code != exitOK || !strings.Contains(out, "removed agents/demo/x/agent.yaml") {
		t.Errorf("delete: %d %q", code, out)
	}

	code, _, errOut = runIt("--op", "create", "--team=../demo", "--agent=x", "--spec", specFile, "--prompt", promptFile)
	if code != exitInvalid || !strings.Contains(errOut, `team "../demo" is not a valid name`) {
		t.Errorf("bad team: %d %q", code, errOut)
	}

	code, _, errOut = runIt("--op", "update", "--team=demo", "--agent=x")
	if code != exitUsage || !strings.Contains(errOut, "needs --spec and --prompt") {
		t.Errorf("update without files: %d %q", code, errOut)
	}
	if code, _, _ := runIt(); code != exitUsage {
		t.Errorf("no flags: %d", code)
	}
}
