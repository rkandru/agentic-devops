package builder

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rkandru/agentic-devops/src/agentspec/specwrite"
)

const (
	fixtureCommit = "0123456789abcdef0123456789abcdef01234567"
	helloSpec     = `apiVersion: platform.agentic/v1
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
	helloPrompt = "You say hello.\n"
)

// fixtureArchive is a GitHub-style tar.gz: a global header naming the commit,
// one top folder, the agentspec fixture Catalog, the real schema and one
// agent, plus entries the extractor must skip.
func fixtureArchive(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	add := func(name string, data []byte) {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeXGlobalHeader, Name: "pax_global_header", PAXRecords: map[string]string{"comment": fixtureCommit}}); err != nil {
		t.Fatal(err)
	}
	top := "rkandru-agentic-devops-0123456/"
	catDir := filepath.Join("..", "..", "agentspec", "testdata", "catalog")
	err := filepath.WalkDir(catDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(catDir, p)
		add(top+"catalog/"+filepath.ToSlash(rel), data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	schema, err := os.ReadFile(filepath.Join("..", "..", "..", "schemas", "agent-spec.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	add(top+SchemaPath, schema)
	add(top+"agents/demo/hello/agent.yaml", []byte(helloSpec))
	add(top+"agents/demo/hello/prompt.md", []byte(helloPrompt))
	add(top+"README.md", []byte("not wanted"))
	add(top+"agents/../../escape", []byte("must not be written"))
	if err := tw.WriteHeader(&tar.Header{Name: top + "agents/demo/link", Typeflag: tar.TypeSymlink, Linkname: "/etc"}); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type fakeDispatcher struct {
	calls []map[string]string
	err   error
}

func (f *fakeDispatcher) Dispatch(_ context.Context, inputs map[string]string) error {
	if f.err != nil {
		return f.err
	}
	f.calls = append(f.calls, inputs)
	return nil
}

type fixture struct {
	b       *Builder
	d       *fakeDispatcher
	src     *ArchiveSource
	fetches *atomic.Int32
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	archive := fixtureArchive(t)
	fetches := &atomic.Int32{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetches.Add(1)
		w.Write(archive)
	}))
	t.Cleanup(srv.Close)
	work := t.TempDir()
	src := &ArchiveSource{URL: srv.URL, Branch: "feat/x", TTL: time.Minute, WorkDir: work}
	d := &fakeDispatcher{}
	return fixture{
		b: &Builder{Source: src, Dispatcher: d, Repo: "rkandru/agentic-devops", Workflow: "agent-pr.yaml", WorkDir: work},
		d: d, src: src, fetches: fetches,
	}
}

func TestSnapshotExtractsOnlyTheRepoPartsAndCaches(t *testing.T) {
	f := newFixture(t)
	now := time.Unix(1000, 0)
	f.src.Now = func() time.Time { return now }
	snap, err := f.src.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snap.Commit != fixtureCommit || snap.Branch != "feat/x" {
		t.Errorf("commit/branch = %q %q", snap.Commit, snap.Branch)
	}
	for _, p := range []string{"README.md", "escape", "../escape", "agents/demo/link"} {
		if _, err := os.Lstat(filepath.Join(snap.Dir, p)); err == nil {
			t.Errorf("%s was extracted", p)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(snap.Dir), "escape")); err == nil {
		t.Error("a ../ entry escaped the snapshot folder")
	}
	if _, err := f.src.Snapshot(context.Background()); err != nil || f.fetches.Load() != 1 {
		t.Errorf("within the TTL: fetches = %d, err %v", f.fetches.Load(), err)
	}
	now = now.Add(2 * time.Minute)
	if _, err := f.src.Snapshot(context.Background()); err != nil || f.fetches.Load() != 2 {
		t.Errorf("after the TTL: fetches = %d, err %v", f.fetches.Load(), err)
	}
	now = now.Add(2 * time.Minute)
	if _, err := f.src.Snapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(snap.Dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the first snapshot was not removed two refreshes later: %v", err)
	}
}

func TestSnapshotDownloadFailure(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	src := &ArchiveSource{URL: srv.URL, Branch: "nope", TTL: time.Minute, WorkDir: t.TempDir()}
	if _, err := src.Snapshot(context.Background()); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("err = %v", err)
	}
}

func TestListCatalog(t *testing.T) {
	f := newFixture(t)
	v, err := f.b.ListCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if v.Commit != fixtureCommit || v.DefaultBudgetCapUsd != 50 {
		t.Errorf("commit %q cap %v", v.Commit, v.DefaultBudgetCapUsd)
	}
	access := map[string]string{}
	for _, s := range v.McpServers {
		for _, tl := range s.Tools {
			access[s.Name+"/"+tl.Name] = tl.Access
		}
	}
	if access["jenkins-mcp/get_build_log"] != "read" || access["jenkins-mcp/trigger_build"] != "write" {
		t.Errorf("tool access = %v", access)
	}
	ext := map[string]string{}
	for _, e := range v.ExternalServices {
		ext[e.Name] = e.Access
	}
	if ext["artifactory-read"] != "read" || ext["artifactory-write"] != "write" {
		t.Errorf("external = %v", ext)
	}
	var runtimes, skills, teams []string
	for _, r := range v.Runtimes {
		runtimes = append(runtimes, r.Name)
	}
	for _, s := range v.CentralSkills {
		skills = append(skills, s.Name+"@"+strings.Join(s.Versions, ","))
	}
	for _, tm := range v.Teams {
		teams = append(teams, tm.Name+":"+tm.KeyPath)
	}
	if got := strings.Join(runtimes, " "); got != "byo claude codex kagent" {
		t.Errorf("runtimes = %s", got)
	}
	if got := strings.Join(skills, " "); got != "diagnosing-bugs@v1.0,v1.2 triage@v1.0" {
		t.Errorf("skills = %s", got)
	}
	if got := strings.Join(teams, " "); got != "ci:agents/ci/ demo:agents/demo/ platform:agents/platform/" {
		t.Errorf("teams = %s", got)
	}
}

func TestGetAgentSpec(t *testing.T) {
	f := newFixture(t)
	v, err := f.b.GetAgentSpec(context.Background(), "demo", "hello")
	if err != nil {
		t.Fatal(err)
	}
	if v.BaseSHA != specwrite.BlobSHA([]byte(helloSpec)) || v.SpecYAML != helloSpec || v.Prompt != helloPrompt {
		t.Errorf("got %+v", v)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(v.SpecJSON), &doc); err != nil || doc["spec"].(map[string]any)["runtime"] != "kagent" {
		t.Errorf("spec_json %s: %v", v.SpecJSON, err)
	}
	if _, err := f.b.GetAgentSpec(context.Background(), "demo", "nope"); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("missing agent: %v", err)
	}
	if _, err := f.b.GetAgentSpec(context.Background(), "demo", "../hello"); err == nil || !strings.Contains(err.Error(), "not a valid name") {
		t.Errorf("bad name: %v", err)
	}
}

func jenkinsDraft(t *testing.T, b *Builder, allow ...string) string {
	t.Helper()
	budget := 20.0
	d, err := b.Draft(DraftInput{
		Team: "ci", Agent: "jenkins-triage", Description: "Summarises failed Jenkins builds",
		Tools:            []DraftTools{{Server: "jenkins-mcp", Allow: allow}},
		Skills:           []DraftSkill{{Name: "diagnosing-bugs", Version: "v1.0"}},
		MonthlyBudgetUsd: &budget, SmokePrompt: "List the tools you can use.",
	})
	if err != nil {
		t.Fatal(err)
	}
	return d.SpecJSON
}

const jenkinsPrompt = "You summarise failed Jenkins builds: read the build and its log, then say what failed and why."

func TestDraftThenValidateLowRisk(t *testing.T) {
	f := newFixture(t)
	js := jenkinsDraft(t, f.b, "get_build", "get_build_log")
	if !strings.Contains(js, `"runtime":"kagent"`) || strings.Contains(js, "model") {
		t.Errorf("draft = %s", js)
	}
	v, err := f.b.Validate(context.Background(), ValidateInput{Team: "ci", Agent: "jenkins-triage", SpecJSON: js, Prompt: jenkinsPrompt})
	if err != nil {
		t.Fatal(err)
	}
	if !v.Valid || v.Tier != "low-risk" || len(v.Errors) != 0 || len(v.Reasons) != 0 {
		t.Fatalf("got %+v", v)
	}
	if !strings.Contains(v.AgentYAML, "name: jenkins-triage") || !strings.Contains(v.AgentYAML, "allow: [get_build, get_build_log]") && !strings.Contains(v.AgentYAML, "- get_build_log") {
		t.Errorf("agent.yaml = %s", v.AgentYAML)
	}
	if len(f.d.calls) != 0 {
		t.Error("validate dispatched")
	}
}

func TestValidateWriteToolNeedsReview(t *testing.T) {
	f := newFixture(t)
	js := jenkinsDraft(t, f.b, "get_build", "trigger_build")
	v, err := f.b.Validate(context.Background(), ValidateInput{Team: "ci", Agent: "jenkins-triage", SpecJSON: js, Prompt: jenkinsPrompt})
	if err != nil {
		t.Fatal(err)
	}
	if !v.Valid || v.Tier != "needs-platform-review" || len(v.Reasons) != 1 || v.Reasons[0].Rule != "write-tool" {
		t.Fatalf("got %+v", v)
	}
}

func TestValidateInvalid(t *testing.T) {
	f := newFixture(t)
	cases := map[string]struct {
		in   ValidateInput
		want string
	}{
		"invented tool": {ValidateInput{Team: "ci", Agent: "j", SpecJSON: jenkinsDraft(t, f.b, "delete_everything"), Prompt: "p"}, `tool "delete_everything" does not exist`},
		"unknown server": {ValidateInput{Team: "ci", Agent: "j", Prompt: "p",
			SpecJSON: `{"spec":{"description":"d","runtime":"kagent","tools":[{"server":"jira-mcp","allow":["x"]}]}}`}, `MCP server "jira-mcp" is not in the Catalog`},
		"unregistered team": {ValidateInput{Team: "nope", Agent: "j", Prompt: "p", SpecJSON: `{"spec":{"description":"d","runtime":"kagent"}}`}, "not registered"},
		"foreign key":       {ValidateInput{Team: "ci", Agent: "j", Prompt: "p", SpecJSON: `{"spec":{"description":"d","runtime":"kagent","model":{"provider":"anthropic","name":"m","keyRef":"agents/demo/k"}}}`}, "must be under your team's path"},
		"empty prompt":      {ValidateInput{Team: "ci", Agent: "j", SpecJSON: `{"spec":{"description":"d","runtime":"kagent"}}`}, "the prompt is empty"},
		"not json":          {ValidateInput{Team: "ci", Agent: "j", Prompt: "p", SpecJSON: `spec: yaml`}, "spec_json"},
		"create existing":   {ValidateInput{Team: "demo", Agent: "hello", Prompt: "p", SpecJSON: `{"spec":{"description":"d","runtime":"kagent"}}`}, "already exists"},
		"bad name":          {ValidateInput{Team: "ci", Agent: "J;rm", Prompt: "p", SpecJSON: `{}`}, "not a valid name"},
		"update no sha":     {ValidateInput{Op: "update", Team: "demo", Agent: "hello", Prompt: "p", SpecJSON: `{}`}, "needs base_sha"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			v, err := f.b.Validate(context.Background(), c.in)
			if err != nil {
				t.Fatal(err)
			}
			if v.Valid || v.Tier != "" || !strings.Contains(strings.Join(v.Errors, "\n"), c.want) {
				t.Errorf("want an error containing %q, got %+v", c.want, v)
			}
		})
	}
}

func TestEditGoesThroughBaseSHA(t *testing.T) {
	f := newFixture(t)
	cur, err := f.b.GetAgentSpec(context.Background(), "demo", "hello")
	if err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(cur.SpecJSON, "Says hello", "Says hello twice", 1)
	stale := strings.Repeat("a", 40)
	v, _ := f.b.Validate(context.Background(), ValidateInput{Op: "update", Team: "demo", Agent: "hello", SpecJSON: edited, Prompt: cur.Prompt, BaseSHA: stale})
	if v.Valid || !strings.Contains(strings.Join(v.Errors, ""), specwrite.StaleMessage) {
		t.Errorf("stale base_sha: %+v", v)
	}
	if _, err := f.b.OpenPR(context.Background(), OpenPRInput{Op: "update", Team: "demo", Agent: "hello", SpecJSON: edited, Prompt: cur.Prompt, BaseSHA: stale, Requester: "user:default/dev"}, ""); err == nil || !strings.Contains(err.Error(), specwrite.StaleMessage) {
		t.Errorf("open_pr with a stale base_sha: %v", err)
	}
	v, _ = f.b.Validate(context.Background(), ValidateInput{Op: "update", Team: "demo", Agent: "hello", SpecJSON: edited, Prompt: cur.Prompt, BaseSHA: cur.BaseSHA})
	if !v.Valid || v.Tier != "low-risk" || !strings.Contains(v.AgentYAML, "Says hello twice") {
		t.Errorf("current base_sha: %+v", v)
	}
	out, err := f.b.OpenPR(context.Background(), OpenPRInput{Op: "update", Team: "demo", Agent: "hello", SpecJSON: edited, Prompt: cur.Prompt, BaseSHA: cur.BaseSHA, Requester: "user:default/dev"}, "")
	if err != nil || !out.Dispatched {
		t.Fatalf("open_pr update: %v", err)
	}
	if got := f.d.calls[0]; got["op"] != "update" || got["base_sha"] != cur.BaseSHA || got["spec_json"] != edited {
		t.Errorf("dispatched %v", got)
	}
	// Delete also needs the current base_sha, and sends no spec.
	if _, err := f.b.OpenPR(context.Background(), OpenPRInput{Op: "delete", Team: "demo", Agent: "hello", BaseSHA: stale, Requester: "user:dev"}, ""); err == nil {
		t.Error("delete with a stale base_sha was dispatched")
	}
	out, err = f.b.OpenPR(context.Background(), OpenPRInput{Op: "delete", Team: "demo", Agent: "hello", BaseSHA: cur.BaseSHA, Requester: "user:dev"}, "")
	if err != nil || out.Tier != "low-risk" {
		t.Fatalf("delete: %v %+v", err, out)
	}
	if got := f.d.calls[1]; got["op"] != "delete" || got["spec_json"] != "" || got["prompt"] != "" || got["base_sha"] != cur.BaseSHA {
		t.Errorf("dispatched %v", got)
	}
}

func TestOpenPR(t *testing.T) {
	f := newFixture(t)
	js := jenkinsDraft(t, f.b, "get_build", "get_build_log")
	in := OpenPRInput{Team: "ci", Agent: "jenkins-triage", SpecJSON: js, Prompt: jenkinsPrompt, Requester: "user:default/jdoe"}

	bad := in
	bad.SpecJSON = jenkinsDraft(t, f.b, "made_up_tool")
	if _, err := f.b.OpenPR(context.Background(), bad, ""); err == nil || !strings.Contains(err.Error(), "does not validate") {
		t.Errorf("invalid spec: %v", err)
	}
	for _, r := range []string{"", "jdoe", "user:default/j doe", "user:default/$(id)"} {
		bad := in
		bad.Requester = r
		if _, err := f.b.OpenPR(context.Background(), bad, ""); err == nil || !strings.Contains(err.Error(), "requester") {
			t.Errorf("requester %q: %v", r, err)
		}
	}
	if len(f.d.calls) != 0 {
		t.Fatalf("refusals dispatched: %v", f.d.calls)
	}

	out, err := f.b.OpenPR(context.Background(), in, "")
	if err != nil {
		t.Fatal(err)
	}
	if !out.Dispatched || out.Tier != "low-risk" || out.BaseBranch != "feat/x" {
		t.Errorf("out = %+v", out)
	}
	want := map[string]string{"op": "create", "team": "ci", "agent": "jenkins-triage", "spec_json": js, "prompt": jenkinsPrompt,
		"requester": "user:default/jdoe", "base_branch": "feat/x", "dry_run": "false"}
	got := f.d.calls[0]
	if len(got) != len(want) {
		t.Errorf("inputs = %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("input %s = %q, want %q", k, got[k], v)
		}
	}

	// A trusted identity (a header set by a proxy) wins, and a different
	// requester argument is refused.
	if _, err := f.b.OpenPR(context.Background(), in, "user:default/alice"); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Errorf("mismatch: %v", err)
	}
	noArg := in
	noArg.Requester = ""
	if out, err := f.b.OpenPR(context.Background(), noArg, "user:default/alice"); err != nil || out.Requester != "user:default/alice" {
		t.Errorf("trusted requester: %v %+v", err, out)
	}

	f.d.err = ErrNoCredential
	if _, err := f.b.OpenPR(context.Background(), in, ""); !errors.Is(err, ErrNoCredential) {
		t.Errorf("no credential: %v", err)
	}
}
