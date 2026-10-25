// Command factory-dispatcher runs the Agent Factory's Dispatcher: it sweeps the
// tracker, drives Runs on kagent, and serves the factory tools the Coder calls
// and the callbacks kagent posts.
package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rkandru/agentic-devops/src/factory-dispatcher/dispatcher"
	"github.com/rkandru/agentic-devops/src/factory-dispatcher/github"
	"github.com/rkandru/agentic-devops/src/factory-dispatcher/kagent"
	"github.com/rkandru/agentic-devops/src/factory-dispatcher/postgres"
	"github.com/rkandru/agentic-devops/src/factory-dispatcher/s3store"
)

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

func (realClock) NewTicker(d time.Duration) (<-chan time.Time, func()) {
	t := time.NewTicker(d)
	return t.C, t.Stop
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	s, err := loadSettings(environ)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	key, err := os.ReadFile(s.GitHubAppKeyFile)
	if err != nil {
		return err
	}
	forge, err := github.New(github.Config{AppID: s.GitHubAppID, PrivateKeyPEM: key, CacheDir: s.GitCacheDir})
	if err != nil {
		return err
	}
	pool, err := pgxpool.New(ctx, s.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	store, err := postgres.Open(ctx, pool)
	if err != nil {
		return err
	}
	artifacts, err := s3store.New(ctx, s3store.Config{
		Bucket: s.S3Bucket, Prefix: s.S3Prefix, Region: s.S3Region, Endpoint: s.S3Endpoint,
		AccessKeyID: s.S3AccessKeyID, SecretAccessKey: s.S3SecretAccessKey,
	})
	if err != nil {
		return err
	}

	// The Runtime wakes the Dispatcher, which needs the Runtime: close the loop
	// through a variable the callback reads once the Dispatcher exists.
	var d *dispatcher.Dispatcher
	runtime, err := kagent.New(kagent.Config{
		Addr: s.KagentAddr, Namespace: s.KagentNamespace, CallbackBase: s.CallbackBase, Issuer: s.KagentIssuer,
		Wake: func() {
			if d != nil {
				d.Wake()
			}
		},
	})
	if err != nil {
		return err
	}
	defer runtime.Close()

	cfg := dispatcher.DefaultConfig()
	cfg.Repos, cfg.SweepInterval, cfg.MaxConcurrentRuns = s.Repos, s.SweepInterval, s.MaxRuns
	cfg.SessionRetention = s.SessionRetention
	cfg.Limits.CIWait = s.CIWait
	d = dispatcher.New(cfg, forge, runtime, artifacts, store, realClock{})

	mux := http.NewServeMux()
	mux.Handle("/mcp", d.Tools())
	mux.Handle("/push/", runtime.Handler())
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	srv := &http.Server{Addr: s.Listen, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.ListenAndServe() }()
	log.Printf("factory-dispatcher listening on %s for %d repo(s)", s.Listen, len(s.Repos))

	sweepErr := make(chan error, 1)
	go func() { sweepErr <- d.Serve(ctx) }()

	select {
	case err = <-serveErr:
	case err = <-sweepErr:
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdown)
	if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
