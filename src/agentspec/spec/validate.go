package spec

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/rkandru/agentic-devops/src/agentspec/catalog"
)

// Problem is one reason an Agent Spec is invalid. Path is the field, written
// like spec.tools[0].allow[1]; empty for the file as a whole.
type Problem struct {
	Path    string
	Message string
}

func (p Problem) String() string {
	if p.Path == "" {
		return p.Message
	}
	return p.Path + ": " + p.Message
}

// Schema is the compiled Agent Spec JSON Schema.
type Schema struct{ s *jsonschema.Schema }

// LoadSchema compiles the JSON Schema at path.
func LoadSchema(path string) (*Schema, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	doc, err := jsonschema.UnmarshalJSON(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("agent-spec.schema.json", doc); err != nil {
		return nil, err
	}
	s, err := c.Compile("agent-spec.schema.json")
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &Schema{s}, nil
}

// MaxClusterNameLen is the longest <team>-<agent>: a Kubernetes label value
// and Service name.
const MaxClusterNameLen = 63

var sha40 = regexp.MustCompile(`^[0-9a-f]{40}$`)

// Validate checks one Agent Spec against the schema and the Catalog. The
// Agent Spec must sit at <...>/<team>/<agent>/agent.yaml, with its prompt file
// beside it.
func Validate(f *File, schema *Schema, cat *catalog.Catalog) []Problem {
	var ps []Problem
	add := func(path, format string, args ...any) {
		ps = append(ps, Problem{path, fmt.Sprintf(format, args...)})
	}
	s := &f.Spec
	team, name := s.Metadata.Team, s.Metadata.Name

	// Where the file lives.
	dir := filepath.Dir(f.Path)
	if got := filepath.Base(dir); name != "" && got != name {
		add("metadata.name", "%q must match the agent's folder %q", name, got)
	}
	if got := filepath.Base(filepath.Dir(dir)); team != "" && got != team {
		add("metadata.team", "%q must match the team folder %q", team, got)
	}
	if n := s.ClusterName(); team != "" && name != "" && len(n) > MaxClusterNameLen {
		add("metadata.name", "the cluster name %q is %d characters; <team>-<agent> must be at most %d", n, len(n), MaxClusterNameLen)
	}
	if p := s.Spec.Prompt; p != "" && !strings.ContainsAny(p, `/\`) {
		if _, err := os.Stat(filepath.Join(dir, p)); err != nil {
			add("spec.prompt", "prompt file %q is missing from the agent's folder", p)
		}
	}

	// Catalog references.
	if team != "" {
		if _, ok := cat.Teams[team]; !ok {
			add("metadata.team", "team %q is not registered in catalog/teams.yaml (registered: %s)", team, keys(cat.Teams))
		}
	}
	if r := s.Spec.Runtime; r != "" {
		if _, ok := cat.Runtimes[r]; !ok {
			add("spec.runtime", "runtime %q is not in the Catalog (catalog/runtimes: %s)", r, keys(cat.Runtimes))
		}
	}
	if m := s.Spec.Model; m != nil && m.KeyRef != "" {
		if !keyUnderTeam(m.KeyRef, team) {
			add("spec.model.keyRef", "%q must be under your team's path agents/%s/", m.KeyRef, team)
		}
	}

	skillNames := map[string]string{}
	for i, sk := range s.Spec.Skills {
		at := fmt.Sprintf("spec.skills[%d]", i)
		var skillName string
		switch {
		case sk.Central != nil:
			skillName = sk.Central.Name
			versions, ok := cat.Skills.Skills[sk.Central.Name]
			if !ok {
				add(at+".central.name", "central skill %q is not in catalog/skills.yaml (known: %s)", sk.Central.Name, keys(cat.Skills.Skills))
				break
			}
			if _, ok := versions[sk.Central.Version]; !ok {
				add(at+".central.version", "central skill %s has no version %q (known: %s)", sk.Central.Name, sk.Central.Version, keys(versions))
			}
		case sk.Git != nil:
			skillName = sk.Git.Name()
			if !sha40.MatchString(sk.Git.Commit) {
				add(at+".git.commit", "%q must be pinned to a full 40-character commit SHA, not a branch, tag or short SHA", sk.Git.Commit)
			}
			if _, ok := cat.SkillSource(sk.Git.URL); !ok {
				add(at+".git.url", "skill repo %s is not on the allowlist in catalog/skill-sources.yaml", sk.Git.URL)
			}
		}
		if skillName == "" {
			continue
		}
		if prev, ok := skillNames[skillName]; ok {
			add(at, "skill name %q is already used by %s; each skill needs a distinct name", skillName, prev)
		} else {
			skillNames[skillName] = at
		}
	}

	servers := map[string]string{}
	for i, t := range s.Spec.Tools {
		at := fmt.Sprintf("spec.tools[%d]", i)
		if prev, ok := servers[t.Server]; ok && t.Server != "" {
			add(at+".server", "MCP server %q is already listed at %s; put all its tools in one allow list", t.Server, prev)
			continue
		}
		servers[t.Server] = at
		srv, ok := cat.McpServers[t.Server]
		if !ok {
			if t.Server != "" {
				add(at+".server", "MCP server %q is not in the Catalog (catalog/mcp: %s)", t.Server, keys(cat.McpServers))
			}
			continue
		}
		if len(t.Allow) == 0 {
			add(at+".allow", "list the tools this agent may call on %s; there is no 'all tools' (its tools: %s)", t.Server, strings.Join(srv.ToolNames(), ", "))
		}
		for j, tool := range t.Allow {
			if _, ok := srv.Tool(tool); !ok {
				add(fmt.Sprintf("%s.allow[%d]", at, j), "tool %q does not exist on MCP server %s (its tools: %s)", tool, t.Server, strings.Join(srv.ToolNames(), ", "))
			}
		}
	}

	for i, e := range s.Spec.External {
		if _, ok := cat.ExternalServices[e]; !ok {
			add(fmt.Sprintf("spec.externalServices[%d]", i), "external service %q is not in the Catalog (catalog/external: %s)", e, keys(cat.ExternalServices))
		}
	}

	// The schema last: a field with a clearer Catalog message above keeps only that one.
	seen := map[string]bool{}
	for _, p := range ps {
		seen[p.Path] = true
	}
	for _, p := range schemaProblems(schema, f.Raw) {
		if !seen[p.Path] {
			ps = append(ps, p)
		}
	}
	sort.SliceStable(ps, func(i, j int) bool { return ps[i].Path < ps[j].Path })
	return ps
}

// keyUnderTeam reports whether keyRef is agents/<team>/<something>, with no
// empty, "." or ".." segments.
func keyUnderTeam(keyRef, team string) bool {
	rest, ok := strings.CutPrefix(keyRef, "agents/"+team+"/")
	if !ok || team == "" || rest == "" {
		return false
	}
	for _, seg := range strings.Split(rest, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

func schemaProblems(schema *Schema, doc any) []Problem {
	err := schema.s.Validate(doc)
	if err == nil {
		return nil
	}
	ve, ok := err.(*jsonschema.ValidationError)
	if !ok {
		return []Problem{{"", err.Error()}}
	}
	var ps []Problem
	seen := map[string]bool{}
	var walk func(u jsonschema.OutputUnit)
	walk = func(u jsonschema.OutputUnit) {
		if len(u.Errors) == 0 && u.Error != nil {
			p := Problem{fieldPath(u.InstanceLocation), u.Error.String()}
			if p.Message == "got number, want string" || p.Message == "got boolean, want string" {
				p.Message += ` (YAML read it as a number or boolean: put the value in quotes)`
			}
			if !seen[p.String()] {
				seen[p.String()] = true
				ps = append(ps, p)
			}
		}
		for _, c := range u.Errors {
			walk(c)
		}
	}
	walk(*ve.BasicOutput())
	return ps
}

// fieldPath turns a JSON pointer (/spec/tools/0/allow) into spec.tools[0].allow.
func fieldPath(ptr string) string {
	var b strings.Builder
	for _, seg := range strings.Split(strings.TrimPrefix(ptr, "/"), "/") {
		if seg == "" {
			continue
		}
		seg = strings.ReplaceAll(strings.ReplaceAll(seg, "~1", "/"), "~0", "~")
		if isIndex(seg) {
			b.WriteString("[" + seg + "]")
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('.')
		}
		b.WriteString(seg)
	}
	return b.String()
}

func isIndex(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

func keys[V any](m map[string]V) string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	if len(ks) == 0 {
		return "none"
	}
	return strings.Join(ks, ", ")
}
