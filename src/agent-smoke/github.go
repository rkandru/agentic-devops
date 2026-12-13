package main

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// reporter comments a result on the pull request that merged the revision.
type reporter interface {
	Report(ctx context.Context, cfg config, res result) error
}

// github reports through the REST API. Its credential is a mounted Secret
// (ExternalSecret agent-smoke-github, from OpenBao platform/agent-smoke/github)
// holding either `token` (a fine-grained PAT with Pull requests: write on the
// one repository) or `appId` and `privateKey` (a GitHub App installed on it,
// from which an installation token limited to pull_requests: write is minted).
type github struct {
	api, repo, credDir string
	http               *http.Client
	now                func() time.Time
}

func newGitHub(api, repo, credDir string) *github {
	return &github{api: api, repo: repo, credDir: credDir, http: &http.Client{Timeout: 20 * time.Second}, now: time.Now}
}

var errNoCredential = errors.New("no GitHub credential is mounted (see docs/runbooks/agents-argocd.md, Smoke check)")

func (g *github) readCred(name string) string {
	b, err := os.ReadFile(filepath.Join(g.credDir, name))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// token returns a bearer token for the repository.
func (g *github) token(ctx context.Context) (string, error) {
	if t := g.readCred("token"); t != "" {
		return t, nil
	}
	appID, keyPEM := g.readCred("appId"), g.readCred("privateKey")
	if appID == "" || keyPEM == "" {
		return "", errNoCredential
	}
	appJWT, err := appJWT(appID, []byte(keyPEM), g.now())
	if err != nil {
		return "", err
	}
	var inst struct {
		ID int64 `json:"id"`
	}
	if err := g.do(ctx, appJWT, http.MethodGet, "/repos/"+g.repo+"/installation", nil, &inst); err != nil {
		return "", fmt.Errorf("find the GitHub App's installation on %s: %w", g.repo, err)
	}
	_, name, _ := strings.Cut(g.repo, "/")
	var minted struct {
		Token string `json:"token"`
	}
	// The App may hold more (ticket 05's PR writer); this token gets only this.
	body := map[string]any{"repositories": []string{name}, "permissions": map[string]string{"pull_requests": "write"}}
	if err := g.do(ctx, appJWT, http.MethodPost, fmt.Sprintf("/app/installations/%d/access_tokens", inst.ID), body, &minted); err != nil {
		return "", fmt.Errorf("mint an installation token: %w", err)
	}
	return minted.Token, nil
}

func appJWT(appID string, pemKey []byte, now time.Time) (string, error) {
	block, _ := pem.Decode(pemKey)
	if block == nil {
		return "", errors.New("the GitHub App private key is not PEM")
	}
	var key *rsa.PrivateKey
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		key = k
	} else if p, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		k, ok := p.(*rsa.PrivateKey)
		if !ok {
			return "", errors.New("the GitHub App private key is not RSA")
		}
		key = k
	} else {
		return "", fmt.Errorf("parse the GitHub App private key: %w", err)
	}
	enc := base64.RawURLEncoding
	header, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT"})
	claims, _ := json.Marshal(map[string]any{"iat": now.Add(-time.Minute).Unix(), "exp": now.Add(9 * time.Minute).Unix(), "iss": appID})
	signing := enc.EncodeToString(header) + "." + enc.EncodeToString(claims)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return signing + "." + enc.EncodeToString(sig), nil
}

type httpError struct {
	status int
	msg    string
}

func (e *httpError) Error() string { return fmt.Sprintf("HTTP %d: %s", e.status, e.msg) }

func (g *github) do(ctx context.Context, token, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, g.api+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "agent-smoke")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := g.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode/100 != 2 {
		var e struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(raw, &e)
		return &httpError{status: resp.StatusCode, msg: e.Message}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

type pull struct {
	Number         int    `json:"number"`
	State          string `json:"state"`
	MergedAt       string `json:"merged_at"`
	MergeCommitSHA string `json:"merge_commit_sha"`
	Head           struct {
		SHA string `json:"sha"`
	} `json:"head"`
}

// findPull finds the pull request that brought sha in: the one merged as sha,
// else any merged one containing it, else an open one whose head is sha.
func (g *github) findPull(ctx context.Context, token, sha string) (*pull, error) {
	var pulls []pull
	containing := true // every pull returned contains sha
	err := g.do(ctx, token, http.MethodGet, fmt.Sprintf("/repos/%s/commits/%s/pulls", g.repo, sha), nil, &pulls)
	var herr *httpError
	if errors.As(err, &herr) && (herr.status == http.StatusForbidden || herr.status == http.StatusNotFound) {
		// A token with only Pull requests access may not read commits; look
		// through recently closed pull requests instead.
		containing = false
		pulls = nil
		err = g.do(ctx, token, http.MethodGet, fmt.Sprintf("/repos/%s/pulls?state=closed&sort=updated&direction=desc&per_page=50", g.repo), nil, &pulls)
	}
	if err != nil {
		return nil, fmt.Errorf("find the pull request for %s: %w", sha, err)
	}
	pick := func(ok func(p pull) bool) *pull {
		for i := range pulls {
			if ok(pulls[i]) {
				return &pulls[i]
			}
		}
		return nil
	}
	if p := pick(func(p pull) bool { return p.MergedAt != "" && p.MergeCommitSHA == sha }); p != nil {
		return p, nil
	}
	if !containing {
		return nil, nil
	}
	if p := pick(func(p pull) bool { return p.MergedAt != "" }); p != nil {
		return p, nil
	}
	if p := pick(func(p pull) bool { return p.State == "open" && p.Head.SHA == sha }); p != nil {
		return p, nil
	}
	return nil, nil
}

// touches reports whether the pull request changed a file under dir, so a
// chart or Catalog change that resyncs every agent does not comment once per
// agent on the platform's pull request.
func (g *github) touches(ctx context.Context, token string, number int, dir string) (bool, error) {
	for page := 1; page <= 30; page++ {
		var files []struct {
			Filename         string `json:"filename"`
			PreviousFilename string `json:"previous_filename"`
		}
		if err := g.do(ctx, token, http.MethodGet, fmt.Sprintf("/repos/%s/pulls/%d/files?per_page=100&page=%d", g.repo, number, page), nil, &files); err != nil {
			return false, err
		}
		for _, f := range files {
			if strings.HasPrefix(f.Filename, dir) || strings.HasPrefix(f.PreviousFilename, dir) {
				return true, nil
			}
		}
		if len(files) < 100 {
			return false, nil
		}
	}
	return false, nil
}

type comment struct {
	ID   int64  `json:"id"`
	Body string `json:"body"`
}

func (g *github) findComment(ctx context.Context, token string, number int, marker string) (*comment, error) {
	var found *comment
	for page := 1; page <= 10; page++ {
		var cs []comment
		if err := g.do(ctx, token, http.MethodGet, fmt.Sprintf("/repos/%s/issues/%d/comments?per_page=100&page=%d", g.repo, number, page), nil, &cs); err != nil {
			return nil, err
		}
		for i := range cs {
			if strings.Contains(cs[i].Body, marker) {
				found = &cs[i]
			}
		}
		if len(cs) < 100 {
			break
		}
	}
	return found, nil
}

func (g *github) Report(ctx context.Context, cfg config, res result) error {
	log := slog.With("agent", cfg.Agent, "revision", cfg.Revision)
	if g.repo == "" {
		log.Info("no repository configured; not commenting")
		return nil
	}
	if cfg.Revision == "" {
		return errors.New("no synced revision was passed (Helm parameter smokeCheck.revision=$ARGOCD_APP_REVISION), so the pull request is unknown")
	}
	// Commenting must not eat into the Job's deadline for long.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 60*time.Second)
	defer cancel()
	token, err := g.token(ctx)
	if err != nil {
		return err
	}
	pr, err := g.findPull(ctx, token, cfg.Revision)
	if err != nil {
		return err
	}
	if pr == nil {
		log.Info("no pull request brought this revision in (a direct push?); not commenting")
		return nil
	}
	ok, err := g.touches(ctx, token, pr.Number, cfg.AgentPath)
	if err != nil {
		return fmt.Errorf("list the files of #%d: %w", pr.Number, err)
	}
	if !ok {
		log.Info("the pull request does not change this agent; not commenting", "pr", pr.Number, "path", cfg.AgentPath)
		return nil
	}
	marker := fmt.Sprintf("<!-- agent-smoke:%s/%s -->", cfg.Namespace, cfg.Agent)
	existing, err := g.findComment(ctx, token, pr.Number, marker)
	if err != nil {
		return fmt.Errorf("read the comments of #%d: %w", pr.Number, err)
	}
	if cfg.Phase == "SyncFail" && existing != nil && strings.Contains(existing.Body, fmt.Sprintf("revision=%s phase=PostSync", cfg.Revision)) {
		// The PostSync check failed this sync and already said why.
		log.Info("the PostSync result for this revision is already on the pull request", "pr", pr.Number)
		return nil
	}
	body := map[string]string{"body": commentBody(marker, cfg, res)}
	if existing != nil {
		err = g.do(ctx, token, http.MethodPatch, fmt.Sprintf("/repos/%s/issues/comments/%d", g.repo, existing.ID), body, nil)
	} else {
		err = g.do(ctx, token, http.MethodPost, fmt.Sprintf("/repos/%s/issues/%d/comments", g.repo, pr.Number), body, nil)
	}
	if err != nil {
		return fmt.Errorf("comment on #%d: %w", pr.Number, err)
	}
	log.Info("commented on the pull request", "pr", pr.Number, "updated", existing != nil)
	return nil
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// commentBody is the sticky comment, one per agent per pull request.
func commentBody(marker string, cfg config, res result) string {
	var b strings.Builder
	verdict := "passed"
	if !res.Passed {
		verdict = "failed"
	}
	fmt.Fprintf(&b, "%s\n<!-- agent-smoke-result revision=%s phase=%s passed=%t -->\n", marker, cfg.Revision, cfg.Phase, res.Passed)
	fmt.Fprintf(&b, "### Agent smoke check %s: `%s`\n\n", verdict, cfg.Agent)
	fmt.Fprintf(&b, "Commit `%s`", short(cfg.Revision))
	if cfg.App != "" {
		fmt.Fprintf(&b, ", Argo CD Application `%s`", cfg.App)
	}
	b.WriteString(".\n\n")
	b.WriteString("**" + res.Summary + "**\n\n")
	if res.Detail != "" {
		if res.Passed {
			lines := strings.Split(res.Detail, "\n")
			if len(lines) > 12 {
				lines = append(lines[:12], "...")
			}
			for _, l := range lines {
				b.WriteString("> " + l + "\n")
			}
		} else {
			b.WriteString("```\n" + strings.ReplaceAll(res.Detail, "```", "'''") + "\n```\n")
		}
		b.WriteString("\n")
	}
	if cfg.Prompt != "" {
		fmt.Fprintf(&b, "Smoke prompt: _%s_\n\n", oneLine(cfg.Prompt))
	}
	if !res.Passed {
		b.WriteString("Nothing was rolled back: the agent runs as synced. Fix the Agent Spec in a new pull request, or re-sync the Application to re-run the check.\n\n")
	}
	fmt.Fprintf(&b, "<sub>Posted by the %s smoke hook. A re-run updates this comment.</sub>\n", cfg.Phase)
	return b.String()
}
