// Package specwrite writes, updates or deletes one agent's folder
// (agents/<team>/<agent>/) from untrusted input: the Agent Spec as JSON and
// the prompt text. It is the file-writing half of the Agent PR Workflow
// (.github/workflows/agent-pr.yaml, ticket 05); `agentspec validate` and
// `agentspec catalog-info --write` do the rest.
//
// Every write goes through an os.Root on the repo, so no input (a name with
// "..", a symlinked folder) can reach a file outside it. Team and agent names
// are checked against the DNS-label pattern before they are used in a path.
// The YAML is deterministic: keys in the JSON Schema's order (the order a
// person writes them in), so an update's diff shows only the changed fields.
package specwrite

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// The operations the Agent PR Workflow accepts.
const (
	OpCreate = "create"
	OpUpdate = "update"
	OpDelete = "delete"
)

// DefaultPrompt is the prompt file used when the Agent Spec names none.
const DefaultPrompt = "prompt.md"

// StaleMessage is the refusal when agent.yaml changed after the form opened.
const StaleMessage = "the agent changed since you opened the form"

var (
	dnsLabel   = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
	promptName = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]*\.md$`)
	sha40      = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// Refusal is an input the workflow refuses. Its message is for the requester.
type Refusal struct{ Msg string }

func (r *Refusal) Error() string { return r.Msg }

func refuse(format string, args ...any) error {
	return &Refusal{fmt.Sprintf(format, args...)}
}

// IsRefusal reports whether err is a Refusal.
func IsRefusal(err error) bool {
	var r *Refusal
	return errors.As(err, &r)
}

// CheckName refuses a team or agent name that is not a lowercase DNS label
// of at most 63 characters. kind is "team" or "agent", for the message.
func CheckName(kind, name string) error {
	if len(name) > 63 || !dnsLabel.MatchString(name) {
		return refuse("%s %q is not a valid name: use lowercase letters, digits and '-', at most 63 characters, starting and ending with a letter or digit", kind, name)
	}
	return nil
}

// Request is one dispatch of the Agent PR Workflow.
type Request struct {
	Op, Team, Agent string
	// SpecJSON is the Agent Spec as a JSON object (create, update).
	SpecJSON []byte
	// Prompt is the system prompt text (create, update).
	Prompt []byte
	// BaseSHA is the git blob SHA of agent.yaml when the form was opened
	// (update, delete).
	BaseSHA string
}

// Result lists what changed, as repo-relative slash paths.
type Result struct {
	Dir     string
	Written []string
	Removed []string
}

// BlobSHA is git's object ID for a file with these bytes (SHA-1 repos), the
// same value the GitHub contents API returns as "sha".
func BlobSHA(b []byte) string {
	h := sha1.New()
	fmt.Fprintf(h, "blob %d\x00", len(b))
	h.Write(b)
	return hex.EncodeToString(h.Sum(nil))
}

// Apply carries out req in the repo at repoDir. order gives the YAML key
// order (from the JSON Schema). A refused request returns a *Refusal and
// leaves the repo untouched.
func Apply(repoDir string, order KeyOrder, req Request) (*Result, error) {
	if err := CheckName("team", req.Team); err != nil {
		return nil, err
	}
	if err := CheckName("agent", req.Agent); err != nil {
		return nil, err
	}
	switch req.Op {
	case OpCreate, OpUpdate, OpDelete:
	default:
		return nil, refuse("op %q is not create, update or delete", req.Op)
	}
	if req.Op != OpCreate && !sha40.MatchString(req.BaseSHA) {
		return nil, refuse("%s needs base_sha: the 40-character git blob SHA of agent.yaml when the form was opened (got %q)", req.Op, req.BaseSHA)
	}

	root, err := os.OpenRoot(repoDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	dir := path.Join("agents", req.Team, req.Agent)
	specPath := dir + "/agent.yaml"
	res := &Result{Dir: dir}

	// os.Root follows a symlink that stays inside the repo, so a symlinked
	// folder could still point the write at another part of it.
	for _, p := range []string{"agents", path.Join("agents", req.Team), dir} {
		if fi, err := root.Lstat(p); err == nil && !fi.IsDir() {
			return nil, refuse("%s is not a plain folder; it must be fixed by hand", p)
		}
	}

	current, err := root.ReadFile(specPath)
	exists := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s: %w", specPath, err)
	}

	switch req.Op {
	case OpCreate:
		if exists {
			return nil, refuse("agent %s/%s already exists (%s); use update to change it", req.Team, req.Agent, specPath)
		}
		if _, err := root.Lstat(dir); err == nil {
			return nil, refuse("the folder %s already exists without an agent.yaml; it must be removed by hand first", dir)
		}
	case OpUpdate, OpDelete:
		if !exists {
			return nil, refuse("agent %s/%s does not exist (no %s), so there is nothing to %s", req.Team, req.Agent, specPath, req.Op)
		}
		if got := BlobSHA(current); got != req.BaseSHA {
			return nil, refuse("%s: %s is now blob %s, the form was opened at %s. Reopen the form and make your change again", StaleMessage, specPath, got, req.BaseSHA)
		}
	}

	if req.Op == OpDelete {
		// The whole folder: agent.yaml, the prompt and catalog-info.yaml.
		files, err := listFiles(root, dir)
		if err != nil {
			return nil, err
		}
		if err := root.RemoveAll(dir); err != nil {
			return nil, err
		}
		res.Removed = files
		return res, nil
	}

	doc, err := parseSpec(req.SpecJSON)
	if err != nil {
		return nil, err
	}
	fillDefaults(doc, req.Team, req.Agent)
	prompt, _ := doc["spec"].(map[string]any)["prompt"].(string)
	if !promptName.MatchString(prompt) {
		return nil, refuse("spec.prompt %q must be a file name in the agent's folder ending in .md, like %s", prompt, DefaultPrompt)
	}
	text := normalizePrompt(req.Prompt)
	if len(bytes.TrimSpace(text)) == 0 {
		return nil, refuse("the prompt is empty")
	}
	var like []byte
	if exists {
		like = current
	}
	yml, err := EncodeLike(doc, order, like)
	if err != nil {
		return nil, err
	}

	// The old prompt file, if this update renames it.
	var oldPrompt string
	if exists {
		var old struct {
			Spec struct {
				Prompt string `yaml:"prompt"`
			} `yaml:"spec"`
		}
		if yaml.Unmarshal(current, &old) == nil && promptName.MatchString(old.Spec.Prompt) && old.Spec.Prompt != prompt {
			oldPrompt = old.Spec.Prompt
		}
	}

	if err := root.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	for _, f := range []struct {
		name string
		data []byte
	}{{specPath, yml}, {dir + "/" + prompt, text}} {
		if err := writeRegular(root, f.name, f.data); err != nil {
			return nil, err
		}
		res.Written = append(res.Written, f.name)
	}
	if oldPrompt != "" {
		if err := root.Remove(dir + "/" + oldPrompt); err == nil {
			res.Removed = append(res.Removed, dir+"/"+oldPrompt)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	return res, nil
}

// writeRegular replaces name with data, refusing to write through a symlink.
func writeRegular(root *os.Root, name string, data []byte) error {
	if fi, err := root.Lstat(name); err == nil && !fi.Mode().IsRegular() {
		return refuse("%s is not a regular file; it must be fixed by hand", name)
	}
	return root.WriteFile(name, data, 0o644)
}

func listFiles(root *os.Root, dir string) ([]string, error) {
	var files []string
	err := fs.WalkDir(root.FS(), dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			files = append(files, p)
		}
		return nil
	})
	sort.Strings(files)
	return files, err
}

// parseSpec reads the Agent Spec JSON: exactly one JSON object.
func parseSpec(b []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, refuse("spec_json is not valid JSON: %v", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, refuse("spec_json must hold exactly one JSON object")
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, refuse("spec_json must be a JSON object (the Agent Spec)")
	}
	return m, nil
}

// fillDefaults sets the fields the workflow knows when the JSON leaves them
// out: apiVersion, kind, metadata.name and .team (from the dispatch) and
// spec.prompt. A value that is present is kept as it is, so a mismatch is
// reported by agentspec validate.
func fillDefaults(doc map[string]any, team, agent string) {
	setIfAbsent := func(m map[string]any, k string, v any) {
		if _, ok := m[k]; !ok {
			m[k] = v
		}
	}
	setIfAbsent(doc, "apiVersion", "platform.agentic/v1")
	setIfAbsent(doc, "kind", "Agent")
	setIfAbsent(doc, "metadata", map[string]any{})
	if md, ok := doc["metadata"].(map[string]any); ok {
		setIfAbsent(md, "name", agent)
		setIfAbsent(md, "team", team)
	}
	setIfAbsent(doc, "spec", map[string]any{})
	if sp, ok := doc["spec"].(map[string]any); ok {
		setIfAbsent(sp, "prompt", DefaultPrompt)
	} else {
		doc["spec"] = map[string]any{"prompt": DefaultPrompt}
	}
}

// normalizePrompt makes line endings LF and ends the text with one newline.
func normalizePrompt(b []byte) []byte {
	b = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
	b = bytes.TrimRight(b, "\n")
	return append(b, '\n')
}

// KeyOrder maps a field path ("", "spec", "spec.tools[]") to its keys in the
// JSON Schema's order.
type KeyOrder map[string][]string

// LoadKeyOrder reads the key order from the Agent Spec JSON Schema. JSON is
// YAML, and a yaml.Node keeps the document's key order.
func LoadKeyOrder(schemaPath string) (KeyOrder, error) {
	b, err := os.ReadFile(schemaPath)
	if err != nil {
		return nil, err
	}
	return ParseKeyOrder(b)
}

// ParseKeyOrder is LoadKeyOrder on the schema's bytes.
func ParseKeyOrder(schema []byte) (KeyOrder, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(schema, &doc); err != nil {
		return nil, fmt.Errorf("schema: %w", err)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("schema: not a JSON object")
	}
	top := doc.Content[0]
	defs := get(top, "$defs")
	order := KeyOrder{}
	var walk func(n *yaml.Node, at string, depth int)
	walk = func(n *yaml.Node, at string, depth int) {
		if n == nil || n.Kind != yaml.MappingNode || depth > 32 {
			return
		}
		if ref := get(n, "$ref"); ref != nil && defs != nil {
			if name, ok := strings.CutPrefix(ref.Value, "#/$defs/"); ok {
				walk(get(defs, name), at, depth+1)
			}
		}
		if props := get(n, "properties"); props != nil && props.Kind == yaml.MappingNode {
			var keys []string
			for i := 0; i+1 < len(props.Content); i += 2 {
				k := props.Content[i].Value
				keys = append(keys, k)
				walk(props.Content[i+1], join(at, k), depth+1)
			}
			order[at] = keys
		}
		walk(get(n, "items"), at+"[]", depth+1)
	}
	walk(top, "", 0)
	if len(order[""]) == 0 {
		return nil, errors.New("schema: no top-level properties")
	}
	return order, nil
}

func get(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func join(at, k string) string {
	if at == "" {
		return k
	}
	return at + "." + k
}

// Encode writes doc (JSON values decoded with UseNumber) as YAML: two-space
// indents, keys in the schema's order and any others sorted after them,
// numbers exactly as written in the JSON, and strings quoted when YAML would
// read them as something else.
func Encode(doc any, order KeyOrder) ([]byte, error) {
	return EncodeLike(doc, order, nil)
}

// EncodeLike is Encode for an update of the YAML file current: every key and
// value that is still there keeps its place, its comments and its style
// (flow maps, quotes), so the diff shows only what changed. New keys follow
// in the schema's order. A current file that is not YAML is ignored.
func EncodeLike(doc any, order KeyOrder, current []byte) ([]byte, error) {
	n, err := toNode(doc, "", order)
	if err != nil {
		return nil, err
	}
	out := &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{n}}
	if len(current) > 0 {
		var old yaml.Node
		if yaml.Unmarshal(current, &old) == nil && old.Kind == yaml.DocumentNode && len(old.Content) == 1 {
			out.HeadComment, out.LineComment, out.FootComment = old.HeadComment, old.LineComment, old.FootComment
			adopt(n, old.Content[0])
		}
	}
	return encodeNode(out)
}

// adopt gives n the layout of old where they hold the same thing.
func adopt(n, old *yaml.Node) {
	if n.Kind != old.Kind {
		return
	}
	n.HeadComment, n.LineComment, n.FootComment = old.HeadComment, old.LineComment, old.FootComment
	switch n.Kind {
	case yaml.ScalarNode:
		if n.Tag == old.ShortTag() && n.Value == old.Value {
			n.Style = old.Style
		}
	case yaml.SequenceNode:
		n.Style = old.Style & yaml.FlowStyle
		for i := 0; i < len(n.Content) && i < len(old.Content); i++ {
			adopt(n.Content[i], old.Content[i])
		}
	case yaml.MappingNode:
		n.Style = old.Style & yaml.FlowStyle
		pos := map[string]int{}
		for i := 0; i+1 < len(old.Content); i += 2 {
			pos[old.Content[i].Value] = i
		}
		type pair struct{ k, v *yaml.Node }
		var kept, added []pair
		for i := 0; i+1 < len(n.Content); i += 2 {
			p := pair{n.Content[i], n.Content[i+1]}
			if j, ok := pos[p.k.Value]; ok {
				adopt(p.k, old.Content[j])
				adopt(p.v, old.Content[j+1])
				kept = append(kept, p)
			} else {
				added = append(added, p)
			}
		}
		sort.SliceStable(kept, func(a, b int) bool { return pos[kept[a].k.Value] < pos[kept[b].k.Value] })
		n.Content = n.Content[:0]
		for _, p := range append(kept, added...) {
			n.Content = append(n.Content, p.k, p.v)
		}
	}
}

func encodeNode(n *yaml.Node) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(n); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func toNode(v any, at string, order KeyOrder) (*yaml.Node, error) {
	switch v := v.(type) {
	case map[string]any:
		n := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		known := map[string]bool{}
		var keys []string
		for _, k := range order[at] {
			if _, ok := v[k]; ok {
				keys = append(keys, k)
				known[k] = true
			}
		}
		var rest []string
		for k := range v {
			if !known[k] {
				rest = append(rest, k)
			}
		}
		sort.Strings(rest)
		for _, k := range append(keys, rest...) {
			kn, err := scalar(k)
			if err != nil {
				return nil, err
			}
			vn, err := toNode(v[k], join(at, k), order)
			if err != nil {
				return nil, err
			}
			n.Content = append(n.Content, kn, vn)
		}
		return n, nil
	case []any:
		n := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		for _, e := range v {
			en, err := toNode(e, at+"[]", order)
			if err != nil {
				return nil, err
			}
			n.Content = append(n.Content, en)
		}
		return n, nil
	case json.Number:
		tag := "!!float"
		if _, err := strconv.ParseInt(v.String(), 10, 64); err == nil {
			tag = "!!int"
		}
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: v.String()}, nil
	case nil:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"}, nil
	default:
		return scalar(v)
	}
}

// scalar lets the YAML encoder pick the style, so a string such as "123",
// "true" or "null" is quoted.
func scalar(v any) (*yaml.Node, error) {
	var n yaml.Node
	if err := n.Encode(v); err != nil {
		return nil, err
	}
	return &n, nil
}
