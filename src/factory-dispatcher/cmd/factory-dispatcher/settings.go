package main

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/rkandru/agentic-devops/src/factory-dispatcher/dispatcher"
)

// settings is everything the process is told by its environment. Secrets that
// are files (the GitHub App key) arrive as paths; the rest as plain variables
// that the Deployment fills from Secrets.
type settings struct {
	Listen string

	Repos         []dispatcher.RepoConfig
	SweepInterval time.Duration
	MaxRuns       int
	// CIWait is how long a done Run waits for its required checks to report; 0 for ever.
	CIWait time.Duration
	// SessionRetention is how long a finished Run keeps its kagent Session; 0 for ever.
	SessionRetention time.Duration

	DatabaseURL string

	GitHubAppID      int64
	GitHubAppKeyFile string
	GitCacheDir      string

	S3Bucket, S3Prefix, S3Region, S3Endpoint string
	S3AccessKeyID, S3SecretAccessKey         string

	KagentAddr, KagentNamespace, KagentIssuer string
	// CallbackBase is where kagent can reach this process, for push callbacks.
	CallbackBase string
}

// loadSettings reads the environment through getenv, so tests need no real one.
func loadSettings(getenv func(string) string) (settings, error) {
	def := func(key, fallback string) string {
		if v := getenv(key); v != "" {
			return v
		}
		return fallback
	}
	cfg := dispatcher.DefaultConfig()
	s := settings{
		Listen:            def("LISTEN_ADDR", ":8080"),
		SweepInterval:     cfg.SweepInterval,
		MaxRuns:           cfg.MaxConcurrentRuns,
		SessionRetention:  cfg.SessionRetention,
		CIWait:            cfg.Limits.CIWait,
		DatabaseURL:       getenv("DATABASE_URL"),
		GitHubAppKeyFile:  getenv("GITHUB_APP_KEY_FILE"),
		GitCacheDir:       def("GIT_CACHE_DIR", "/var/cache/factory"),
		S3Bucket:          getenv("S3_BUCKET"),
		S3Prefix:          def("S3_PREFIX", "factory-local/"),
		S3Region:          getenv("AWS_REGION"),
		S3Endpoint:        getenv("S3_ENDPOINT"),
		S3AccessKeyID:     getenv("AWS_ACCESS_KEY_ID"),
		S3SecretAccessKey: getenv("AWS_SECRET_ACCESS_KEY"),
		KagentAddr:        def("KAGENT_ADDR", "kagent-controller.kagent.svc.cluster.local:8083"),
		KagentNamespace:   def("KAGENT_NAMESPACE", "kagent"),
		KagentIssuer:      def("KAGENT_ISSUER", "http://kagent-controller.kagent.svc.cluster.local:8083"),
		CallbackBase:      def("CALLBACK_BASE", "http://factory-dispatcher.factory.svc.cluster.local:8080"),
	}
	var errs []error
	if id := getenv("GITHUB_APP_ID"); id == "" {
		errs = append(errs, errors.New("GITHUB_APP_ID is required"))
	} else if n, err := strconv.ParseInt(id, 10, 64); err != nil || n <= 0 {
		errs = append(errs, fmt.Errorf("GITHUB_APP_ID %q is not a positive number", id))
	} else {
		s.GitHubAppID = n
	}
	for key, val := range map[string]string{
		"DATABASE_URL": s.DatabaseURL, "GITHUB_APP_KEY_FILE": s.GitHubAppKeyFile, "S3_BUCKET": s.S3Bucket,
	} {
		if val == "" {
			errs = append(errs, fmt.Errorf("%s is required", key))
		}
	}
	if v := getenv("SWEEP_INTERVAL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			errs = append(errs, fmt.Errorf("SWEEP_INTERVAL %q is not a positive duration", v))
		}
		s.SweepInterval = d
	}
	if v := getenv("CI_WAIT_LIMIT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 0 {
			errs = append(errs, fmt.Errorf("CI_WAIT_LIMIT %q is not a duration of zero or more (0 means no limit)", v))
		}
		s.CIWait = d
	}
	if v := getenv("SESSION_RETENTION"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 0 {
			errs = append(errs, fmt.Errorf("SESSION_RETENTION %q is not a duration of zero or more (0 keeps Sessions for ever)", v))
		}
		s.SessionRetention = d
	}
	if v := getenv("MAX_CONCURRENT_RUNS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			errs = append(errs, fmt.Errorf("MAX_CONCURRENT_RUNS %q is not a positive number", v))
		}
		s.MaxRuns = n
	}
	repos, err := parseRepos(getenv("FACTORY_REPOS"))
	if err != nil {
		errs = append(errs, err)
	}
	s.Repos = repos
	return s, errors.Join(errs...)
}

// parseRepos reads "owner/name=agent,owner/name=agent".
func parseRepos(v string) ([]dispatcher.RepoConfig, error) {
	if strings.TrimSpace(v) == "" {
		return nil, errors.New("FACTORY_REPOS is required, as owner/name=agent[,owner/name=agent]")
	}
	var out []dispatcher.RepoConfig
	for _, item := range strings.Split(v, ",") {
		name, agent, ok := strings.Cut(strings.TrimSpace(item), "=")
		if owner, repo, found := strings.Cut(name, "/"); !ok || !found || owner == "" || repo == "" || agent == "" {
			return nil, fmt.Errorf("FACTORY_REPOS entry %q is not owner/name=agent", item)
		}
		out = append(out, dispatcher.RepoConfig{Name: name, Agent: agent})
	}
	return out, nil
}

func environ(key string) string { return os.Getenv(key) }
