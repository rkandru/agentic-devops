package github

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rkandru/agentic-devops/src/factory-dispatcher/dispatcher"
)

const repo = "o/r"

// fakeAPI answers the GitHub REST calls the Forge makes and records them.
type fakeAPI struct {
	mu     sync.Mutex
	calls  []string
	routes map[string]func(w http.ResponseWriter, r *http.Request, body map[string]any)
}

func (a *fakeAPI) called() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.calls...)
}

func (a *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	key := r.Method + " " + r.URL.Path
	a.mu.Lock()
	a.calls = append(a.calls, key)
	h, ok := a.routes[key]
	a.mu.Unlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	h(w, r, body)
}

func jsonReply(v any) func(http.ResponseWriter, *http.Request, map[string]any) {
	return func(w http.ResponseWriter, _ *http.Request, _ map[string]any) {
		_ = json.NewEncoder(w).Encode(v)
	}
}

func newForge(t *testing.T, api *fakeAPI, remote string) *Forge {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pemKey := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	api.routes["GET /repos/o/r/installation"] = jsonReply(map[string]any{"id": 7})
	api.routes["POST /app/installations/7/access_tokens"] = jsonReply(map[string]any{
		"token": "tok", "expires_at": time.Now().Add(time.Hour).Format(time.RFC3339)})
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	f, err := New(Config{AppID: 42, PrivateKeyPEM: pemKey, CacheDir: t.TempDir(), BaseURL: srv.URL,
		RemoteURL: func(string) string { return remote }})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// remoteWithCommit makes a bare repo with one commit on main and returns it, a
// clone to work in, and the commit.
func remoteWithCommit(t *testing.T) (bare, work, base string) {
	t.Helper()
	bare = filepath.Join(t.TempDir(), "remote.git")
	if out, err := exec.Command("git", "init", "-q", "--bare", "-b", "main", bare).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	work = t.TempDir()
	git(t, work, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(work, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, work, "add", "-A")
	git(t, work, "commit", "-q", "-m", "initial")
	git(t, work, "push", "-q", bare, "main")
	return bare, work, git(t, work, "rev-parse", "HEAD")
}

func TestTicketsCarryOpenBlockingEdgesAndComments(t *testing.T) {
	api := &fakeAPI{routes: map[string]func(http.ResponseWriter, *http.Request, map[string]any){}}
	api.routes["GET /repos/o/r/issues"] = jsonReply([]map[string]any{
		{"number": 3, "title": "T", "body": "B", "state": "open", "created_at": "2026-10-01T00:00:00Z",
			"labels": []map[string]any{{"name": "ready-for-agent"}}},
		{"number": 4, "title": "a PR", "state": "open", "pull_request": map[string]any{}},
	})
	api.routes["GET /repos/o/r/issues/3/comments"] = jsonReply([]map[string]any{{"body": "hi", "user": map[string]any{"login": "rahul"}}})
	api.routes["GET /repos/o/r/issues/3/dependencies/blocked_by"] = jsonReply([]map[string]any{
		{"number": 1, "state": "open", "repository_url": "https://api.github.com/repos/o/r"},
		{"number": 2, "state": "closed", "repository_url": "https://api.github.com/repos/o/r"},
	})
	f := newForge(t, api, "unused")
	got, err := f.ListTickets(context.Background(), repo, "ready-for-agent")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Number != 3 || !got[0].HasLabel("ready-for-agent") {
		t.Fatalf("tickets = %+v", got)
	}
	if fmt.Sprint(got[0].BlockedBy) != "[1]" {
		t.Errorf("BlockedBy = %v, want only the open blocker", got[0].BlockedBy)
	}
	if len(got[0].Comments) != 1 || got[0].Comments[0].Author != "rahul" {
		t.Errorf("comments = %+v", got[0].Comments)
	}

	api.routes["GET /repos/o/r/issues/3/dependencies/blocked_by"] = jsonReply([]map[string]any{
		{"number": 9, "state": "open", "repository_url": "https://api.github.com/repos/o/other"},
	})
	if _, err := f.GetTicket(context.Background(), repo, 3); err == nil {
		t.Error("a blocker in another repo must fail the Ticket, not be ignored")
	}
}

func TestGetTicketReturnsClosedTickets(t *testing.T) {
	api := &fakeAPI{routes: map[string]func(http.ResponseWriter, *http.Request, map[string]any){}}
	api.routes["GET /repos/o/r/issues/5"] = jsonReply(map[string]any{"number": 5, "state": "closed"})
	api.routes["GET /repos/o/r/issues/5/comments"] = jsonReply([]any{})
	api.routes["GET /repos/o/r/issues/5/dependencies/blocked_by"] = jsonReply([]any{})
	tk, err := newForge(t, api, "unused").GetTicket(context.Background(), repo, 5)
	if err != nil || !tk.Closed {
		t.Fatalf("ticket = %+v, err = %v", tk, err)
	}
}

func TestReplaceLabelAddsBeforeRemoving(t *testing.T) {
	api := &fakeAPI{routes: map[string]func(http.ResponseWriter, *http.Request, map[string]any){}}
	api.routes["POST /repos/o/r/issues/3/labels"] = jsonReply([]any{})
	api.routes["DELETE /repos/o/r/issues/3/labels/ready-for-agent"] = func(w http.ResponseWriter, _ *http.Request, _ map[string]any) {
		http.NotFound(w, nil) // already gone: not an error
	}
	f := newForge(t, api, "unused")
	if err := f.ReplaceLabel(context.Background(), repo, 3, "ready-for-agent", "agent-running"); err != nil {
		t.Fatal(err)
	}
	calls := api.called()
	n := len(calls)
	if calls[n-2] != "POST /repos/o/r/issues/3/labels" || calls[n-1] != "DELETE /repos/o/r/issues/3/labels/ready-for-agent" {
		t.Errorf("calls = %v", calls)
	}
}

func TestReadFileUsesTheDefaultBranch(t *testing.T) {
	api := &fakeAPI{routes: map[string]func(http.ResponseWriter, *http.Request, map[string]any){}}
	api.routes["GET /repos/o/r/contents/factory-contract.yaml"] = func(w http.ResponseWriter, r *http.Request, _ map[string]any) {
		if r.URL.Query().Has("ref") {
			t.Error("ReadFile must not pin a ref")
		}
		w.Write([]byte("version: 1"))
	}
	f := newForge(t, api, "unused")
	data, ok, err := f.ReadFile(context.Background(), repo, "factory-contract.yaml")
	if err != nil || !ok || string(data) != "version: 1" {
		t.Fatalf("got %q %v %v", data, ok, err)
	}
	if _, ok, err := f.ReadFile(context.Background(), repo, "missing"); ok || err != nil {
		t.Errorf("missing file: ok=%v err=%v", ok, err)
	}
}

func TestSubmissionPathsAndPush(t *testing.T) {
	bare, work, base := remoteWithCommit(t)
	// A Coder renames a file, then puts a protected one back.
	git(t, work, "mv", "a.txt", "b.txt")
	git(t, work, "commit", "-q", "-m", "rename")
	if err := os.MkdirAll(filepath.Join(work, ".github"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(work, ".github", "x"), []byte("x"), 0o644)
	git(t, work, "add", "-A")
	git(t, work, "commit", "-q", "-m", "add x")
	git(t, work, "rm", "-q", "-r", ".github")
	git(t, work, "commit", "-q", "-m", "remove x")
	bundleFile := filepath.Join(t.TempDir(), "s.bundle")
	git(t, work, "bundle", "create", "-q", bundleFile, "HEAD", "^"+base)
	bundle, _ := os.ReadFile(bundleFile)
	head := git(t, work, "rev-parse", "HEAD")

	api := &fakeAPI{routes: map[string]func(http.ResponseWriter, *http.Request, map[string]any){}}
	f := newForge(t, api, bare)

	paths, err := f.SubmissionPaths(context.Background(), repo, base, bundle)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, p := range paths {
		got[p] = true
	}
	for _, want := range []string{"a.txt", "b.txt", ".github/x"} {
		if !got[want] {
			t.Errorf("paths %v missing %s", paths, want)
		}
	}

	pushed, err := f.PushSubmission(context.Background(), repo, "agent/3", bundle)
	if err != nil || pushed != head {
		t.Fatalf("pushed %q err %v, want %s", pushed, err, head)
	}
	if got := git(t, bare, "rev-parse", "refs/heads/agent/3"); got != head {
		t.Errorf("remote branch = %s", got)
	}
	// The same Submission again is a no-op, not an error.
	if _, err := f.PushSubmission(context.Background(), repo, "agent/3", bundle); err != nil {
		t.Errorf("repeat push: %v", err)
	}
	// A bundle that does not build on a commit GitHub has is refused.
	other := t.TempDir()
	git(t, other, "init", "-q", "-b", "main")
	git(t, other, "commit", "-q", "--allow-empty", "-m", "one")
	git(t, other, "commit", "-q", "--allow-empty", "-m", "two")
	ofile := filepath.Join(t.TempDir(), "o.bundle")
	git(t, other, "bundle", "create", "-q", ofile, "HEAD", "^HEAD~1")
	obundle, _ := os.ReadFile(ofile)
	if _, err := f.PushSubmission(context.Background(), repo, "agent/4", obundle); err == nil {
		t.Error("a bundle on an unknown base must be refused")
	}
}

func TestUpsertPullRequestCreatesThenMarksReady(t *testing.T) {
	api := &fakeAPI{routes: map[string]func(http.ResponseWriter, *http.Request, map[string]any){}}
	created := false
	var graphql string
	api.routes["GET /repos/o/r"] = jsonReply(map[string]any{"default_branch": "trunk"})
	api.routes["GET /repos/o/r/pulls"] = func(w http.ResponseWriter, r *http.Request, _ map[string]any) {
		if r.URL.Query().Get("head") != "o:agent/3" {
			t.Errorf("head = %q", r.URL.Query().Get("head"))
		}
		if !created {
			json.NewEncoder(w).Encode([]any{})
			return
		}
		json.NewEncoder(w).Encode([]any{map[string]any{"number": 8, "node_id": "PR_x", "html_url": "u", "draft": true}})
	}
	api.routes["POST /repos/o/r/pulls"] = func(w http.ResponseWriter, _ *http.Request, body map[string]any) {
		if body["base"] != "trunk" || body["draft"] != true || body["head"] != "agent/3" {
			t.Errorf("create body = %v", body)
		}
		created = true
		json.NewEncoder(w).Encode(map[string]any{"number": 8, "node_id": "PR_x", "html_url": "u", "draft": true})
	}
	api.routes["PATCH /repos/o/r/pulls/8"] = jsonReply(map[string]any{})
	api.routes["POST /graphql"] = func(w http.ResponseWriter, _ *http.Request, body map[string]any) {
		graphql, _ = body["query"].(string)
		json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{}})
	}
	f := newForge(t, api, "unused")
	pr, err := f.UpsertPullRequest(context.Background(), dispatcher.PullRequest{Repo: repo, Head: "agent/3", Title: "T", Draft: true})
	if err != nil || pr.Number != 8 || pr.URL != "u" {
		t.Fatalf("pr = %+v err = %v", pr, err)
	}
	if graphql != "" {
		t.Error("creating a draft must not call GraphQL")
	}
	if _, err := f.UpsertPullRequest(context.Background(), dispatcher.PullRequest{Repo: repo, Head: "agent/3", Title: "T", Draft: false}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(graphql, "markPullRequestReadyForReview") {
		t.Errorf("graphql = %q", graphql)
	}
}

func TestCheckRuns(t *testing.T) {
	api := &fakeAPI{routes: map[string]func(http.ResponseWriter, *http.Request, map[string]any){}}
	api.routes["GET /repos/o/r/commits/abc/check-runs"] = jsonReply(map[string]any{"check_runs": []map[string]any{
		{"id": 1, "name": "ci-gate", "status": "completed", "conclusion": "failure"},
		{"id": 2, "name": "lint", "status": "completed", "conclusion": "success"},
		{"id": 3, "name": "slow", "status": "in_progress"},
	}})
	api.routes["GET /repos/o/r/actions/jobs/1/logs"] = func(w http.ResponseWriter, _ *http.Request, _ map[string]any) {
		w.Write([]byte("line1\nFAIL: test.sh\n"))
	}
	f := newForge(t, api, "unused")
	got, err := f.CheckRuns(context.Background(), repo, "abc", []string{"ci-gate", "lint", "slow", "never"})
	if err != nil {
		t.Fatal(err)
	}
	want := []dispatcher.CheckState{dispatcher.CheckFailed, dispatcher.CheckPassed, dispatcher.CheckPending, dispatcher.CheckPending}
	for i, w := range want {
		if got[i].State != w {
			t.Errorf("%s = %s, want %s", got[i].Name, got[i].State, w)
		}
	}
	if !strings.Contains(got[0].LogTail, "FAIL: test.sh") {
		t.Errorf("log tail = %q", got[0].LogTail)
	}
}

func TestInstallationTokenIsCachedAndAuthenticatesAsTheApp(t *testing.T) {
	api := &fakeAPI{routes: map[string]func(http.ResponseWriter, *http.Request, map[string]any){}}
	api.routes["GET /repos/o/r"] = jsonReply(map[string]any{"default_branch": "main"})
	f := newForge(t, api, "unused")
	for i := 0; i < 3; i++ {
		if _, err := f.defaultBranch(context.Background(), repo); err != nil {
			t.Fatal(err)
		}
	}
	n := 0
	for _, c := range api.called() {
		if c == "POST /app/installations/7/access_tokens" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("token minted %d times, want 1", n)
	}
	jwt, err := f.auth.jwt()
	if err != nil || strings.Count(jwt, ".") != 2 {
		t.Errorf("jwt = %q err = %v", jwt, err)
	}
}
