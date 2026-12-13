// Package catalog reads the DevOps-owned Catalog (catalog/ in the repo) in the
// formats fixed by .scratch/agent-onboarding/contracts.md.
package catalog

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

const APIVersion = "platform.agentic/v1"

type Metadata struct {
	Name string `yaml:"name"`
}

type Tool struct {
	Name   string `yaml:"name"`
	Access string `yaml:"access"` // read | write
}

type McpServer struct {
	Metadata Metadata `yaml:"metadata"`
	Spec     struct {
		Description string `yaml:"description"`
		URL         string `yaml:"url"`
		Protocol    string `yaml:"protocol"`
		Tools       []Tool `yaml:"tools"`
	} `yaml:"spec"`
}

// Tool returns the server's tool with that name.
func (s McpServer) Tool(name string) (Tool, bool) {
	for _, t := range s.Spec.Tools {
		if t.Name == name {
			return t, true
		}
	}
	return Tool{}, false
}

// ToolNames lists the server's tools, sorted.
func (s McpServer) ToolNames() []string {
	names := make([]string, 0, len(s.Spec.Tools))
	for _, t := range s.Spec.Tools {
		names = append(names, t.Name)
	}
	sort.Strings(names)
	return names
}

type ExternalService struct {
	Metadata Metadata `yaml:"metadata"`
	Spec     struct {
		Description string `yaml:"description"`
		Origin      string `yaml:"origin"`
		Access      string `yaml:"access"`
	} `yaml:"spec"`
}

type Runtime struct {
	Metadata Metadata `yaml:"metadata"`
	Spec     struct {
		Description    string `yaml:"description"`
		HarnessType    string `yaml:"harnessType"`
		RequiresReview bool   `yaml:"requiresReview"`
	} `yaml:"spec"`
}

// SkillVersion is one central skill version: a digest-pinned OCI image (Commit
// is then the tagged commit it was built from, provenance only), or Commit+Path
// in SkillIndex.Repo.
type SkillVersion struct {
	Commit string `yaml:"commit"`
	Path   string `yaml:"path"`
	OCI    string `yaml:"oci"`
}

type SkillIndex struct {
	Repo   string                             `yaml:"repo"`
	Skills map[string]map[string]SkillVersion `yaml:"skills"`
}

type SkillSource struct {
	URL             string   `yaml:"url"`
	ApprovedCommits []string `yaml:"approvedCommits"`
}

type Team struct {
	GithubTeam   string  `yaml:"githubTeam"`
	SecretPath   string  `yaml:"secretPath"`
	BudgetCapUsd float64 `yaml:"budgetCapUsd"`
}

type Policy struct {
	DefaultBudgetCapUsd float64 `yaml:"defaultBudgetCapUsd"`
}

// Catalog is everything an Agent Spec may refer to.
type Catalog struct {
	McpServers       map[string]McpServer
	ExternalServices map[string]ExternalService
	Runtimes         map[string]Runtime
	Skills           SkillIndex
	SkillSources     []SkillSource
	Teams            map[string]Team
	Policy           Policy
}

// SkillSource returns the allowlisted external skill repo with that URL.
func (c *Catalog) SkillSource(url string) (SkillSource, bool) {
	for _, s := range c.SkillSources {
		if normalizeRepoURL(s.URL) == normalizeRepoURL(url) {
			return s, true
		}
	}
	return SkillSource{}, false
}

func normalizeRepoURL(u string) string {
	return strings.TrimSuffix(strings.TrimSuffix(u, "/"), ".git")
}

// Load reads the Catalog in dir. Every file must carry the expected apiVersion
// and kind, and every named entry's metadata.name must match its file name.
func Load(dir string) (*Catalog, error) {
	c := &Catalog{
		McpServers:       map[string]McpServer{},
		ExternalServices: map[string]ExternalService{},
		Runtimes:         map[string]Runtime{},
		Teams:            map[string]Team{},
	}
	if err := loadDir(dir, "mcp", "McpServer", c.McpServers, func(s McpServer) string { return s.Metadata.Name }); err != nil {
		return nil, err
	}
	if err := loadDir(dir, "external", "ExternalService", c.ExternalServices, func(s ExternalService) string { return s.Metadata.Name }); err != nil {
		return nil, err
	}
	if err := loadDir(dir, "runtimes", "Runtime", c.Runtimes, func(r Runtime) string { return r.Metadata.Name }); err != nil {
		return nil, err
	}
	if err := loadSkillIndex(filepath.Join(dir, "skills.yaml"), &c.Skills); err != nil {
		return nil, err
	}
	var sources struct {
		Sources []SkillSource `yaml:"sources"`
	}
	if err := loadFile(filepath.Join(dir, "skill-sources.yaml"), "SkillSources", &sources); err != nil {
		return nil, err
	}
	c.SkillSources = sources.Sources
	var teams struct {
		Teams map[string]Team `yaml:"teams"`
	}
	if err := loadFile(filepath.Join(dir, "teams.yaml"), "Teams", &teams); err != nil {
		return nil, err
	}
	c.Teams = teams.Teams
	if err := loadFile(filepath.Join(dir, "policy.yaml"), "Policy", &c.Policy); err != nil {
		return nil, err
	}
	return c, nil
}

var (
	sha40     = regexp.MustCompile(`^[0-9a-f]{40}$`)
	ociDigest = regexp.MustCompile(`^[^\s@]+@sha256:[0-9a-f]{64}$`)
)

// loadSkillIndex reads catalog/skills.yaml. Each version is a digest-pinned OCI
// image (what the Agent loads; its commit, if any, is provenance only) or a
// quoted 40-character commit in repo. Helm would turn an unquoted all-digit
// SHA into a float, so commits must be strings.
func loadSkillIndex(path string, into *SkillIndex) error {
	if err := loadFile(path, "SkillIndex", into); err != nil {
		return err
	}
	var raw struct {
		Skills map[string]map[string]map[string]any `yaml:"skills"`
	}
	if err := loadFile(path, "SkillIndex", &raw); err != nil {
		return err
	}
	for name, versions := range raw.Skills {
		for version, entry := range versions {
			commit, hasCommit := entry["commit"]
			oci, hasOCI := entry["oci"]
			if !hasCommit && !hasOCI {
				return fmt.Errorf("%s: %s %s: set oci (and optionally its provenance commit) or commit", path, name, version)
			}
			if hasCommit {
				if s, ok := commit.(string); !ok || !sha40.MatchString(s) {
					return fmt.Errorf("%s: %s %s: commit must be a quoted 40-character SHA, got %v", path, name, version, commit)
				}
			}
			if hasOCI {
				if s, ok := oci.(string); !ok || !ociDigest.MatchString(s) {
					return fmt.Errorf("%s: %s %s: oci must be pinned by digest (<ref>@sha256:<64 hex>), got %v", path, name, version, oci)
				}
			} else if into.Repo == "" {
				return fmt.Errorf("%s: repo is required for commit entries", path)
			}
		}
	}
	return nil
}

func loadDir[T any](root, sub, kind string, into map[string]T, name func(T) string) error {
	dir := filepath.Join(root, sub)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".yaml" {
			continue
		}
		path := filepath.Join(dir, e.Name())
		var v T
		if err := loadFile(path, kind, &v); err != nil {
			return err
		}
		n := name(v)
		if want := strings.TrimSuffix(e.Name(), ".yaml"); n != want {
			return fmt.Errorf("%s: metadata.name %q must match the file name %q", path, n, want)
		}
		into[n] = v
	}
	return nil
}

func loadFile(path, kind string, into any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var head struct {
		APIVersion string `yaml:"apiVersion"`
		Kind       string `yaml:"kind"`
	}
	if err := yaml.Unmarshal(b, &head); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if head.APIVersion != APIVersion || head.Kind != kind {
		return fmt.Errorf("%s: want apiVersion %s kind %s, got %q %q", path, APIVersion, kind, head.APIVersion, head.Kind)
	}
	if err := yaml.Unmarshal(b, into); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}
