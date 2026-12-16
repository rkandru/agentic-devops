package builder

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/rkandru/agentic-devops/src/agentspec/catalog"
	"github.com/rkandru/agentic-devops/src/agentspec/spec"
	"github.com/rkandru/agentic-devops/src/agentspec/specwrite"
)

// SchemaPath is the Agent Spec JSON Schema, relative to the repo root.
const SchemaPath = "schemas/agent-spec.schema.json"

// maxArchiveBytes bounds the repo archive the builder downloads.
const maxArchiveBytes = 64 << 20

// Snapshot is the part of the repo the builder reads, at one commit of the
// configured branch: catalog/, the Agent Spec schema and agents/, extracted to
// a private folder. It is read-only once made.
type Snapshot struct {
	Dir     string // holds catalog/, schemas/agent-spec.schema.json and agents/
	Commit  string // the commit it was taken at, when the archive names it
	Branch  string
	Catalog *catalog.Catalog
	Schema  *spec.Schema
	Order   specwrite.KeyOrder
	taken   time.Time
}

// Source returns a Snapshot of the repo that is at most its TTL old.
type Source interface {
	Snapshot(ctx context.Context) (*Snapshot, error)
}

// ArchiveSource downloads the branch as a tar.gz (GitHub's codeload, which
// needs no token for a public repo and has no API rate limit) and keeps the
// extracted Snapshot for TTL. A replaced snapshot's folder is removed one
// refresh later, so a request still reading it (it takes milliseconds) is
// never cut short.
type ArchiveSource struct {
	URL     string // the tar.gz of the branch
	Branch  string
	TTL     time.Duration
	WorkDir string // where snapshots are extracted (an emptyDir in the pod)
	HTTP    *http.Client
	Now     func() time.Time

	mu                sync.Mutex
	current, previous *Snapshot
}

// Snapshot implements Source.
func (s *ArchiveSource) Snapshot(ctx context.Context) (*Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if s.current != nil && now.Sub(s.current.taken) < s.TTL {
		return s.current, nil
	}
	snap, err := s.fetch(ctx)
	if err != nil {
		return nil, err
	}
	snap.taken = now
	if s.previous != nil {
		_ = os.RemoveAll(s.previous.Dir)
	}
	s.previous, s.current = s.current, snap
	return snap, nil
}

func (s *ArchiveSource) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *ArchiveSource) fetch(ctx context.Context) (*Snapshot, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.URL, nil)
	if err != nil {
		return nil, err
	}
	client := s.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download the repo at branch %s: %w", s.Branch, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download the repo at branch %s: %s answered %d", s.Branch, s.URL, resp.StatusCode)
	}
	dir, err := os.MkdirTemp(s.WorkDir, "snapshot-")
	if err != nil {
		return nil, err
	}
	commit, err := extract(io.LimitReader(resp.Body, maxArchiveBytes), dir)
	if err == nil {
		var snap *Snapshot
		if snap, err = Load(dir, s.Branch, commit); err == nil {
			return snap, nil
		}
	}
	_ = os.RemoveAll(dir)
	return nil, err
}

// Load reads a Snapshot already extracted in dir.
func Load(dir, branch, commit string) (*Snapshot, error) {
	cat, err := catalog.Load(filepath.Join(dir, "catalog"))
	if err != nil {
		return nil, fmt.Errorf("read the Catalog: %w", err)
	}
	schemaFile := filepath.Join(dir, filepath.FromSlash(SchemaPath))
	schema, err := spec.LoadSchema(schemaFile)
	if err != nil {
		return nil, err
	}
	order, err := specwrite.LoadKeyOrder(schemaFile)
	if err != nil {
		return nil, err
	}
	return &Snapshot{Dir: dir, Commit: commit, Branch: branch, Catalog: cat, Schema: schema, Order: order}, nil
}

// wanted reports whether a repo path is part of a Snapshot.
func wanted(p string) bool {
	return p == SchemaPath || strings.HasPrefix(p, "catalog/") || strings.HasPrefix(p, "agents/")
}

// extract writes the wanted regular files of a GitHub tar.gz into dir and
// returns the commit from git archive's global header. The archive's single
// top folder is dropped. Links and anything that would leave dir are skipped.
func extract(r io.Reader, dir string) (string, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return "", fmt.Errorf("the repo archive is not gzip: %w", err)
	}
	tr := tar.NewReader(gz)
	var commit string
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return commit, nil
		}
		if err != nil {
			return "", fmt.Errorf("read the repo archive: %w", err)
		}
		if h.Typeflag == tar.TypeXGlobalHeader {
			commit = h.PAXRecords["comment"]
			continue
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		name := path.Clean(h.Name)
		_, rel, ok := strings.Cut(name, "/")
		if !ok || !wanted(rel) || !filepath.IsLocal(rel) {
			continue
		}
		dst := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return "", err
		}
		f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return "", err
		}
		_, err = io.Copy(f, tr)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return "", err
		}
	}
}
