package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os/exec"
	"path"
	"path/filepath"
	"strings"

	"github.com/rkandru/agentic-devops/src/agentspec/backstage"
	"github.com/rkandru/agentic-devops/src/agentspec/spec"
)

// runRender runs helm template the way the agents ApplicationSet's Argo CD
// source does (charts/kagent-agent/README.md), so a pull request shows what
// Argo CD will apply.
func runRender(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("render", flag.ContinueOnError)
	flags.SetOutput(stderr)
	repo := flags.String("repo", ".", "repository root (the chart, catalog/skills.yaml and the agent are read from it)")
	helm := flags.String("helm", "helm", "the helm binary")
	flags.Usage = func() {
		fmt.Fprintln(stderr, "usage: agentspec render [flags] agents/<team>/<agent>[/agent.yaml]")
		fmt.Fprintln(stderr, "\nPrints what charts/kagent-agent renders for the agent. The path is relative to --repo.")
		fmt.Fprintln(stderr, "A removed agent (no agent.yaml) renders nothing. Exit 1 if helm fails.")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return exitUsage
	}
	if flags.NArg() != 1 {
		flags.Usage()
		return exitUsage
	}
	dir := strings.TrimSuffix(filepath.ToSlash(flags.Arg(0)), "/")
	dir = path.Clean(strings.TrimSuffix(strings.TrimSuffix(dir, "/agent.yaml"), "/"+backstage.FileName))
	parts := strings.Split(dir, "/")
	if len(parts) != 3 || parts[0] != "agents" {
		fmt.Fprintf(stderr, "agentspec render: %q is not agents/<team>/<agent>\n", dir)
		return exitUsage
	}
	abs := filepath.Join(*repo, filepath.FromSlash(dir))
	f, err := spec.Load(filepath.Join(abs, "agent.yaml"))
	if errors.Is(err, fs.ErrNotExist) {
		return exitOK
	}
	if err != nil {
		fmt.Fprintf(stderr, "agentspec render: %v\n", err)
		return exitInvalid
	}
	prompt := f.Spec.Spec.Prompt
	if prompt == "" || strings.ContainsAny(prompt, `/\`) || prompt == ".." {
		fmt.Fprintf(stderr, "agentspec render: %s: spec.prompt %q is not a file name in the agent's folder\n", dir, prompt)
		return exitInvalid
	}
	cmd := exec.Command(*helm, "template", "agent-"+parts[1]+"-"+parts[2],
		filepath.Join(*repo, "charts", "kagent-agent"), "--namespace", "kagent",
		"--values", filepath.Join(abs, "agent.yaml"),
		"--values", filepath.Join(*repo, "catalog", "skills.yaml"),
		"--set-file", "promptText="+filepath.Join(abs, prompt))
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exitInvalid
		}
		fmt.Fprintf(stderr, "agentspec render: %v\n", err)
		return exitUsage
	}
	return exitOK
}
