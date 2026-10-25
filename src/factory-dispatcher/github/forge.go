package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/rkandru/agentic-devops/src/factory-dispatcher/dispatcher"
)

// maxLogTail bounds the job log the Forge hands back for a failed check; the
// Dispatcher trims it further to fit a Turn.
const maxLogTail = 16 << 10

// Config configures the Forge.
type Config struct {
	// AppID and PrivateKeyPEM identify the Dispatcher's GitHub App.
	AppID         int64
	PrivateKeyPEM []byte
	// CacheDir holds the bare clones used to apply and inspect Submissions.
	CacheDir string
	// BaseURL is the REST API root; empty means api.github.com.
	BaseURL string
	// RemoteURL gives the git URL of a repo; nil means github.com over HTTPS.
	RemoteURL  func(repo string) string
	HTTPClient *http.Client
	Now        func() time.Time
}

// Forge implements dispatcher.Forge on GitHub.
type Forge struct {
	api       *client
	auth      *appAuth
	git       *gitCache
	remoteURL func(repo string) string
}

var _ dispatcher.Forge = (*Forge)(nil)

// New returns a Forge acting as the GitHub App in cfg.
func New(cfg Config) (*Forge, error) {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://api.github.com"
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = newHTTPClient()
	}
	if cfg.RemoteURL == nil {
		cfg.RemoteURL = func(repo string) string { return "https://github.com/" + repo + ".git" }
	}
	if cfg.CacheDir == "" {
		return nil, errors.New("github forge: CacheDir is required")
	}
	auth, err := newAppAuth(cfg.AppID, cfg.PrivateKeyPEM, cfg.Now)
	if err != nil {
		return nil, err
	}
	return &Forge{
		api:       &client{base: strings.TrimRight(cfg.BaseURL, "/"), http: cfg.HTTPClient},
		auth:      auth,
		git:       &gitCache{root: cfg.CacheDir},
		remoteURL: cfg.RemoteURL,
	}, nil
}

// token returns the installation token for repo.
func (f *Forge) token(ctx context.Context, repo string) (string, error) {
	return f.auth.token(ctx, f.api, repo)
}

func (f *Forge) rest(ctx context.Context, repo, method, path string, body, out any) error {
	tok, err := f.token(ctx, repo)
	if err != nil {
		return err
	}
	return f.api.send(ctx, tok, method, path, body, out)
}

type issue struct {
	Number      int       `json:"number"`
	Title       string    `json:"title"`
	Body        string    `json:"body"`
	State       string    `json:"state"`
	CreatedAt   time.Time `json:"created_at"`
	PullRequest *struct{} `json:"pull_request"`
	Labels      []struct {
		Name string `json:"name"`
	} `json:"labels"`
}

func (f *Forge) ticket(ctx context.Context, repo string, is issue) (dispatcher.Ticket, error) {
	tok, err := f.token(ctx, repo)
	if err != nil {
		return dispatcher.Ticket{}, err
	}
	t := dispatcher.Ticket{
		Repo: repo, Number: is.Number, Title: is.Title, Body: is.Body,
		Closed: is.State == "closed", CreatedAt: is.CreatedAt,
	}
	for _, l := range is.Labels {
		t.Labels = append(t.Labels, l.Name)
	}
	type comment struct {
		Body string `json:"body"`
		User struct {
			Login string `json:"login"`
		} `json:"user"`
	}
	comments, err := getAll(ctx, f.api, tok, fmt.Sprintf("/repos/%s/issues/%d/comments?per_page=100", repo, is.Number), array[comment])
	if err != nil {
		return t, err
	}
	for _, c := range comments {
		t.Comments = append(t.Comments, dispatcher.Comment{Author: c.User.Login, Body: c.Body})
	}
	// GitHub's native issue dependencies are the Blocking Edges. A closed
	// blocker is already satisfied. A blocker in another repo cannot be
	// represented, and starting the Ticket regardless would be unsafe, so it
	// fails the Ticket's sweep instead.
	type blocker struct {
		Number        int    `json:"number"`
		State         string `json:"state"`
		RepositoryURL string `json:"repository_url"`
	}
	blockers, err := getAll(ctx, f.api, tok, fmt.Sprintf("/repos/%s/issues/%d/dependencies/blocked_by?per_page=100", repo, is.Number), array[blocker])
	if err != nil {
		return t, fmt.Errorf("read the dependencies of %s#%d: %w", repo, is.Number, err)
	}
	for _, b := range blockers {
		if b.State == "closed" {
			continue
		}
		if !strings.HasSuffix(b.RepositoryURL, "/repos/"+repo) {
			return t, fmt.Errorf("%s#%d is blocked by #%d in another repository (%s), which the factory does not support", repo, is.Number, b.Number, b.RepositoryURL)
		}
		t.BlockedBy = append(t.BlockedBy, b.Number)
	}
	return t, nil
}

// ListTickets implements dispatcher.Forge: open issues (not pull requests).
func (f *Forge) ListTickets(ctx context.Context, repo, label string) ([]dispatcher.Ticket, error) {
	tok, err := f.token(ctx, repo)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/repos/%s/issues?state=open&labels=%s&sort=created&direction=asc&per_page=100", repo, url.QueryEscape(label))
	issues, err := getAll(ctx, f.api, tok, path, array[issue])
	if err != nil {
		return nil, err
	}
	var out []dispatcher.Ticket
	for _, is := range issues {
		if is.PullRequest != nil {
			continue
		}
		t, err := f.ticket(ctx, repo, is)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

// GetTicket implements dispatcher.Forge: open or closed.
func (f *Forge) GetTicket(ctx context.Context, repo string, number int) (dispatcher.Ticket, error) {
	var is issue
	if err := f.rest(ctx, repo, "GET", fmt.Sprintf("/repos/%s/issues/%d", repo, number), nil, &is); err != nil {
		return dispatcher.Ticket{}, err
	}
	return f.ticket(ctx, repo, is)
}

// ReplaceLabel implements dispatcher.Forge. The new label is added before the
// old one is removed, so the Ticket never has neither: the Dispatcher cancels
// a Run the first time it sees agent-running missing.
func (f *Forge) ReplaceLabel(ctx context.Context, repo string, number int, remove, add string) error {
	base := fmt.Sprintf("/repos/%s/issues/%d/labels", repo, number)
	if err := f.rest(ctx, repo, "POST", base, map[string][]string{"labels": {add}}, nil); err != nil {
		return err
	}
	err := f.rest(ctx, repo, "DELETE", base+"/"+url.PathEscape(remove), nil, nil)
	if err != nil && !isNotFound(err) {
		return err
	}
	return nil
}

// Comment implements dispatcher.Forge.
func (f *Forge) Comment(ctx context.Context, repo string, number int, body string) error {
	return f.rest(ctx, repo, "POST", fmt.Sprintf("/repos/%s/issues/%d/comments", repo, number), map[string]string{"body": body}, nil)
}

// DefaultBranchHead implements dispatcher.Forge.
func (f *Forge) DefaultBranchHead(ctx context.Context, repo string) (string, error) {
	branch, err := f.defaultBranch(ctx, repo)
	if err != nil {
		return "", err
	}
	head, ok, err := f.BranchHead(ctx, repo, branch)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("%s has no branch %s", repo, branch)
	}
	return head, nil
}

func (f *Forge) defaultBranch(ctx context.Context, repo string) (string, error) {
	var r struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := f.rest(ctx, repo, "GET", "/repos/"+repo, nil, &r); err != nil {
		return "", err
	}
	return r.DefaultBranch, nil
}

// BranchHead implements dispatcher.Forge.
func (f *Forge) BranchHead(ctx context.Context, repo, branch string) (string, bool, error) {
	var ref struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	err := f.rest(ctx, repo, "GET", "/repos/"+repo+"/git/ref/heads/"+branch, nil, &ref)
	if isNotFound(err) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return ref.Object.SHA, true, nil
}

// ReadFile implements dispatcher.Forge. Without a ref, the contents API reads
// the repo's default branch, whatever its name.
func (f *Forge) ReadFile(ctx context.Context, repo, path string) ([]byte, bool, error) {
	tok, err := f.token(ctx, repo)
	if err != nil {
		return nil, false, err
	}
	data, _, err := f.api.do(ctx, tok, "GET", "/repos/"+repo+"/contents/"+path, nil, "application/vnd.github.raw+json")
	if isNotFound(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return data, true, nil
}

// SubmissionPaths implements dispatcher.Forge: every path any commit in the
// bundle touches after base, renames off so both ends show, merges diffed
// against each parent.
func (f *Forge) SubmissionPaths(ctx context.Context, repo, base string, bundle []byte) ([]string, error) {
	var paths []string
	err := f.withRepo(ctx, repo, func(dir string, env []string, _ string) error {
		ref, _, err := fetchBundle(ctx, dir, env, bundle)
		if err != nil {
			return err
		}
		defer runGit(ctx, dir, env, "update-ref", "-d", ref)
		out, err := runGit(ctx, dir, env, "log", "--format=", "--name-only", "--no-renames", "-m", "-z", base+".."+ref)
		if err != nil {
			return err
		}
		for _, p := range strings.Split(string(out), "\x00") {
			if p != "" {
				paths = append(paths, p)
			}
		}
		return nil
	})
	return paths, err
}

// PushSubmission implements dispatcher.Forge. The push is not forced, so an
// existing branch only fast-forwards. A bundle must build on a commit GitHub
// already has, or reading it fails.
func (f *Forge) PushSubmission(ctx context.Context, repo, branch string, bundle []byte) (string, error) {
	var head string
	err := f.withRepo(ctx, repo, func(dir string, env []string, remote string) error {
		ref, sha, err := fetchBundle(ctx, dir, env, bundle)
		if err != nil {
			return err
		}
		defer runGit(ctx, dir, env, "update-ref", "-d", ref)
		if _, err := runGit(ctx, dir, env, "push", "-q", remote, sha+":refs/heads/"+branch); err != nil {
			return err
		}
		head = sha
		return nil
	})
	return head, err
}

type pull struct {
	Number  int    `json:"number"`
	NodeID  string `json:"node_id"`
	HTMLURL string `json:"html_url"`
	Draft   bool   `json:"draft"`
}

// UpsertPullRequest implements dispatcher.Forge. REST cannot change a pull
// request's draft state, so that goes through GraphQL.
func (f *Forge) UpsertPullRequest(ctx context.Context, pr dispatcher.PullRequest) (dispatcher.PullRequest, error) {
	owner, _, _ := strings.Cut(pr.Repo, "/")
	tok, err := f.token(ctx, pr.Repo)
	if err != nil {
		return pr, err
	}
	open, err := getAll(ctx, f.api, tok,
		fmt.Sprintf("/repos/%s/pulls?state=open&head=%s&per_page=100", pr.Repo, url.QueryEscape(owner+":"+pr.Head)), array[pull])
	if err != nil {
		return pr, err
	}
	var cur pull
	if len(open) == 0 {
		base, err := f.defaultBranch(ctx, pr.Repo)
		if err != nil {
			return pr, err
		}
		err = f.rest(ctx, pr.Repo, "POST", "/repos/"+pr.Repo+"/pulls", map[string]any{
			"title": pr.Title, "body": pr.Body, "head": pr.Head, "base": base, "draft": pr.Draft,
		}, &cur)
		if err != nil {
			return pr, err
		}
	} else {
		cur = open[0]
		if err := f.rest(ctx, pr.Repo, "PATCH", fmt.Sprintf("/repos/%s/pulls/%d", pr.Repo, cur.Number),
			map[string]string{"title": pr.Title, "body": pr.Body}, nil); err != nil {
			return pr, err
		}
		if cur.Draft != pr.Draft {
			mutation := "markPullRequestReadyForReview"
			if pr.Draft {
				mutation = "convertPullRequestToDraft"
			}
			if err := f.graphQL(ctx, pr.Repo, fmt.Sprintf(
				`mutation($id: ID!) { %s(input: {pullRequestId: $id}) { pullRequest { id } } }`, mutation),
				map[string]any{"id": cur.NodeID}); err != nil {
				return pr, err
			}
		}
	}
	pr.Number, pr.URL = cur.Number, cur.HTMLURL
	return pr, nil
}

func (f *Forge) graphQL(ctx context.Context, repo, query string, vars map[string]any) error {
	var out struct {
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := f.rest(ctx, repo, "POST", "/graphql", map[string]any{"query": query, "variables": vars}, &out); err != nil {
		return err
	}
	if len(out.Errors) > 0 {
		return fmt.Errorf("github graphql: %s", out.Errors[0].Message)
	}
	return nil
}

// CheckRuns implements dispatcher.Forge.
func (f *Forge) CheckRuns(ctx context.Context, repo, commit string, names []string) ([]dispatcher.CheckResult, error) {
	tok, err := f.token(ctx, repo)
	if err != nil {
		return nil, err
	}
	type run struct {
		ID         int64  `json:"id"`
		Name       string `json:"name"`
		Status     string `json:"status"`
		Conclusion string `json:"conclusion"`
		Output     struct {
			Title   string `json:"title"`
			Summary string `json:"summary"`
			Text    string `json:"text"`
		} `json:"output"`
	}
	runs, err := getAll(ctx, f.api, tok, fmt.Sprintf("/repos/%s/commits/%s/check-runs?per_page=100", repo, commit),
		func(data []byte) ([]run, error) {
			var page struct {
				CheckRuns []run `json:"check_runs"`
			}
			return page.CheckRuns, unmarshal(data, &page)
		})
	if err != nil {
		return nil, err
	}
	out := make([]dispatcher.CheckResult, 0, len(names))
	for _, name := range names {
		res := dispatcher.CheckResult{Name: name, State: dispatcher.CheckPending}
		var latest *run
		for i := range runs {
			if runs[i].Name == name && (latest == nil || runs[i].ID > latest.ID) {
				latest = &runs[i]
			}
		}
		if latest != nil && latest.Status == "completed" {
			switch latest.Conclusion {
			case "success", "neutral", "skipped":
				res.State = dispatcher.CheckPassed
			default:
				res.State = dispatcher.CheckFailed
				res.LogTail = f.logTail(ctx, repo, tok, latest.ID, latest.Output.Title+"\n"+latest.Output.Summary+"\n"+latest.Output.Text)
			}
		}
		out = append(out, res)
	}
	return out, nil
}

// logTail returns the end of a failed Actions job's log. For Actions, the
// check run id is the job id. If the log cannot be had, fallback (the check's
// own output) stands in.
func (f *Forge) logTail(ctx context.Context, repo, tok string, id int64, fallback string) string {
	data, _, err := f.api.do(ctx, tok, "GET", fmt.Sprintf("/repos/%s/actions/jobs/%d/logs", repo, id), nil, "")
	text := string(data)
	if err != nil || strings.TrimSpace(text) == "" {
		text = fallback
	}
	if len(text) > maxLogTail {
		text = text[len(text)-maxLogTail:]
	}
	return strings.TrimSpace(text)
}
