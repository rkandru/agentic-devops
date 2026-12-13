// Package change reads the set of files one pull request changes and applies
// the path guard: an agent pull request changes only agents/<team>/<agent>/
// folders, all of one team (spec "CI on agent pull requests").
package change

import (
	"bufio"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"
)

// AgentsDir is the folder developers own, one sub-folder per team.
const AgentsDir = "agents"

// Agent is one agent folder, agents/<team>/<name>/.
type Agent struct {
	Team string `json:"team"`
	Name string `json:"agent"`
}

// Dir is the agent's folder, repo-relative.
func (a Agent) Dir() string { return path.Join(AgentsDir, a.Team, a.Name) }

// ClusterName is the agent's name in the kagent namespace.
func (a Agent) ClusterName() string { return a.Team + "-" + a.Name }

// Set is the files a change touches, repo-relative with forward slashes. A
// rename must be listed as its old and its new path (git diff --no-renames).
type Set struct {
	Paths []string
	// Agents are the agent folders with at least one changed file, sorted.
	Agents []Agent
	// Teams are the team folders under agents/ with a changed file, sorted.
	Teams []string
	// Outside are changed paths not under agents/.
	Outside []string
	// Loose are changed paths under agents/ that are not a file directly in
	// an agent folder (agents/README.md, agents/<team>/x, deeper folders).
	Loose []string
}

// Parse builds a Set from paths. Empty lines and duplicates are ignored.
func Parse(paths []string) Set {
	var s Set
	seenPath := map[string]bool{}
	seenAgent := map[Agent]bool{}
	seenTeam := map[string]bool{}
	for _, p := range paths {
		p = strings.TrimPrefix(path.Clean(strings.TrimSpace(strings.ReplaceAll(p, `\`, "/"))), "./")
		if p == "" || p == "." || seenPath[p] {
			continue
		}
		seenPath[p] = true
		s.Paths = append(s.Paths, p)
		parts := strings.Split(p, "/")
		if parts[0] != AgentsDir {
			s.Outside = append(s.Outside, p)
			continue
		}
		if len(parts) >= 3 && !seenTeam[parts[1]] {
			seenTeam[parts[1]] = true
			s.Teams = append(s.Teams, parts[1])
		}
		if len(parts) != 4 {
			s.Loose = append(s.Loose, p)
			continue
		}
		a := Agent{Team: parts[1], Name: parts[2]}
		if !seenAgent[a] {
			seenAgent[a] = true
			s.Agents = append(s.Agents, a)
		}
	}
	sort.Strings(s.Paths)
	sort.Strings(s.Teams)
	sort.Strings(s.Outside)
	sort.Strings(s.Loose)
	sort.Slice(s.Agents, func(i, j int) bool {
		if s.Agents[i].Team != s.Agents[j].Team {
			return s.Agents[i].Team < s.Agents[j].Team
		}
		return s.Agents[i].Name < s.Agents[j].Name
	})
	return s
}

// Read reads one path per line.
func Read(r io.Reader) ([]string, error) {
	var paths []string
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		if line := strings.TrimSpace(sc.Text()); line != "" {
			paths = append(paths, line)
		}
	}
	return paths, sc.Err()
}

// IsAgentChange reports whether the change touches agents/ at all, which makes
// it an agent pull request that the path guard applies to.
func (s Set) IsAgentChange() bool {
	for _, p := range s.Paths {
		if strings.HasPrefix(p, AgentsDir+"/") {
			return true
		}
	}
	return false
}

// Guard returns why the change breaks the path guard; none if it passes or is
// not an agent change.
func (s Set) Guard() []string {
	if !s.IsAgentChange() {
		return nil
	}
	var ps []string
	for _, p := range s.Outside {
		ps = append(ps, fmt.Sprintf("%s is outside agents/: an agent pull request may change nothing else (open a separate pull request for it)", p))
	}
	for _, p := range s.Loose {
		ps = append(ps, fmt.Sprintf("%s is not a file directly inside an agent folder agents/<team>/<agent>/", p))
	}
	if len(s.Teams) > 1 {
		ps = append(ps, fmt.Sprintf("the change touches %d teams' folders (%s): an agent pull request may touch only one team", len(s.Teams), strings.Join(s.Teams, ", ")))
	}
	return ps
}
