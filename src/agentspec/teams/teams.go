// Package teams checks that catalog/teams.yaml and CODEOWNERS agree: every
// registered team owns its agents/<team>/ folder through exactly one
// "/agents/<team>/ @<githubTeam> @<DevOps>" line, and no other agents/ folder
// has an owner (spec user story 17).
package teams

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/rkandru/agentic-devops/src/agentspec/catalog"
)

// Locations GitHub reads CODEOWNERS from, in its order.
var Locations = []string{".github/CODEOWNERS", "CODEOWNERS", "docs/CODEOWNERS"}

// Find returns the CODEOWNERS file GitHub uses in repo.
func Find(repo string) (string, error) {
	for _, l := range Locations {
		p := filepath.Join(repo, filepath.FromSlash(l))
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("no CODEOWNERS in %s (looked at %s)", repo, strings.Join(Locations, ", "))
}

// Rule is one CODEOWNERS line.
type Rule struct {
	Line    int
	Pattern string
	Owners  []string
}

// Parse reads CODEOWNERS rules, skipping comments and blank lines.
func Parse(b []byte) []Rule {
	var rules []Rule
	sc := bufio.NewScanner(bytes.NewReader(b))
	n := 0
	for sc.Scan() {
		n++
		line := sc.Text()
		if i := strings.Index(line, "#"); i >= 0 {
			line = line[:i]
		}
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		rules = append(rules, Rule{Line: n, Pattern: f[0], Owners: f[1:]})
	}
	return rules
}

// Owner returns the rule that decides who owns file p: the last that matches.
func Owner(rules []Rule, p string) (Rule, bool) {
	for i := len(rules) - 1; i >= 0; i-- {
		if Match(rules[i].Pattern, p) {
			return rules[i], true
		}
	}
	return Rule{}, false
}

// Match reports whether a CODEOWNERS pattern matches the file path p
// (repo-relative). It follows GitHub's documented rules: a leading or middle
// slash anchors the pattern to the root; a pattern without one matches at any
// depth; a trailing slash, or a last segment without wildcards, also matches
// everything below that directory; "docs/*" matches only files directly in
// docs; "**" spans directories.
func Match(pattern, p string) bool {
	dirOnly := strings.HasSuffix(pattern, "/")
	pat := strings.Trim(pattern, "/")
	if pat == "" {
		return false
	}
	anchored := strings.HasPrefix(pattern, "/") || strings.Contains(pat, "/")
	ps := strings.Split(p, "/")
	pp := strings.Split(pat, "/")
	if !anchored {
		pp = append([]string{"**"}, pp...)
	}
	return matchSegs(pp, ps, dirOnly)
}

func matchSegs(pp, ps []string, dirOnly bool) bool {
	if len(pp) == 0 {
		return false
	}
	if pp[0] == "**" {
		if len(pp) == 1 {
			return len(ps) > 0
		}
		for i := 0; i < len(ps); i++ {
			if matchSegs(pp[1:], ps[i:], dirOnly) {
				return true
			}
		}
		return false
	}
	if len(ps) == 0 {
		return false
	}
	if ok, _ := path.Match(pp[0], ps[0]); !ok {
		return false
	}
	if len(pp) == 1 {
		if len(ps) == 1 {
			return !dirOnly // the whole path matched; a file is not a directory
		}
		// A directory matched: everything below belongs to it, except for a
		// wildcard last segment ("docs/*" means files directly in docs).
		return dirOnly || !strings.ContainsAny(pp[0], "*?[")
	}
	return matchSegs(pp[1:], ps[1:], dirOnly)
}

// Problem is one disagreement, at a CODEOWNERS line (0 for none).
type Problem struct {
	Line    int
	Message string
}

// Check compares the Catalog's teams with the CODEOWNERS rules. agentDirs are
// the team folders that exist under agents/ (nil to skip that check).
// DevOps are the owners of the CODEOWNERS file itself; every team line must
// name them too, so DevOps can always review.
func Check(cat *catalog.Catalog, rules []Rule, codeownersPath string, agentDirs []string) []Problem {
	var ps []Problem
	add := func(line int, format string, args ...any) {
		ps = append(ps, Problem{line, fmt.Sprintf(format, args...)})
	}
	devops, ok := Owner(rules, codeownersPath)
	if !ok || len(devops.Owners) == 0 {
		add(0, "no CODEOWNERS line owns %s itself, so DevOps is unknown", codeownersPath)
	}

	teamLines := map[string][]Rule{}
	for _, r := range rules {
		pat := strings.TrimPrefix(r.Pattern, "/")
		if pat == "agents/" || !strings.HasPrefix(pat, "agents/") {
			continue
		}
		seg := strings.Split(strings.TrimSuffix(pat, "/"), "/")
		if !strings.HasPrefix(r.Pattern, "/") || !strings.HasSuffix(r.Pattern, "/") || len(seg) != 2 || strings.ContainsAny(seg[1], "*?[") {
			add(r.Line, "%s: lines under agents/ must have the form /agents/<team>/ (ownership is per team)", r.Pattern)
			continue
		}
		teamLines[seg[1]] = append(teamLines[seg[1]], r)
	}

	for _, name := range sortedKeys(cat.Teams) {
		team := cat.Teams[name]
		lines := teamLines[name]
		want := "/agents/" + name + "/"
		if len(lines) == 0 {
			add(0, "team %s is registered in catalog/teams.yaml but CODEOWNERS has no %q line (add: %s @%s %s)", name, want, want, team.GithubTeam, strings.Join(devops.Owners, " "))
			continue
		}
		if len(lines) > 1 {
			add(lines[1].Line, "%s appears more than once (first at line %d)", want, lines[0].Line)
		}
		r := lines[len(lines)-1]
		if !hasOwner(r.Owners, "@"+team.GithubTeam) {
			add(r.Line, "%s must name the team's githubTeam @%s from catalog/teams.yaml (has %s)", want, team.GithubTeam, ownersString(r.Owners))
		}
		for _, d := range devops.Owners {
			if !hasOwner(r.Owners, d) {
				add(r.Line, "%s must also name DevOps %s (the owners of CODEOWNERS)", want, d)
			}
		}
		probe := "agents/" + name + "/any-agent/agent.yaml"
		if eff, ok := Owner(rules, probe); ok && eff.Line != r.Line {
			add(eff.Line, "%s comes after %s (line %d) and overrides it for agents/%s/ (later lines win)", eff.Pattern, want, r.Line, name)
		}
	}
	for _, name := range sortedKeys(teamLines) {
		if _, ok := cat.Teams[name]; !ok {
			add(teamLines[name][0].Line, "/agents/%s/ gives an owner to team %s, which is not registered in catalog/teams.yaml", name, name)
		}
	}
	for _, d := range agentDirs {
		if _, ok := cat.Teams[d]; !ok {
			add(0, "agents/%s/ exists but team %s is not registered in catalog/teams.yaml", d, d)
		}
	}
	sort.SliceStable(ps, func(i, j int) bool { return ps[i].Line < ps[j].Line })
	return ps
}

// AgentDirs lists the team folders under repo/agents.
func AgentDirs(repo string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(repo, "agents"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var dirs []string
	for _, e := range entries {
		if e.IsDir() {
			dirs = append(dirs, e.Name())
		}
	}
	return dirs, nil
}

func hasOwner(owners []string, want string) bool {
	for _, o := range owners {
		if strings.EqualFold(o, want) {
			return true
		}
	}
	return false
}

func ownersString(o []string) string {
	if len(o) == 0 {
		return "no owners"
	}
	return strings.Join(o, " ")
}

func sortedKeys[V any](m map[string]V) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}
