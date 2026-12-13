package specwrite

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const repoRoot = "../../.."

func loadOrder(t *testing.T) KeyOrder {
	t.Helper()
	o, err := LoadKeyOrder(filepath.Join(repoRoot, "schemas", "agent-spec.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	return o
}

// yamlToJSON reads a YAML Agent Spec the way Backstage would send it: as JSON.
func yamlToJSON(t *testing.T, b []byte) []byte {
	t.Helper()
	var v any
	if err := yaml.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	j, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

// tree lists every file under dir with its contents.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	m := map[string]string{}
	err := filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		switch {
		case fi.Mode()&os.ModeSymlink != 0:
			l, _ := os.Readlink(p)
			m[rel] = "-> " + l
		case fi.Mode().IsRegular():
			b, _ := os.ReadFile(p)
			m[rel] = string(b)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func write(t *testing.T, path, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

const helloJSON = `{"apiVersion":"platform.agentic/v1","kind":"Agent","metadata":{"name":"x","team":"demo"},
 "spec":{"description":"d","runtime":"kagent","prompt":"prompt.md","limits":{"monthlyBudgetUsd":5}}}`

func TestKeyOrderFollowsTheSchema(t *testing.T) {
	o := loadOrder(t)
	for at, want := range map[string][]string{
		"":                      {"apiVersion", "kind", "metadata", "spec"},
		"metadata":              {"name", "team"},
		"spec.model":            {"provider", "name", "keyRef"},
		"spec.skills[]":         {"central", "git"},
		"spec.skills[].git":     {"url", "commit", "path"},
		"spec.tools[]":          {"server", "allow"},
		"spec.limits":           {"monthlyBudgetUsd"},
		"spec.skills[].central": {"name", "version"},
	} {
		if !reflect.DeepEqual(o[at], want) {
			t.Errorf("order[%q] = %v, want %v", at, o[at], want)
		}
	}
	if got := o["spec"][:3]; !reflect.DeepEqual(got, []string{"description", "runtime", "model"}) {
		t.Errorf("order[spec] starts %v", got)
	}
}

// Every hand-written Agent Spec sent back unchanged (as Backstage's Edit form
// does) comes out byte for byte the same, comments and flow maps included, so
// an update's diff shows only the fields that changed. hello, written in the
// schema's order, also needs no template. The one exception is the YAML
// emitter's: it single-quotes a URL inside a flow map ({url: 'https://...'}),
// so the first edit of such a line adds quotes.
func TestEncodeReproducesHandWrittenSpecs(t *testing.T) {
	o := loadOrder(t)
	paths, _ := filepath.Glob(filepath.Join(repoRoot, "agents", "*", "*", "agent.yaml"))
	more, _ := filepath.Glob(filepath.Join(repoRoot, "src", "agentspec", "testdata", "agents", "*", "*", "agent.yaml"))
	paths = append(paths, more...)
	if len(paths) < 3 {
		t.Fatalf("found only %d Agent Specs", len(paths))
	}
	for _, p := range paths {
		want, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		doc, err := parseSpec(yamlToJSON(t, want))
		if err != nil {
			t.Fatal(err)
		}
		got, err := EncodeLike(doc, o, want)
		if err != nil {
			t.Fatal(err)
		}
		if g := strings.ReplaceAll(string(got), "'https://", "https://"); strings.ReplaceAll(g, "', ", ", ") != string(want) &&
			strings.ReplaceAll(strings.ReplaceAll(g, "'}", "}"), "', ", ", ") != string(want) {
			t.Errorf("%s: EncodeLike differs from the file\n--- got\n%s--- want\n%s", p, got, want)
		}
	}
	hello, _ := os.ReadFile(filepath.Join(repoRoot, "agents/demo/hello/agent.yaml"))
	doc, _ := parseSpec(yamlToJSON(t, hello))
	if got, _ := Encode(doc, o); string(got) != string(hello) {
		t.Errorf("hello in schema order:\n%s", got)
	}
}

func TestEncodeLikeKeepsLayoutAroundAChange(t *testing.T) {
	o := loadOrder(t)
	current := `# yaml-language-server: $schema=../../../schemas/agent-spec.schema.json
apiVersion: platform.agentic/v1
kind: Agent
metadata: {name: x, team: demo}
spec:
  description: "old" # why
  runtime: kagent
  prompt: prompt.md
  tools:
    - server: grafana-mcp
      allow: [a, b]
`
	in := `{"apiVersion":"platform.agentic/v1","kind":"Agent","metadata":{"name":"x","team":"demo"},
	  "spec":{"description":"new","runtime":"kagent","prompt":"prompt.md","limits":{"monthlyBudgetUsd":3},
	  "tools":[{"server":"grafana-mcp","allow":["a","b","c"]}]}}`
	doc, err := parseSpec([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	got, err := EncodeLike(doc, o, []byte(current))
	if err != nil {
		t.Fatal(err)
	}
	want := `# yaml-language-server: $schema=../../../schemas/agent-spec.schema.json
apiVersion: platform.agentic/v1
kind: Agent
metadata: {name: x, team: demo}
spec:
  description: new # why
  runtime: kagent
  prompt: prompt.md
  tools:
    - server: grafana-mcp
      allow: [a, b, c]
  limits:
    monthlyBudgetUsd: 3
`
	if string(got) != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestEncodeIsDeterministic(t *testing.T) {
	o := loadOrder(t)
	a := `{"spec":{"tools":[{"allow":["b","a"],"server":"s"}],"runtime":"kagent","description":"d","prompt":"prompt.md",
	  "skills":[{"git":{"path":"p","commit":"1234567890123456789012345678901234567890","url":"https://x"}}],
	  "limits":{"monthlyBudgetUsd":7.50}},"zzz":true,"metadata":{"team":"demo","name":"x"},"kind":"Agent","apiVersion":"platform.agentic/v1"}`
	b := `{"apiVersion":"platform.agentic/v1","kind":"Agent","zzz":true,"metadata":{"name":"x","team":"demo"},"spec":{"description":"d",
	  "runtime":"kagent","prompt":"prompt.md","skills":[{"git":{"url":"https://x","commit":"1234567890123456789012345678901234567890","path":"p"}}],
	  "tools":[{"server":"s","allow":["b","a"]}],"limits":{"monthlyBudgetUsd":7.50}}}`
	var outs []string
	for _, in := range []string{a, b, a} {
		doc, err := parseSpec([]byte(in))
		if err != nil {
			t.Fatal(err)
		}
		y, err := Encode(doc, o)
		if err != nil {
			t.Fatal(err)
		}
		outs = append(outs, string(y))
	}
	if outs[0] != outs[1] || outs[0] != outs[2] {
		t.Fatalf("different YAML for the same Agent Spec:\n%s\n%s", outs[0], outs[1])
	}
	want := `apiVersion: platform.agentic/v1
kind: Agent
metadata:
  name: x
  team: demo
spec:
  description: d
  runtime: kagent
  prompt: prompt.md
  skills:
    - git:
        url: https://x
        commit: "1234567890123456789012345678901234567890"
        path: p
  tools:
    - server: s
      allow:
        - b
        - a
  limits:
    monthlyBudgetUsd: 7.50
zzz: true
`
	if outs[0] != want {
		t.Errorf("got\n%s\nwant\n%s", outs[0], want)
	}
}

func TestBlobSHAMatchesGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	for _, s := range []string{"", "hello\n", "apiVersion: x\n\x00binary"} {
		cmd := exec.Command("git", "hash-object", "--stdin")
		cmd.Stdin = strings.NewReader(s)
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		if got, want := BlobSHA([]byte(s)), strings.TrimSpace(string(out)); got != want {
			t.Errorf("BlobSHA(%q) = %s, git says %s", s, got, want)
		}
	}
}

func TestApply(t *testing.T) {
	o := loadOrder(t)
	hello := `apiVersion: platform.agentic/v1
kind: Agent
metadata:
  name: hello
  team: demo
spec:
  description: Says hello
  runtime: kagent
  prompt: prompt.md
  limits:
    monthlyBudgetUsd: 5
`
	setup := func(t *testing.T) string {
		repo := t.TempDir()
		write(t, filepath.Join(repo, "agents/demo/hello/agent.yaml"), hello)
		write(t, filepath.Join(repo, "agents/demo/hello/prompt.md"), "Say hello.\n")
		write(t, filepath.Join(repo, "agents/demo/hello/catalog-info.yaml"), "generated\n")
		write(t, filepath.Join(repo, "README.md"), "repo\n")
		return repo
	}
	helloSHA := BlobSHA([]byte(hello))

	t.Run("create", func(t *testing.T) {
		repo := setup(t)
		res, err := Apply(repo, o, Request{Op: OpCreate, Team: "demo", Agent: "new",
			SpecJSON: []byte(`{"spec":{"description":"New","runtime":"kagent"}}`), Prompt: []byte("Be useful.\r\nTwo lines.\n\n\n")})
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"agents/demo/new/agent.yaml", "agents/demo/new/prompt.md"}; !reflect.DeepEqual(res.Written, want) {
			t.Errorf("written %v", res.Written)
		}
		got := tree(t, repo)
		if want := "apiVersion: platform.agentic/v1\nkind: Agent\nmetadata:\n  name: new\n  team: demo\nspec:\n  description: New\n  runtime: kagent\n  prompt: prompt.md\n"; got["agents/demo/new/agent.yaml"] != want {
			t.Errorf("agent.yaml:\n%s", got["agents/demo/new/agent.yaml"])
		}
		if got["agents/demo/new/prompt.md"] != "Be useful.\nTwo lines.\n" {
			t.Errorf("prompt.md: %q", got["agents/demo/new/prompt.md"])
		}
	})

	t.Run("update changes only the changed field", func(t *testing.T) {
		repo := setup(t)
		in := strings.Replace(string(yamlToJSON(t, []byte(hello))), `"monthlyBudgetUsd":5`, `"monthlyBudgetUsd":9`, 1)
		if _, err := Apply(repo, o, Request{Op: OpUpdate, Team: "demo", Agent: "hello", BaseSHA: helloSHA,
			SpecJSON: []byte(in), Prompt: []byte("Say hello.")}); err != nil {
			t.Fatal(err)
		}
		got := tree(t, repo)
		if want := strings.Replace(hello, "monthlyBudgetUsd: 5", "monthlyBudgetUsd: 9", 1); got["agents/demo/hello/agent.yaml"] != want {
			t.Errorf("agent.yaml:\n%s", got["agents/demo/hello/agent.yaml"])
		}
		if got["agents/demo/hello/prompt.md"] != "Say hello.\n" {
			t.Errorf("prompt.md changed: %q", got["agents/demo/hello/prompt.md"])
		}
	})

	t.Run("update renames the prompt", func(t *testing.T) {
		repo := setup(t)
		in := strings.Replace(string(yamlToJSON(t, []byte(hello))), `"prompt.md"`, `"system.md"`, 1)
		res, err := Apply(repo, o, Request{Op: OpUpdate, Team: "demo", Agent: "hello", BaseSHA: helloSHA, SpecJSON: []byte(in), Prompt: []byte("Hi")})
		if err != nil {
			t.Fatal(err)
		}
		got := tree(t, repo)
		if _, ok := got["agents/demo/hello/prompt.md"]; ok || got["agents/demo/hello/system.md"] != "Hi\n" {
			t.Errorf("files: %v", got)
		}
		if !reflect.DeepEqual(res.Removed, []string{"agents/demo/hello/prompt.md"}) {
			t.Errorf("removed %v", res.Removed)
		}
	})

	t.Run("delete removes the folder", func(t *testing.T) {
		repo := setup(t)
		res, err := Apply(repo, o, Request{Op: OpDelete, Team: "demo", Agent: "hello", BaseSHA: helloSHA})
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"agents/demo/hello/agent.yaml", "agents/demo/hello/catalog-info.yaml", "agents/demo/hello/prompt.md"}
		if !reflect.DeepEqual(res.Removed, want) {
			t.Errorf("removed %v", res.Removed)
		}
		if got := tree(t, repo); !reflect.DeepEqual(keys(got), []string{"README.md"}) {
			t.Errorf("left %v", keys(got))
		}
	})

	okSpec := []byte(`{"spec":{"description":"d","runtime":"kagent"}}`)
	for _, tc := range []struct {
		name string
		req  Request
		want string
	}{
		{"stale base_sha on update", Request{Op: OpUpdate, Team: "demo", Agent: "hello", BaseSHA: strings.Repeat("a", 40), SpecJSON: okSpec, Prompt: []byte("p")}, StaleMessage},
		{"stale base_sha on delete", Request{Op: OpDelete, Team: "demo", Agent: "hello", BaseSHA: strings.Repeat("b", 40)}, StaleMessage},
		{"update without base_sha", Request{Op: OpUpdate, Team: "demo", Agent: "hello", SpecJSON: okSpec, Prompt: []byte("p")}, "needs base_sha"},
		{"create of an existing agent", Request{Op: OpCreate, Team: "demo", Agent: "hello", SpecJSON: okSpec, Prompt: []byte("p")}, "already exists"},
		{"update of a missing agent", Request{Op: OpUpdate, Team: "demo", Agent: "gone", BaseSHA: helloSHA, SpecJSON: okSpec, Prompt: []byte("p")}, "does not exist"},
		{"delete of a missing agent", Request{Op: OpDelete, Team: "demo", Agent: "gone", BaseSHA: helloSHA}, "does not exist"},
		{"unknown op", Request{Op: "rename", Team: "demo", Agent: "x"}, `op "rename"`},
		{"spec not JSON", Request{Op: OpCreate, Team: "demo", Agent: "x", SpecJSON: []byte(`apiVersion: v1`), Prompt: []byte("p")}, "not valid JSON"},
		{"spec not an object", Request{Op: OpCreate, Team: "demo", Agent: "x", SpecJSON: []byte(`["a"]`), Prompt: []byte("p")}, "must be a JSON object"},
		{"two JSON values", Request{Op: OpCreate, Team: "demo", Agent: "x", SpecJSON: []byte(`{} {}`), Prompt: []byte("p")}, "exactly one"},
		{"empty prompt", Request{Op: OpCreate, Team: "demo", Agent: "x", SpecJSON: okSpec, Prompt: []byte(" \n")}, "prompt is empty"},
		{"prompt file outside the folder", Request{Op: OpCreate, Team: "demo", Agent: "x", SpecJSON: []byte(`{"spec":{"prompt":"../../../README.md"}}`), Prompt: []byte("p")}, "spec.prompt"},
		{"prompt file not markdown", Request{Op: OpCreate, Team: "demo", Agent: "x", SpecJSON: []byte(`{"spec":{"prompt":"agent.yaml"}}`), Prompt: []byte("p")}, "spec.prompt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := setup(t)
			before := tree(t, repo)
			_, err := Apply(repo, o, tc.req)
			if err == nil || !IsRefusal(err) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want a refusal containing %q", err, tc.want)
			}
			if after := tree(t, repo); !reflect.DeepEqual(before, after) {
				t.Errorf("the repo changed:\n%v\n%v", keys(before), keys(after))
			}
		})
	}

	t.Run("symlinked folder", func(t *testing.T) {
		repo := setup(t)
		if err := os.Symlink("../.github", filepath.Join(repo, "agents", "evil")); err != nil {
			t.Fatal(err)
		}
		os.MkdirAll(filepath.Join(repo, ".github"), 0o755)
		_, err := Apply(repo, o, Request{Op: OpCreate, Team: "evil", Agent: "x", SpecJSON: okSpec, Prompt: []byte("p")})
		if err == nil || !strings.Contains(err.Error(), "not a plain folder") {
			t.Fatalf("err = %v", err)
		}
		if _, err := os.Stat(filepath.Join(repo, ".github", "x")); err == nil {
			t.Error("wrote through the symlink")
		}
	})
}

// Hostile names are refused before they reach a path, and hostile text is
// written literally: nothing in an input is ever run.
func TestHostileInput(t *testing.T) {
	o := loadOrder(t)
	canary := filepath.Join(t.TempDir(), "pwned")
	for _, name := range []string{
		"../x", "..", ".", "x/../../y", "a/b", "$(touch " + canary + ")", "`touch " + canary + "`",
		"x;touch " + canary, "x && touch " + canary, "x|y", "-x", "x-", "X", "", " x", "x\n", "x\x00",
		strings.Repeat("a", 64), "é",
	} {
		for _, field := range []string{"team", "agent"} {
			repo := t.TempDir()
			write(t, filepath.Join(repo, "agents/demo/keep/agent.yaml"), "keep\n")
			req := Request{Op: OpCreate, Team: "demo", Agent: "ok", SpecJSON: []byte(`{}`), Prompt: []byte("p")}
			if field == "team" {
				req.Team = name
			} else {
				req.Agent = name
			}
			_, err := Apply(repo, o, req)
			if err == nil || !strings.Contains(err.Error(), "is not a valid name") {
				t.Errorf("%s %q: err = %v", field, name, err)
			}
			if got := keys(tree(t, repo)); !reflect.DeepEqual(got, []string{"agents/demo/keep/agent.yaml"}) {
				t.Errorf("%s %q: repo now has %v", field, name, got)
			}
		}
	}

	repo := t.TempDir()
	hostile := "$(touch " + canary + ")\n`touch " + canary + "`\n'; touch " + canary + "; '\n${IFS}../../etc/passwd\n"
	spec := map[string]any{"spec": map[string]any{"description": hostile, "runtime": "kagent"}}
	j, _ := json.Marshal(spec)
	if _, err := Apply(repo, o, Request{Op: OpCreate, Team: "demo", Agent: "lit", SpecJSON: j, Prompt: []byte(hostile)}); err != nil {
		t.Fatal(err)
	}
	got := tree(t, repo)
	if got["agents/demo/lit/prompt.md"] != hostile {
		t.Errorf("prompt not literal: %q", got["agents/demo/lit/prompt.md"])
	}
	var back struct {
		Spec struct {
			Description string `yaml:"description"`
		} `yaml:"spec"`
	}
	if err := yaml.Unmarshal([]byte(got["agents/demo/lit/agent.yaml"]), &back); err != nil || back.Spec.Description != hostile {
		t.Errorf("description not literal (%v): %q", err, back.Spec.Description)
	}
	if _, err := os.Stat(canary); err == nil {
		t.Error("an input was executed")
	}
}

func keys(m map[string]string) []string {
	var ks []string
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}
