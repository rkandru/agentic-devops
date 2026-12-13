// Command agentspec holds every Agent Spec rule, so CI, the Agent PR Workflow
// and the builder agent cannot disagree (ADR 0012).
//
//	agentspec validate [flags] agents/<team>/<agent>/agent.yaml...
//	agentspec paths [flags] [changed-path...]
//	agentspec tier [flags] [changed-path...]
//	agentspec teams [flags]
//	agentspec catalog-info [flags] agents/<team>/<agent>[/agent.yaml]...
//	agentspec render [flags] agents/<team>/<agent>
//	agentspec write [flags] --op create|update|delete --team T --agent A ...
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/rkandru/agentic-devops/src/agentspec/catalog"
	"github.com/rkandru/agentic-devops/src/agentspec/spec"
	"github.com/rkandru/agentic-devops/src/agentspec/tier"
)

// Exit codes: 0 ok, 1 the input is invalid, 2 usage or setup error.
const (
	exitOK      = 0
	exitInvalid = 1
	exitUsage   = 2
)

type command struct {
	summary string
	run     func(args []string, stdout, stderr io.Writer) int
}

var commands = map[string]command{
	"validate":     {"check Agent Specs against the schema and the Catalog", runValidate},
	"paths":        {"check a change's paths against the agent path guard", runPaths},
	"tier":         {"print the Risk Tier of a change, with its reasons", runTier},
	"teams":        {"check catalog/teams.yaml against CODEOWNERS", runTeams},
	"catalog-info": {"generate or check an agent's Backstage catalog-info.yaml", runCatalogInfo},
	"render":       {"helm template an agent the way Argo CD renders it", runRender},
	"write":        {"write or delete an agent's folder from Agent Spec JSON (Agent PR Workflow)", runWrite},
}

var order = []string{"validate", "paths", "tier", "teams", "catalog-info", "render", "write"}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		usage(stderr)
		if len(args) == 0 {
			return exitUsage
		}
		return exitOK
	}
	c, ok := commands[args[0]]
	if !ok {
		fmt.Fprintf(stderr, "agentspec: unknown command %q\n\n", args[0])
		usage(stderr)
		return exitUsage
	}
	return c.run(args[1:], stdout, stderr)
}

func usage(w io.Writer) {
	fmt.Fprintln(w, "usage: agentspec <command> [flags] [args]")
	fmt.Fprintln(w, "\ncommands:")
	for _, name := range order {
		fmt.Fprintf(w, "  %-13s %s\n", name, commands[name].summary)
	}
}

// repoFlags are the paths every command reads, relative to the repo root.
type repoFlags struct {
	repo, catalog, schema string
}

func (r *repoFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&r.repo, "repo", ".", "repository root")
	fs.StringVar(&r.catalog, "catalog", "", "Catalog directory (default <repo>/catalog)")
	fs.StringVar(&r.schema, "schema", "", "Agent Spec JSON Schema (default <repo>/schemas/agent-spec.schema.json)")
}

func (r *repoFlags) resolve() {
	if r.catalog == "" {
		r.catalog = filepath.Join(r.repo, "catalog")
	}
	if r.schema == "" {
		r.schema = filepath.Join(r.repo, "schemas", "agent-spec.schema.json")
	}
}

func runValidate(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("validate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var rf repoFlags
	rf.register(fs)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: agentspec validate [flags] agents/<team>/<agent>/agent.yaml...")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() == 0 {
		fs.Usage()
		return exitUsage
	}
	rf.resolve()
	schema, err := spec.LoadSchema(rf.schema)
	if err != nil {
		fmt.Fprintf(stderr, "agentspec validate: schema: %v\n", err)
		return exitUsage
	}
	cat, err := catalog.Load(rf.catalog)
	if err != nil {
		fmt.Fprintf(stderr, "agentspec validate: catalog: %v\n", err)
		return exitUsage
	}
	code := exitOK
	for _, path := range fs.Args() {
		f, err := spec.Load(path)
		if err != nil {
			fmt.Fprintln(stdout, err)
			code = exitInvalid
			continue
		}
		problems := spec.Validate(f, schema, cat)
		for _, w := range warnings(f) {
			fmt.Fprintf(stdout, "%s: warning: %s\n", path, w)
		}
		if len(problems) == 0 {
			fmt.Fprintf(stdout, "%s: ok (%s)\n", path, f.Spec.ClusterName())
			continue
		}
		code = exitInvalid
		for _, p := range problems {
			fmt.Fprintf(stdout, "%s: %s\n", path, p)
		}
	}
	return code
}

// warnings are problems that do not make the Agent Spec invalid.
func warnings(f *spec.File) []string {
	var ws []string
	if !tier.GitSkillsLoad {
		for i, sk := range f.Spec.Spec.Skills {
			if sk.Git != nil {
				ws = append(ws, tier.GitSkillWarning(fmt.Sprintf("spec.skills[%d]", i), sk.Git.URL))
			}
		}
	}
	return ws
}
