package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/rkandru/agentic-devops/src/agentspec/backstage"
	"github.com/rkandru/agentic-devops/src/agentspec/catalog"
	"github.com/rkandru/agentic-devops/src/agentspec/change"
	"github.com/rkandru/agentic-devops/src/agentspec/spec"
	"github.com/rkandru/agentic-devops/src/agentspec/teams"
	"github.com/rkandru/agentic-devops/src/agentspec/tier"
)

// changedPaths reads the change's paths: the arguments, plus one path per line
// of --changed (a file, or - for stdin). An argument that is an agent folder
// (agents/<team>/<agent>) stands for its agent.yaml.
func changedPaths(changed string, args []string) ([]string, error) {
	var paths []string
	for _, a := range args {
		a = strings.TrimSuffix(filepath.ToSlash(a), "/")
		if parts := strings.Split(a, "/"); len(parts) == 3 && parts[0] == change.AgentsDir {
			a += "/agent.yaml"
		}
		paths = append(paths, a)
	}
	if changed != "" {
		var r io.Reader = os.Stdin
		if changed != "-" {
			f, err := os.Open(changed)
			if err != nil {
				return nil, err
			}
			defer f.Close()
			r = f
		}
		more, err := change.Read(r)
		if err != nil {
			return nil, err
		}
		paths = append(paths, more...)
	}
	return paths, nil
}

func runPaths(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("paths", flag.ContinueOnError)
	fs.SetOutput(stderr)
	changed := fs.String("changed", "", "file listing the changed paths, one per line (- for stdin)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: agentspec paths [--changed FILE] [repo-relative-path...]")
		fmt.Fprintln(stderr, "\nAn agent change (any path under agents/) may change only files directly in")
		fmt.Fprintln(stderr, "agents/<team>/<agent>/ folders, all of one team. Exit 1 if it does not.")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	paths, err := changedPaths(*changed, fs.Args())
	if err != nil {
		fmt.Fprintf(stderr, "agentspec paths: %v\n", err)
		return exitUsage
	}
	if len(paths) == 0 {
		fs.Usage()
		return exitUsage
	}
	set := change.Parse(paths)
	if !set.IsAgentChange() {
		fmt.Fprintln(stdout, "ok: not an agent change (nothing under agents/)")
		return exitOK
	}
	problems := set.Guard()
	if len(problems) == 0 {
		fmt.Fprintf(stdout, "ok: %d file(s) in team %s\n", len(set.Paths), set.Teams[0])
		return exitOK
	}
	for _, p := range problems {
		fmt.Fprintln(stdout, p)
	}
	return exitInvalid
}

func runTier(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("tier", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var rf repoFlags
	rf.register(fs)
	changed := fs.String("changed", "", "file listing the changed paths, one per line (- for stdin)")
	format := fs.String("format", "text", "output: text (the tier on the first line, then reasons), json or markdown")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: agentspec tier [flags] [repo-relative-path...]")
		fmt.Fprintln(stderr, "\nThe paths are the files a change touches (or agent folders), relative to --repo,")
		fmt.Fprintln(stderr, "whose files are read as they are after the change. Prints low-risk or")
		fmt.Fprintln(stderr, "needs-platform-review. Exit 0 either way; 2 on a usage or setup error.")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if *format != "text" && *format != "json" && *format != "markdown" {
		fmt.Fprintf(stderr, "agentspec tier: unknown --format %q\n", *format)
		return exitUsage
	}
	paths, err := changedPaths(*changed, fs.Args())
	if err != nil {
		fmt.Fprintf(stderr, "agentspec tier: %v\n", err)
		return exitUsage
	}
	if len(paths) == 0 {
		fs.Usage()
		return exitUsage
	}
	rf.resolve()
	cat, err := catalog.Load(rf.catalog)
	if err != nil {
		fmt.Fprintf(stderr, "agentspec tier: catalog: %v\n", err)
		return exitUsage
	}
	res := tier.Evaluate(rf.repo, cat, change.Parse(paths))
	switch *format {
	case "json":
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(res); err != nil {
			fmt.Fprintf(stderr, "agentspec tier: %v\n", err)
			return exitUsage
		}
	case "markdown":
		fmt.Fprint(stdout, tierMarkdown(res))
	default:
		fmt.Fprintln(stdout, res.Tier)
		for _, r := range res.Reasons {
			fmt.Fprintf(stdout, "- %s [%s]\n", r, r.Rule)
		}
		for _, a := range res.Agents {
			for _, w := range a.Warnings {
				fmt.Fprintf(stdout, "warning: %s: %s\n", a.ClusterName, w)
			}
		}
	}
	return exitOK
}

// tierMarkdown is the Risk Tier section of the pull request comment.
func tierMarkdown(res tier.Result) string {
	var b strings.Builder
	fmt.Fprintf(&b, "### Risk Tier: `%s`\n\n", res.Tier)
	if res.Tier == tier.LowRisk {
		b.WriteString("Every rule for low-risk holds, so this pull request merges without platform review once every check passes.\n\n")
	} else {
		b.WriteString("This pull request needs a DevOps CODEOWNER approval because:\n\n")
		for _, r := range res.Reasons {
			fmt.Fprintf(&b, "- %s (`%s`)\n", mdEscape(r.String()), r.Rule)
		}
		b.WriteString("\n")
	}
	if len(res.Agents) > 0 {
		b.WriteString("| Agent | Change | Tier | Owner |\n|---|---|---|---|\n")
		for _, a := range res.Agents {
			owner := "unregistered"
			if a.Owner != "" {
				owner = "`" + a.Owner + "`"
			}
			fmt.Fprintf(&b, "| `%s` | %s | `%s` | %s |\n", a.ClusterName, a.Op, a.Tier, owner)
		}
		b.WriteString("\n")
	}
	for _, a := range res.Agents {
		if len(a.Checks) > 0 {
			fmt.Fprintf(&b, "<details><summary><code>%s</code>: rules that hold</summary>\n\n", a.ClusterName)
			for _, c := range a.Checks {
				fmt.Fprintf(&b, "- %s\n", mdEscape(c))
			}
			b.WriteString("\n</details>\n\n")
		}
		for _, w := range a.Warnings {
			fmt.Fprintf(&b, "> [!WARNING]\n> `%s`: %s\n\n", a.ClusterName, mdEscape(w))
		}
	}
	return b.String()
}

// mdEscape keeps text from a spec (agent names, URLs) from turning into
// markup or mentions in a comment.
func mdEscape(s string) string {
	r := strings.NewReplacer("@", "@​", "<", "&lt;", ">", "&gt;", "|", "\\|")
	return r.Replace(s)
}

func runTeams(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("teams", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var rf repoFlags
	rf.register(fs)
	codeowners := fs.String("codeowners", "", "CODEOWNERS file (default: the one GitHub uses in --repo)")
	devops := fs.Bool("devops", false, "print DevOps, the owners of the CODEOWNERS file, one per line without the @, and exit")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: agentspec teams [flags]")
		fmt.Fprintln(stderr, "\nChecks every team in catalog/teams.yaml owns /agents/<team>/ in CODEOWNERS")
		fmt.Fprintln(stderr, "(its githubTeam plus DevOps), and that no other agents/ folder has an owner.")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() != 0 {
		fs.Usage()
		return exitUsage
	}
	rf.resolve()
	path := *codeowners
	var err error
	if path == "" {
		if path, err = teams.Find(rf.repo); err != nil {
			fmt.Fprintf(stderr, "agentspec teams: %v\n", err)
			return exitUsage
		}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(stderr, "agentspec teams: %v\n", err)
		return exitUsage
	}
	rel, err := filepath.Rel(rf.repo, path)
	if err != nil || strings.HasPrefix(rel, "..") {
		rel = filepath.Base(path)
	}
	if *devops {
		r, ok := teams.Owner(teams.Parse(b), filepath.ToSlash(rel))
		if !ok || len(r.Owners) == 0 {
			fmt.Fprintf(stderr, "agentspec teams: no line of %s owns it\n", filepath.ToSlash(rel))
			return exitInvalid
		}
		for _, o := range r.Owners {
			fmt.Fprintln(stdout, strings.TrimPrefix(o, "@"))
		}
		return exitOK
	}
	cat, err := catalog.Load(rf.catalog)
	if err != nil {
		fmt.Fprintf(stderr, "agentspec teams: catalog: %v\n", err)
		return exitUsage
	}
	dirs, err := teams.AgentDirs(rf.repo)
	if err != nil {
		fmt.Fprintf(stderr, "agentspec teams: %v\n", err)
		return exitUsage
	}
	problems := teams.Check(cat, teams.Parse(b), filepath.ToSlash(rel), dirs)
	if len(problems) == 0 {
		fmt.Fprintf(stdout, "ok: %d team(s) in catalog/teams.yaml match %s\n", len(cat.Teams), filepath.ToSlash(rel))
		return exitOK
	}
	for _, p := range problems {
		if p.Line > 0 {
			fmt.Fprintf(stdout, "%s:%d: %s\n", filepath.ToSlash(rel), p.Line, p.Message)
		} else {
			fmt.Fprintf(stdout, "%s: %s\n", filepath.ToSlash(rel), p.Message)
		}
	}
	return exitInvalid
}

func runCatalogInfo(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("catalog-info", flag.ContinueOnError)
	flags.SetOutput(stderr)
	var rf repoFlags
	rf.register(flags)
	repoURL := flags.String("repo-url", "", "the repo's URL (default: repo in catalog/skills.yaml)")
	branch := flags.String("branch", "main", "the branch Argo CD deploys agents from")
	write := flags.Bool("write", false, "write catalog-info.yaml beside each agent.yaml (delete it for a removed agent)")
	check := flags.Bool("check", false, "exit 1 if a catalog-info.yaml is missing, stale or left behind")
	flags.Usage = func() {
		fmt.Fprintln(stderr, "usage: agentspec catalog-info [flags] agents/<team>/<agent>[/agent.yaml]...")
		fmt.Fprintln(stderr, "\nPaths are relative to --repo. Without --write or --check, prints the file.")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return exitUsage
	}
	if flags.NArg() == 0 || (*write && *check) {
		flags.Usage()
		return exitUsage
	}
	rf.resolve()
	if *repoURL == "" {
		cat, err := catalog.Load(rf.catalog)
		if err != nil {
			fmt.Fprintf(stderr, "agentspec catalog-info: catalog: %v\n", err)
			return exitUsage
		}
		*repoURL = cat.Skills.Repo
	}
	opts := backstage.Options{RepoURL: *repoURL, Branch: *branch}
	code := exitOK
	for _, arg := range flags.Args() {
		dir := strings.TrimSuffix(filepath.ToSlash(arg), "/")
		dir = strings.TrimSuffix(dir, "/agent.yaml")
		dir = strings.TrimSuffix(dir, "/"+backstage.FileName)
		dir = path.Clean(dir)
		specPath := filepath.Join(rf.repo, filepath.FromSlash(dir), "agent.yaml")
		outPath := filepath.Join(rf.repo, filepath.FromSlash(dir), backstage.FileName)
		outRel := dir + "/" + backstage.FileName
		f, err := spec.Load(specPath)
		if errors.Is(err, fs.ErrNotExist) {
			// A removed agent leaves no catalog-info.yaml behind.
			_, statErr := os.Stat(outPath)
			switch {
			case statErr != nil:
				if *check {
					fmt.Fprintf(stdout, "%s: ok (agent removed)\n", outRel)
				}
			case *write:
				if err := os.Remove(outPath); err != nil {
					fmt.Fprintf(stderr, "agentspec catalog-info: %v\n", err)
					return exitUsage
				}
				fmt.Fprintf(stdout, "%s: removed (agent.yaml is gone)\n", outRel)
			case *check:
				fmt.Fprintf(stdout, "%s: agent.yaml is gone, so delete this file too\n", outRel)
				code = exitInvalid
			default:
				fmt.Fprintf(stderr, "agentspec catalog-info: %s: no agent.yaml\n", dir)
				code = exitInvalid
			}
			continue
		}
		if err != nil {
			fmt.Fprintf(stdout, "%s: %v\n", dir, err)
			code = exitInvalid
			continue
		}
		want, err := backstage.Generate(&f.Spec, dir, opts)
		if err != nil {
			fmt.Fprintf(stdout, "%s: %v\n", dir, err)
			code = exitInvalid
			continue
		}
		switch {
		case *write:
			if err := os.WriteFile(outPath, want, 0o644); err != nil {
				fmt.Fprintf(stderr, "agentspec catalog-info: %v\n", err)
				return exitUsage
			}
			fmt.Fprintf(stdout, "%s: written\n", outRel)
		case *check:
			got, err := os.ReadFile(outPath)
			switch {
			case errors.Is(err, fs.ErrNotExist):
				fmt.Fprintf(stdout, "%s: missing; generate it with: agentspec catalog-info --write %s\n", outRel, dir)
				code = exitInvalid
			case err != nil:
				fmt.Fprintf(stdout, "%s: %v\n", outRel, err)
				code = exitInvalid
			case !bytes.Equal(got, want):
				fmt.Fprintf(stdout, "%s: out of date with agent.yaml; regenerate it with: agentspec catalog-info --write %s\n", outRel, dir)
				code = exitInvalid
			default:
				fmt.Fprintf(stdout, "%s: ok\n", outRel)
			}
		default:
			stdout.Write(want)
		}
	}
	return code
}
