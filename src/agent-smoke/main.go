// Command agent-smoke is the post-sync smoke check of a self-service agent
// (charts/kagent-agent, templates/smoke-job.yaml). Argo CD runs it as a hook
// Job after syncing an agent's Application:
//
//  1. wait (up to READY_TIMEOUT) for the kagent Agent to be Ready at its
//     current generation and revision;
//  2. if SMOKE_PROMPT is set, send it over A2A in a fresh Session and require a
//     non-empty answer that is not an error, then delete the Session;
//  3. comment the outcome on the pull request that merged the synced commit
//     (REVISION), when a GitHub credential is mounted.
//
// Exit codes: 0 passed; 1 the agent failed the check; 3 bad configuration.
// The hook Job's podFailurePolicy fails the Job at once on 1 and 3; anything
// else (a crash, an evicted pod) is retried once.
//
// In PHASE=SyncFail it runs after a failed sync instead: it reports why the
// Agent is not Ready (a missing model key shows here) and exits 0, since the
// sync has already failed.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	exitPassed = 0
	exitFailed = 1
	exitConfig = 3
)

type config struct {
	Agent, Namespace, AgentPath, App string
	Prompt                           string
	Phase                            string // PostSync or SyncFail
	Revision, Repository             string
	KubeAPI, KubeTokenFile, KubeCA   string
	KagentURL, KagentGRPC, UserID    string
	ReadyTimeout, ReplyTimeout       time.Duration
	Poll                             time.Duration
	GitHubAPI, GitHubCredentialDir   string
}

func env(k, def string) string {
	if v, ok := os.LookupEnv(k); ok && v != "" {
		return v
	}
	return def
}

func seconds(k string, def int) (time.Duration, error) {
	v := env(k, strconv.Itoa(def))
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%s must be a positive number of seconds, got %q", k, v)
	}
	return time.Duration(n) * time.Second, nil
}

func loadConfig() (config, error) {
	c := config{
		Agent:               env("AGENT_NAME", ""),
		Namespace:           env("AGENT_NAMESPACE", "kagent"),
		AgentPath:           env("AGENT_PATH", ""),
		App:                 env("ARGOCD_APP", ""),
		Prompt:              strings.TrimSpace(env("SMOKE_PROMPT", "")),
		Phase:               env("PHASE", "PostSync"),
		Revision:            env("REVISION", ""),
		Repository:          env("REPOSITORY", ""),
		KubeAPI:             env("KUBE_API", ""),
		KubeTokenFile:       env("KUBE_TOKEN_FILE", "/var/run/secrets/kubernetes.io/serviceaccount/token"),
		KubeCA:              env("KUBE_CA_FILE", "/var/run/secrets/kubernetes.io/serviceaccount/ca.crt"),
		KagentURL:           strings.TrimRight(env("KAGENT_URL", "http://kagent-controller.kagent.svc.cluster.local:8083"), "/"),
		KagentGRPC:          env("KAGENT_GRPC_ADDR", "kagent-controller.kagent.svc.cluster.local:8083"),
		UserID:              env("KAGENT_USER_ID", "agent-smoke"),
		GitHubAPI:           strings.TrimRight(env("GITHUB_API", "https://api.github.com"), "/"),
		GitHubCredentialDir: env("GITHUB_CREDENTIAL_DIR", "/var/run/agent-smoke/github"),
	}
	var err error
	if c.ReadyTimeout, err = seconds("READY_TIMEOUT_SECONDS", 300); err != nil {
		return c, err
	}
	if c.ReplyTimeout, err = seconds("REPLY_TIMEOUT_SECONDS", 180); err != nil {
		return c, err
	}
	if c.Poll, err = seconds("POLL_SECONDS", 5); err != nil {
		return c, err
	}
	if c.KubeAPI == "" {
		host, port := os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT")
		if host != "" {
			if strings.Contains(host, ":") {
				host = "[" + host + "]"
			}
			c.KubeAPI = "https://" + host + ":" + port
		}
	}
	switch {
	case c.Agent == "":
		return c, errors.New("AGENT_NAME is required")
	case c.KubeAPI == "":
		return c, errors.New("KUBE_API is required outside a pod")
	case c.Phase != "PostSync" && c.Phase != "SyncFail":
		return c, fmt.Errorf("PHASE must be PostSync or SyncFail, got %q", c.Phase)
	case c.Repository != "" && !strings.HasPrefix(c.AgentPath, "agents/"):
		// <team>-<agent> cannot be split reliably, so the chart passes the folder.
		return c, fmt.Errorf("AGENT_PATH must be agents/<team>/<agent>, got %q", c.AgentPath)
	}
	c.AgentPath = strings.TrimSuffix(c.AgentPath, "/") + "/"
	return c, nil
}

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	cfg, err := loadConfig()
	if err != nil {
		slog.Error("bad configuration", "error", err)
		os.Exit(exitConfig)
	}
	kube, err := newKubeClient(cfg.KubeAPI, cfg.KubeTokenFile, cfg.KubeCA)
	if err != nil {
		slog.Error("bad configuration", "error", err)
		os.Exit(exitConfig)
	}
	a2a := &a2aClient{baseURL: cfg.KagentURL, userID: cfg.UserID}
	sessions, err := newSessionClient(cfg.KagentGRPC, cfg.UserID)
	if err != nil {
		slog.Error("bad configuration", "error", err)
		os.Exit(exitConfig)
	}
	defer sessions.Close()
	gh := newGitHub(cfg.GitHubAPI, cfg.Repository, cfg.GitHubCredentialDir)

	// The Job's activeDeadlineSeconds is the hard stop; this leaves time to report.
	ctx, cancel := context.WithTimeout(context.Background(), cfg.ReadyTimeout+cfg.ReplyTimeout+30*time.Second)
	defer cancel()
	os.Exit(run(ctx, cfg, kube, a2a, sessions, gh))
}

// run does the check and the report and returns the exit code.
func run(ctx context.Context, cfg config, kube agentGetter, a2a sender, sessions sessionAPI, gh reporter) int {
	log := slog.With("agent", cfg.Namespace+"/"+cfg.Agent, "phase", cfg.Phase, "revision", cfg.Revision)
	res := check(ctx, cfg, kube, a2a, sessions)
	log.Info("smoke check result", "passed", res.Passed, "summary", res.Summary, "detail", res.Detail)

	if err := gh.Report(ctx, cfg, res); err != nil {
		// A reporting problem never changes the verdict.
		log.Warn("could not comment on the pull request", "error", err)
	}
	if cfg.Phase == "SyncFail" || res.Passed {
		return exitPassed
	}
	return exitFailed
}

// result is the outcome of one check.
type result struct {
	Passed  bool
	Summary string // one line
	Detail  string // the answer, or the conditions that explain a failure
}

func check(ctx context.Context, cfg config, kube agentGetter, a2a sender, sessions sessionAPI) result {
	timeout := cfg.ReadyTimeout
	if cfg.Phase == "SyncFail" {
		// The sync already failed; report what the Agent says now.
		timeout = min(timeout, 30*time.Second)
	}
	st, err := waitReady(ctx, kube, cfg.Namespace, cfg.Agent, timeout, cfg.Poll)
	if cfg.Phase == "SyncFail" {
		detail := "Agent: " + st.describe()
		if err == nil {
			detail = "The Agent is Ready; the failure is in another resource of the Application (see Argo CD)."
		}
		return result{Passed: false, Summary: "Sync failed before the smoke check could run.", Detail: detail}
	}
	if err != nil {
		return result{Passed: false, Summary: fmt.Sprintf("Agent not Ready after %s.", timeout), Detail: err.Error()}
	}
	if cfg.Prompt == "" {
		return result{Passed: true, Summary: "Ready (no smoke prompt set)."}
	}
	answer, err := ask(ctx, a2a, sessions, cfg.Namespace, cfg.Agent, cfg.Prompt, cfg.ReplyTimeout)
	if err != nil {
		return result{Passed: false, Summary: "Ready, but the smoke prompt failed.", Detail: err.Error()}
	}
	return result{Passed: true, Summary: "Ready, answered:", Detail: answer}
}
