package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

const sha = "0123456789abcdef0123456789abcdef01234567"

// fakeGitHub serves the few endpoints the reporter uses, for one repository.
type fakeGitHub struct {
	mu            sync.Mutex
	commitsStatus int // 0: serve commits/{sha}/pulls; else answer with this status
	pulls         []pull
	files         []string
	comments      []comment
	minted        map[string]any // body of the access_tokens request
	auth          []string
}

func (f *fakeGitHub) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.auth = append(f.auth, r.Header.Get("Authorization"))
		write := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		p := r.URL.Path
		switch {
		case r.Method == "GET" && p == "/repos/o/r/installation":
			write(map[string]int{"id": 42})
		case r.Method == "POST" && p == "/app/installations/42/access_tokens":
			_ = json.NewDecoder(r.Body).Decode(&f.minted)
			write(map[string]string{"token": "inst-token"})
		case r.Method == "GET" && p == "/repos/o/r/commits/"+sha+"/pulls":
			if f.commitsStatus != 0 {
				w.WriteHeader(f.commitsStatus)
				write(map[string]string{"message": "Resource not accessible by personal access token"})
				return
			}
			write(f.pulls)
		case r.Method == "GET" && p == "/repos/o/r/pulls":
			if r.URL.Query().Get("state") != "closed" {
				t.Errorf("pull list query %s", r.URL.RawQuery)
			}
			write(f.pulls)
		case r.Method == "GET" && p == "/repos/o/r/pulls/7/files":
			var out []map[string]string
			for _, n := range f.files {
				out = append(out, map[string]string{"filename": n})
			}
			write(out)
		case r.Method == "GET" && p == "/repos/o/r/issues/7/comments":
			write(f.comments)
		case r.Method == "POST" && p == "/repos/o/r/issues/7/comments":
			var c comment
			_ = json.NewDecoder(r.Body).Decode(&c)
			c.ID = int64(100 + len(f.comments))
			f.comments = append(f.comments, c)
			w.WriteHeader(http.StatusCreated)
			write(c)
		case r.Method == "PATCH" && strings.HasPrefix(p, "/repos/o/r/issues/comments/"):
			var c comment
			_ = json.NewDecoder(r.Body).Decode(&c)
			for i := range f.comments {
				if fmt.Sprintf("/repos/o/r/issues/comments/%d", f.comments[i].ID) == p {
					f.comments[i].Body = c.Body
				}
			}
			write(c)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

func credDir(t *testing.T, files map[string]string) string {
	dir := t.TempDir()
	for k, v := range files {
		if err := os.WriteFile(filepath.Join(dir, k), []byte(v), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func merged(n int, mergeSHA string) pull {
	return pull{Number: n, State: "closed", MergedAt: "2026-12-14T10:00:00Z", MergeCommitSHA: mergeSHA}
}

func TestReport(t *testing.T) {
	cfg := config{Agent: "demo-hello", Namespace: "kagent", AgentPath: "agents/demo/hello/", App: "agent-demo-hello", Phase: "PostSync", Revision: sha, Prompt: "Say hello"}
	pass := result{Passed: true, Summary: "Ready, answered:", Detail: "Hello!\nNice to meet you."}
	fail := result{Passed: false, Summary: "Ready, but the smoke prompt failed.", Detail: `the agent's turn ended FAILED: llm error response (code STREAM_ERROR): "OpenAI API error: 401 Unauthorized"`}
	ctx := context.Background()

	t.Run("comments once, then updates the same comment", func(t *testing.T) {
		f := &fakeGitHub{pulls: []pull{merged(7, sha)}, files: []string{"agents/demo/hello/agent.yaml"}}
		srv := httptest.NewServer(f.handler(t))
		defer srv.Close()
		g := newGitHub(srv.URL, "o/r", credDir(t, map[string]string{"token": "pat\n"}))
		if err := g.Report(ctx, cfg, pass); err != nil {
			t.Fatal(err)
		}
		if err := g.Report(ctx, cfg, fail); err != nil {
			t.Fatal(err)
		}
		if len(f.comments) != 1 {
			t.Fatalf("%d comments, want 1 sticky comment", len(f.comments))
		}
		body := f.comments[0].Body
		for _, want := range []string{"<!-- agent-smoke:kagent/demo-hello -->", "smoke check failed", "401 Unauthorized", "Nothing was rolled back", "`0123456`", "agent-demo-hello"} {
			if !strings.Contains(body, want) {
				t.Errorf("comment lacks %q:\n%s", want, body)
			}
		}
		if f.auth[0] != "Bearer pat" {
			t.Errorf("auth %q", f.auth[0])
		}
	})

	t.Run("passing comment quotes the answer", func(t *testing.T) {
		f := &fakeGitHub{pulls: []pull{merged(7, sha)}, files: []string{"agents/demo/hello/prompt.md"}}
		srv := httptest.NewServer(f.handler(t))
		defer srv.Close()
		if err := newGitHub(srv.URL, "o/r", credDir(t, map[string]string{"token": "pat"})).Report(ctx, cfg, pass); err != nil {
			t.Fatal(err)
		}
		if b := f.comments[0].Body; !strings.Contains(b, "**Ready, answered:**\n\n> Hello!\n> Nice to meet you.") {
			t.Errorf("comment:\n%s", b)
		}
	})

	t.Run("a pull request that does not change the agent gets no comment", func(t *testing.T) {
		f := &fakeGitHub{pulls: []pull{merged(7, sha)}, files: []string{"charts/kagent-agent/values.yaml", "agents/demo/hello2/agent.yaml"}}
		srv := httptest.NewServer(f.handler(t))
		defer srv.Close()
		if err := newGitHub(srv.URL, "o/r", credDir(t, map[string]string{"token": "pat"})).Report(ctx, cfg, pass); err != nil {
			t.Fatal(err)
		}
		if len(f.comments) != 0 {
			t.Errorf("commented: %v", f.comments)
		}
	})

	t.Run("without commit access, finds the merge among closed pull requests", func(t *testing.T) {
		f := &fakeGitHub{commitsStatus: http.StatusForbidden, pulls: []pull{merged(6, "ffff"), merged(7, sha)}, files: []string{"agents/demo/hello/agent.yaml"}}
		srv := httptest.NewServer(f.handler(t))
		defer srv.Close()
		if err := newGitHub(srv.URL, "o/r", credDir(t, map[string]string{"token": "pat"})).Report(ctx, cfg, pass); err != nil {
			t.Fatal(err)
		}
		if len(f.comments) != 1 {
			t.Errorf("%d comments", len(f.comments))
		}
	})

	t.Run("SyncFail does not overwrite the PostSync result of the same revision", func(t *testing.T) {
		f := &fakeGitHub{pulls: []pull{merged(7, sha)}, files: []string{"agents/demo/hello/agent.yaml"}}
		srv := httptest.NewServer(f.handler(t))
		defer srv.Close()
		g := newGitHub(srv.URL, "o/r", credDir(t, map[string]string{"token": "pat"}))
		if err := g.Report(ctx, cfg, fail); err != nil {
			t.Fatal(err)
		}
		sf := cfg
		sf.Phase = "SyncFail"
		if err := g.Report(ctx, sf, result{Summary: "Sync failed before the smoke check could run."}); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(f.comments[0].Body, "Sync failed before") {
			t.Error("SyncFail overwrote the PostSync result")
		}
	})

	t.Run("no credential", func(t *testing.T) {
		g := newGitHub("http://127.0.0.1:1", "o/r", credDir(t, nil))
		if err := g.Report(ctx, cfg, pass); !errors.Is(err, errNoCredential) {
			t.Errorf("err = %v", err)
		}
	})

	t.Run("no revision", func(t *testing.T) {
		c := cfg
		c.Revision = ""
		g := newGitHub("http://127.0.0.1:1", "o/r", credDir(t, map[string]string{"token": "pat"}))
		if err := g.Report(ctx, c, pass); err == nil || !strings.Contains(err.Error(), "ARGOCD_APP_REVISION") {
			t.Errorf("err = %v", err)
		}
	})

	t.Run("GitHub App: mints a token limited to pull requests on this repository", func(t *testing.T) {
		key, _ := rsa.GenerateKey(rand.Reader, 2048)
		keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
		f := &fakeGitHub{pulls: []pull{merged(7, sha)}, files: []string{"agents/demo/hello/agent.yaml"}}
		srv := httptest.NewServer(f.handler(t))
		defer srv.Close()
		g := newGitHub(srv.URL, "o/r", credDir(t, map[string]string{"appId": "12345", "privateKey": string(keyPEM)}))
		if err := g.Report(ctx, cfg, pass); err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(f.minted)
		if string(b) != `{"permissions":{"pull_requests":"write"},"repositories":["r"]}` {
			t.Errorf("minted with %s", b)
		}
		if !strings.HasPrefix(f.auth[0], "Bearer ey") || f.auth[len(f.auth)-1] != "Bearer inst-token" {
			t.Errorf("auth %v", f.auth)
		}
	})
}
