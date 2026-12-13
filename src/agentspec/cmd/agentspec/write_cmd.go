package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/rkandru/agentic-devops/src/agentspec/specwrite"
)

// runWrite is the Agent PR Workflow's file writer (ticket 05): it creates,
// updates or deletes agents/<team>/<agent>/ from the Agent Spec JSON and the
// prompt text. It does not validate the result; run agentspec validate and
// agentspec catalog-info --write after it.
func runWrite(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("write", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var rf repoFlags
	rf.register(fs)
	op := fs.String("op", "", "create, update or delete")
	team := fs.String("team", "", "the team (a registered team folder under agents/)")
	agent := fs.String("agent", "", "the agent's name")
	specFile := fs.String("spec", "", "file holding the Agent Spec as JSON (create, update)")
	promptFile := fs.String("prompt", "", "file holding the prompt text (create, update)")
	baseSHA := fs.String("base-sha", "", "git blob SHA of agent.yaml when the form was opened (update, delete)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: agentspec write [flags] --op create|update|delete --team T --agent A [--spec FILE --prompt FILE] [--base-sha SHA]")
		fmt.Fprintln(stderr, "\nWrites agents/<team>/<agent>/agent.yaml (keys in the schema's order) and its prompt file,")
		fmt.Fprintln(stderr, "or deletes the folder. Exit 1: the request is refused and nothing was written.")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() != 0 || *op == "" {
		fs.Usage()
		return exitUsage
	}
	rf.resolve()
	order, err := specwrite.LoadKeyOrder(rf.schema)
	if err != nil {
		fmt.Fprintf(stderr, "agentspec write: %v\n", err)
		return exitUsage
	}
	req := specwrite.Request{Op: *op, Team: *team, Agent: *agent, BaseSHA: *baseSHA}
	if *op != specwrite.OpDelete {
		if *specFile == "" || *promptFile == "" {
			fmt.Fprintf(stderr, "agentspec write: %s needs --spec and --prompt\n", *op)
			return exitUsage
		}
		if req.SpecJSON, err = os.ReadFile(*specFile); err != nil {
			fmt.Fprintf(stderr, "agentspec write: %v\n", err)
			return exitUsage
		}
		if req.Prompt, err = os.ReadFile(*promptFile); err != nil {
			fmt.Fprintf(stderr, "agentspec write: %v\n", err)
			return exitUsage
		}
	}
	res, err := specwrite.Apply(rf.repo, order, req)
	if err != nil {
		if specwrite.IsRefusal(err) {
			fmt.Fprintf(stderr, "agentspec write: refused: %v\n", err)
			return exitInvalid
		}
		fmt.Fprintf(stderr, "agentspec write: %v\n", err)
		return exitUsage
	}
	for _, p := range res.Written {
		fmt.Fprintf(stdout, "wrote %s\n", p)
	}
	for _, p := range res.Removed {
		fmt.Fprintf(stdout, "removed %s\n", p)
	}
	return exitOK
}
