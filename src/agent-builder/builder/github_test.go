package builder

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDispatcherWithoutCredential(t *testing.T) {
	g := &GitHubDispatcher{API: "http://127.0.0.1:1", Repo: "o/r", Workflow: "agent-pr.yaml", Ref: "main", CredentialDir: t.TempDir()}
	err := g.Dispatch(context.Background(), map[string]string{"op": "create"})
	if !errors.Is(err, ErrNoCredential) || !strings.Contains(err.Error(), "scripts/agent-builder-app-wizard.sh") {
		t.Errorf("err = %v", err)
	}
	if err := os.WriteFile(filepath.Join(g.CredentialDir, "appId"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(g.CredentialDir, "privateKey"), []byte("not pem"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := g.Dispatch(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "broken") {
		t.Errorf("broken credential: %v", err)
	}
}

func TestDispatcherMintsAnActionsOnlyTokenAndDispatches(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "appId"), []byte("12345\n"), 0o600)
	os.WriteFile(filepath.Join(dir, "privateKey"), pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}), 0o600)

	var tokenReq, dispatchReq map[string]any
	var dispatchAuth string
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/repos/rkandru/agentic-devops/installation":
			if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ey") {
				t.Errorf("installation lookup auth = %q", r.Header.Get("Authorization"))
			}
			w.Write([]byte(`{"id":77}`))
		case r.Method == "POST" && r.URL.Path == "/app/installations/77/access_tokens":
			json.NewDecoder(r.Body).Decode(&tokenReq)
			w.Write([]byte(`{"token":"ghs_test","expires_at":"2099-01-01T00:00:00Z"}`))
		case r.Method == "POST" && r.URL.Path == "/repos/rkandru/agentic-devops/actions/workflows/agent-pr.yaml/dispatches":
			dispatchAuth = r.Header.Get("Authorization")
			json.NewDecoder(r.Body).Decode(&dispatchReq)
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer gh.Close()

	g := &GitHubDispatcher{API: gh.URL, Repo: "rkandru/agentic-devops", Workflow: "agent-pr.yaml", Ref: "feat/agent-onboarding", CredentialDir: dir}
	if err := g.Dispatch(context.Background(), map[string]string{"op": "create", "team": "ci"}); err != nil {
		t.Fatal(err)
	}
	perms, _ := json.Marshal(tokenReq)
	if string(perms) != `{"permissions":{"actions":"write"},"repositories":["agentic-devops"]}` {
		t.Errorf("token request = %s", perms)
	}
	if dispatchAuth != "token ghs_test" {
		t.Errorf("dispatch auth = %q", dispatchAuth)
	}
	body, _ := json.Marshal(dispatchReq)
	if string(body) != `{"inputs":{"op":"create","team":"ci"},"ref":"feat/agent-onboarding"}` {
		t.Errorf("dispatch body = %s", body)
	}
}

func TestDispatcherReportsGitHubRefusal(t *testing.T) {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	dir := t.TempDir()
	der, _ := x509.MarshalPKCS8PrivateKey(key)
	os.WriteFile(filepath.Join(dir, "appId"), []byte("1"), 0o600)
	os.WriteFile(filepath.Join(dir, "privateKey"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600)
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte(`{"message":"Not Found"}`))
	}))
	defer gh.Close()
	g := &GitHubDispatcher{API: gh.URL, Repo: "o/r", Workflow: "agent-pr.yaml", Ref: "main", CredentialDir: dir}
	if err := g.Dispatch(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "installation") || !strings.Contains(err.Error(), "404") {
		t.Errorf("err = %v", err)
	}
}
