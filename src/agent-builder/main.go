// Command agent-builder serves the Agent Onboarding builder tools as an MCP
// server (ticket 09): list_catalog, get_agent_spec, draft_agent_spec,
// validate and open_pr. It reads the repo anonymously at one branch and
// writes nothing itself; open_pr dispatches the Agent PR Workflow.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/rkandru/agentic-devops/src/agent-builder/builder"
)

type settings struct {
	Listen, Repo, Branch, Workflow, ArchiveURL, GitHubAPI, CredentialDir, WorkDir, RequesterHeader string
	SnapshotTTL                                                                                    time.Duration
}

func loadSettings(getenv func(string) string) (settings, error) {
	get := func(k, def string) string {
		if v := strings.TrimSpace(getenv(k)); v != "" {
			return v
		}
		return def
	}
	s := settings{
		Listen:          get("LISTEN", ":8080"),
		Repo:            get("REPO", "rkandru/agentic-devops"),
		Branch:          get("BRANCH", "main"),
		Workflow:        get("WORKFLOW", "agent-pr.yaml"),
		GitHubAPI:       get("GITHUB_API", "https://api.github.com"),
		CredentialDir:   get("GITHUB_CREDENTIAL_DIR", "/secrets/github"),
		WorkDir:         get("WORK_DIR", os.TempDir()),
		RequesterHeader: get("REQUESTER_HEADER", ""),
	}
	s.ArchiveURL = get("ARCHIVE_URL", fmt.Sprintf("https://codeload.github.com/%s/tar.gz/refs/heads/%s", s.Repo, s.Branch))
	ttl, err := time.ParseDuration(get("SNAPSHOT_TTL", "30s"))
	if err != nil {
		return s, fmt.Errorf("SNAPSHOT_TTL: %w", err)
	}
	s.SnapshotTTL = ttl
	if owner, name, ok := strings.Cut(s.Repo, "/"); !ok || owner == "" || name == "" || strings.Contains(name, "/") {
		return s, fmt.Errorf("REPO must be owner/name, got %q", s.Repo)
	}
	return s, nil
}

func main() {
	s, err := loadSettings(os.Getenv)
	if err != nil {
		log.Fatal(err)
	}
	httpClient := &http.Client{Timeout: 30 * time.Second}
	b := &builder.Builder{
		Source: &builder.ArchiveSource{URL: s.ArchiveURL, Branch: s.Branch, TTL: s.SnapshotTTL, WorkDir: s.WorkDir, HTTP: httpClient},
		Dispatcher: &builder.GitHubDispatcher{
			API: s.GitHubAPI, Repo: s.Repo, Workflow: s.Workflow, Ref: s.Branch, CredentialDir: s.CredentialDir, HTTP: httpClient,
		},
		Repo: s.Repo, Workflow: s.Workflow, WorkDir: s.WorkDir,
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	mux := http.NewServeMux()
	mux.Handle("/mcp", b.Handler(s.RequesterHeader))
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	srv := &http.Server{Addr: s.Listen, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	log.Printf("agent-builder listening on %s: repo %s branch %s workflow %s", s.Listen, s.Repo, s.Branch, s.Workflow)
	select {
	case err = <-errc:
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdown)
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
