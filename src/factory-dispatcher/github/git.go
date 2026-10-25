package github

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

// gitCache keeps one bare repository per forge repo. A Coder's bundle is thin
// (HEAD ^base), so applying or reading it needs the base commit's objects; the
// cache is where they are, refreshed from GitHub before each use.
type gitCache struct {
	root string

	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

func (g *gitCache) lock(repo string) *sync.Mutex {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.locks == nil {
		g.locks = map[string]*sync.Mutex{}
	}
	if g.locks[repo] == nil {
		g.locks[repo] = &sync.Mutex{}
	}
	return g.locks[repo]
}

// withRepo runs fn on an up-to-date bare clone of repo while holding its lock.
func (f *Forge) withRepo(ctx context.Context, repo string, fn func(dir string, env []string, remote string) error) error {
	token, err := f.auth.token(ctx, f.api, repo)
	if err != nil {
		return err
	}
	mu := f.git.lock(repo)
	mu.Lock()
	defer mu.Unlock()

	dir := filepath.Join(f.git.root, strings.ReplaceAll(repo, "/", "__")+".git")
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		if err := os.MkdirAll(f.git.root, 0o700); err != nil {
			return err
		}
		if out, err := exec.CommandContext(ctx, "git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
			return fmt.Errorf("git init: %v: %s", err, out)
		}
	}
	// The token travels in the environment, not on a command line, so it does
	// not show in the process list.
	basic := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token))
	env := append(os.Environ(),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=http.extraheader",
		"GIT_CONFIG_VALUE_0=Authorization: Basic "+basic,
	)
	remote := f.remoteURL(repo)
	if _, err := runGit(ctx, dir, env, "fetch", "-q", "--no-tags", remote, "+refs/heads/*:refs/remotes/origin/*"); err != nil {
		return err
	}
	return fn(dir, env, remote)
}

func runGit(ctx context.Context, dir string, env []string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		var stderr []byte
		if ee, ok := err.(*exec.ExitError); ok {
			stderr = ee.Stderr
		}
		return nil, fmt.Errorf("git %s: %v: %s", args[0], err, strings.TrimSpace(string(stderr)))
	}
	return out, nil
}

// fetchBundle fetches a bundle's HEAD into a scratch ref and returns the ref
// and its commit. The caller deletes the ref.
func fetchBundle(ctx context.Context, dir string, env []string, bundle []byte) (ref, sha string, err error) {
	tmp, err := os.MkdirTemp("", "submission-*")
	if err != nil {
		return "", "", err
	}
	defer os.RemoveAll(tmp)
	file := filepath.Join(tmp, "s.bundle")
	if err := os.WriteFile(file, bundle, 0o600); err != nil {
		return "", "", err
	}
	id := make([]byte, 6)
	if _, err := rand.Read(id); err != nil {
		return "", "", err
	}
	ref = "refs/submissions/" + hex.EncodeToString(id)
	if _, err := runGit(ctx, dir, env, "fetch", "-q", "--no-tags", file, "HEAD:"+ref); err != nil {
		return "", "", fmt.Errorf("read the bundle (does it build on a commit of the repo?): %w", err)
	}
	out, err := runGit(ctx, dir, env, "rev-parse", ref)
	if err != nil {
		return "", "", err
	}
	return ref, strings.TrimSpace(string(out)), nil
}
