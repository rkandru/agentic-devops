package dispatchertest

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/rkandru/agentic-devops/src/factory-dispatcher/dispatcher"
)

// FakeForge is a Forge whose repositories are real git repositories on disk,
// so later tickets can apply and push real Submissions. Tickets, labels and
// comments live in memory.
type FakeForge struct {
	mu      sync.Mutex
	repoDir map[string]string
	tickets map[string]*dispatcher.Ticket
	// Comments posted by the Dispatcher, in order, keyed "repo#number".
	posted map[string][]string
	// Pull requests keyed by "repo#head-branch".
	prs map[string]*dispatcher.PullRequest
	// Check results keyed "repo@commit".
	checks map[string][]dispatcher.CheckResult
}

// NewFakeForge returns an empty forge.
func NewFakeForge() *FakeForge {
	return &FakeForge{
		repoDir: map[string]string{},
		tickets: map[string]*dispatcher.Ticket{},
		posted:  map[string][]string{},
		prs:     map[string]*dispatcher.PullRequest{},
		checks:  map[string][]dispatcher.CheckResult{},
	}
}

// AddRepo creates a git repository with one commit and returns that commit.
func (f *FakeForge) AddRepo(t *testing.T, name string) string {
	t.Helper()
	dir := t.TempDir()
	git := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", dir,
			"-c", "user.name=fixture", "-c", "user.email=fixture@example.com"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	git("commit", "-q", "--allow-empty", "-m", "initial")
	f.mu.Lock()
	f.repoDir[name] = dir
	f.mu.Unlock()
	return git("rev-parse", "HEAD")
}

// CommitToMain commits a file to the default branch and returns the new head.
func (f *FakeForge) CommitToMain(t *testing.T, repo, path, content string) string {
	t.Helper()
	f.mu.Lock()
	dir := f.repoDir[repo]
	f.mu.Unlock()
	full := filepath.Join(dir, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", "add " + path}, {"rev-parse", "HEAD"}} {
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=fixture", "-c", "user.email=fixture@example.com"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		if args[0] == "rev-parse" {
			return strings.TrimSpace(string(out))
		}
	}
	return ""
}

// AddTicket puts a Ticket on the forge.
func (f *FakeForge) AddTicket(t dispatcher.Ticket) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := t
	f.tickets[key(t.Repo, t.Number)] = &cp
}

// Ticket returns the Ticket as it stands now, for assertions.
func (f *FakeForge) Ticket(repo string, number int) dispatcher.Ticket {
	f.mu.Lock()
	defer f.mu.Unlock()
	return *f.tickets[key(repo, number)]
}

// Posted returns the comments the Dispatcher has posted on a Ticket.
func (f *FakeForge) Posted(repo string, number int) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.posted[key(repo, number)]...)
}

func key(repo string, number int) string { return fmt.Sprintf("%s#%d", repo, number) }

// ListTickets implements dispatcher.Forge.
func (f *FakeForge) ListTickets(_ context.Context, repo, label string) ([]dispatcher.Ticket, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []dispatcher.Ticket
	for _, t := range f.tickets {
		if t.Repo == repo && !t.Closed && t.HasLabel(label) {
			out = append(out, *t)
		}
	}
	return out, nil
}

// ReplaceLabel implements dispatcher.Forge.
func (f *FakeForge) ReplaceLabel(_ context.Context, repo string, number int, remove, add string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.tickets[key(repo, number)]
	if !ok {
		return fmt.Errorf("no ticket %s#%d", repo, number)
	}
	var labels []string
	for _, l := range t.Labels {
		if l != remove {
			labels = append(labels, l)
		}
	}
	t.Labels = append(labels, add)
	return nil
}

// Comment implements dispatcher.Forge.
func (f *FakeForge) Comment(_ context.Context, repo string, number int, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := key(repo, number)
	t, ok := f.tickets[k]
	if !ok {
		return fmt.Errorf("no ticket %s#%d", repo, number)
	}
	f.posted[k] = append(f.posted[k], body)
	t.Comments = append(t.Comments, dispatcher.Comment{Author: "factory", Body: body})
	return nil
}

// DefaultBranchHead implements dispatcher.Forge.
func (f *FakeForge) DefaultBranchHead(_ context.Context, repo string) (string, error) {
	f.mu.Lock()
	dir, ok := f.repoDir[repo]
	f.mu.Unlock()
	if !ok {
		return "", fmt.Errorf("no repo %s", repo)
	}
	out, err := exec.Command("git", "-C", dir, "rev-parse", "main").Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// BranchHead implements dispatcher.Forge.
func (f *FakeForge) BranchHead(_ context.Context, repo, branch string) (string, bool, error) {
	f.mu.Lock()
	dir, ok := f.repoDir[repo]
	f.mu.Unlock()
	if !ok {
		return "", false, fmt.Errorf("no repo %s", repo)
	}
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--verify", "-q", "refs/heads/"+branch).Output()
	if err != nil {
		return "", false, nil
	}
	return strings.TrimSpace(string(out)), true, nil
}

// ReadFile implements dispatcher.Forge: it reads path from the default branch.
func (f *FakeForge) ReadFile(_ context.Context, repo, path string) ([]byte, bool, error) {
	f.mu.Lock()
	dir, ok := f.repoDir[repo]
	f.mu.Unlock()
	if !ok {
		return nil, false, fmt.Errorf("no repo %s", repo)
	}
	out, err := exec.Command("git", "-C", dir, "show", "main:"+path).Output()
	if err != nil {
		return nil, false, nil
	}
	return out, true, nil
}

// SubmissionPaths implements dispatcher.Forge: every path any commit in the
// bundle touches after base, even one a later commit puts back.
func (f *FakeForge) SubmissionPaths(_ context.Context, repo, base string, bundle []byte) ([]string, error) {
	f.mu.Lock()
	dir, ok := f.repoDir[repo]
	f.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("no repo %s", repo)
	}
	tmp, err := os.MkdirTemp("", "submission-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	file := filepath.Join(tmp, "s.bundle")
	if err := os.WriteFile(file, bundle, 0o600); err != nil {
		return nil, err
	}
	ref := "refs/inspect/" + filepath.Base(tmp)
	if out, err := exec.Command("git", "-C", dir, "fetch", "-q", file, "HEAD:"+ref).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("read bundle: %v: %s", err, out)
	}
	defer exec.Command("git", "-C", dir, "update-ref", "-d", ref).Run()
	out, err := exec.Command("git", "-C", dir, "log", "--format=", "--name-only", "--no-renames", "-m", "-z", base+".."+ref).Output()
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, p := range strings.Split(string(out), "\x00") {
		if p != "" {
			paths = append(paths, p)
		}
	}
	return paths, nil
}

// Answer adds a comment to a Ticket as if its author had written it.
func (f *FakeForge) Answer(repo string, number int, author, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t := f.tickets[key(repo, number)]
	t.Comments = append(t.Comments, dispatcher.Comment{Author: author, Body: body})
}

// GetTicket implements dispatcher.Forge.
func (f *FakeForge) GetTicket(_ context.Context, repo string, number int) (dispatcher.Ticket, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.tickets[key(repo, number)]
	if !ok {
		return dispatcher.Ticket{}, fmt.Errorf("no ticket %s#%d", repo, number)
	}
	return *t, nil
}

// PushSubmission implements dispatcher.Forge: it fetches the bundle's HEAD into
// branch, which must be new or fast-forward, and returns the branch head.
func (f *FakeForge) PushSubmission(_ context.Context, repo, branch string, bundle []byte) (string, error) {
	f.mu.Lock()
	dir, ok := f.repoDir[repo]
	f.mu.Unlock()
	if !ok {
		return "", fmt.Errorf("no repo %s", repo)
	}
	tmp, err := os.MkdirTemp("", "submission-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	file := filepath.Join(tmp, "s.bundle")
	if err := os.WriteFile(file, bundle, 0o600); err != nil {
		return "", err
	}
	if out, err := exec.Command("git", "-C", dir, "fetch", "-q", file, "HEAD:refs/heads/"+branch).CombinedOutput(); err != nil {
		return "", fmt.Errorf("apply bundle: %v: %s", err, out)
	}
	out, err := exec.Command("git", "-C", dir, "rev-parse", branch).Output()
	return strings.TrimSpace(string(out)), err
}

// UpsertPullRequest implements dispatcher.Forge.
func (f *FakeForge) UpsertPullRequest(_ context.Context, pr dispatcher.PullRequest) (dispatcher.PullRequest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := key(pr.Repo, 0) + pr.Head
	cur, ok := f.prs[k]
	if !ok {
		pr.Number = len(f.prs) + 1
		pr.URL = fmt.Sprintf("https://fake.forge/%s/pull/%d", pr.Repo, pr.Number)
		cur = &pr
		f.prs[k] = cur
	}
	cur.Title, cur.Body, cur.Draft = pr.Title, pr.Body, pr.Draft
	return *cur, nil
}

// PullRequests returns every pull request on repo, for assertions.
func (f *FakeForge) PullRequests(repo string) []dispatcher.PullRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []dispatcher.PullRequest
	for _, pr := range f.prs {
		if pr.Repo == repo {
			out = append(out, *pr)
		}
	}
	return out
}

// BranchSubjects returns the commit subjects on branch after base, oldest
// first, or nil if the branch does not exist.
func (f *FakeForge) BranchSubjects(t *testing.T, repo, branch, base string) []string {
	t.Helper()
	f.mu.Lock()
	dir := f.repoDir[repo]
	f.mu.Unlock()
	if exec.Command("git", "-C", dir, "rev-parse", "--verify", "-q", branch).Run() != nil {
		return nil
	}
	out, err := exec.Command("git", "-C", dir, "log", "--reverse", "--format=%s", base+".."+branch).Output()
	if err != nil {
		t.Fatal(err)
	}
	if len(strings.TrimSpace(string(out))) == 0 {
		return []string{}
	}
	return strings.Split(strings.TrimSpace(string(out)), "\n")
}

// Commit is one commit a Coder makes: files to write and a subject.
type Commit struct {
	Subject string
	Files   map[string]string
	// Remove lists files to delete in this commit.
	Remove []string
}

// Bundle plays the Coder: it clones repo at base, makes the commits and returns
// them as a git bundle of base..HEAD.
func (f *FakeForge) Bundle(t *testing.T, repo, base string, commits ...Commit) []byte {
	t.Helper()
	f.mu.Lock()
	src := f.repoDir[repo]
	f.mu.Unlock()
	work := t.TempDir()
	git := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", work,
			"-c", "user.name=coder", "-c", "user.email=coder@example.com"}, args...)...)
		// Fixed dates make the same commits the same hashes in every clone, so a
		// Coder that rebuilds its history extends the branch instead of forking it.
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_DATE=2026-10-23T12:00:00Z", "GIT_COMMITTER_DATE=2026-10-23T12:00:00Z")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if out, err := exec.Command("git", "clone", "-q", src, work).CombinedOutput(); err != nil {
		t.Fatalf("clone: %v\n%s", err, out)
	}
	git("checkout", "-q", "--detach", base)
	for _, c := range commits {
		for name, content := range c.Files {
			if err := os.MkdirAll(filepath.Dir(filepath.Join(work, name)), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(work, name), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		for _, name := range c.Remove {
			if err := os.Remove(filepath.Join(work, name)); err != nil {
				t.Fatal(err)
			}
		}
		git("add", "-A")
		git("commit", "-q", "--allow-empty", "-m", c.Subject)
	}
	file := filepath.Join(t.TempDir(), "s.bundle")
	git("bundle", "create", "-q", file, "HEAD", "^"+base)
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// RemoveLabel removes a label from a Ticket, as an operator would.
func (f *FakeForge) RemoveLabel(repo string, number int, label string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t := f.tickets[key(repo, number)]
	var labels []string
	for _, l := range t.Labels {
		if l != label {
			labels = append(labels, l)
		}
	}
	t.Labels = labels
}

// AddLabel adds a label to a Ticket, as an operator would.
func (f *FakeForge) AddLabel(repo string, number int, label string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t := f.tickets[key(repo, number)]
	t.Labels = append(t.Labels, label)
}

// Retitle changes a Ticket's title, as an operator would.
func (f *FakeForge) Retitle(repo string, number int, title string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tickets[key(repo, number)].Title = title
}

// Close closes a Ticket, as an operator would. A closed Ticket is no longer
// listed, but GetTicket still returns it.
func (f *FakeForge) Close(repo string, number int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tickets[key(repo, number)].Closed = true
}

// SetChecks sets the CI results on ref (a branch or commit) of repo, as CI
// would report them. A required check with no result is pending.
func (f *FakeForge) SetChecks(t *testing.T, repo, ref string, results ...dispatcher.CheckResult) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	out, err := exec.Command("git", "-C", f.repoDir[repo], "rev-parse", ref).Output()
	if err != nil {
		t.Fatalf("rev-parse %s: %v", ref, err)
	}
	f.checks[repo+"@"+strings.TrimSpace(string(out))] = results
}

// CheckRuns implements dispatcher.Forge.
func (f *FakeForge) CheckRuns(_ context.Context, repo, commit string, names []string) ([]dispatcher.CheckResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []dispatcher.CheckResult
	for _, name := range names {
		r := dispatcher.CheckResult{Name: name, State: dispatcher.CheckPending}
		for _, got := range f.checks[repo+"@"+commit] {
			if got.Name == name {
				r = got
			}
		}
		out = append(out, r)
	}
	return out, nil
}

// PullRequest returns the pull request with head branch, for assertions.
func (f *FakeForge) PullRequest(repo, head string) (dispatcher.PullRequest, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	pr, ok := f.prs[key(repo, 0)+head]
	if !ok {
		return dispatcher.PullRequest{}, false
	}
	return *pr, true
}
