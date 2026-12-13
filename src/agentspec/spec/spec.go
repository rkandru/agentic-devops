// Package spec reads and validates Agent Specs (agents/<team>/<agent>/agent.yaml),
// the one file a developer writes to onboard an agent (ADR 0012).
package spec

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Spec is the typed Agent Spec. JSON Schema (schemas/agent-spec.schema.json)
// is the format's definition; this struct only carries what the checks need.
type Spec struct {
	APIVersion string `yaml:"apiVersion"`
	Kind       string `yaml:"kind"`
	Metadata   struct {
		Name string `yaml:"name"`
		Team string `yaml:"team"`
	} `yaml:"metadata"`
	Spec struct {
		Description string   `yaml:"description"`
		Runtime     string   `yaml:"runtime"`
		Model       *Model   `yaml:"model"`
		Prompt      string   `yaml:"prompt"`
		Skills      []Skill  `yaml:"skills"`
		Tools       []Tools  `yaml:"tools"`
		External    []string `yaml:"externalServices"`
		Limits      struct {
			MonthlyBudgetUsd *float64 `yaml:"monthlyBudgetUsd"`
		} `yaml:"limits"`
		Smoke *struct {
			Prompt string `yaml:"prompt"`
		} `yaml:"smoke"`
	} `yaml:"spec"`
}

type Model struct {
	Provider string `yaml:"provider"`
	Name     string `yaml:"name"`
	KeyRef   string `yaml:"keyRef"`
}

type Skill struct {
	Central *CentralSkill `yaml:"central"`
	Git     *GitSkill     `yaml:"git"`
}

type CentralSkill struct {
	Name    string `yaml:"name"`
	Version string `yaml:"version"`
}

type GitSkill struct {
	URL    string `yaml:"url"`
	Commit string `yaml:"commit"`
	Path   string `yaml:"path"`
}

// Name is the skill's name on the cluster: the last segment of its path, or
// the repo name. The chart derives it the same way (charts/kagent-agent).
func (g GitSkill) Name() string {
	if g.Path != "" {
		return path.Base(g.Path)
	}
	return strings.TrimSuffix(path.Base(strings.TrimSuffix(g.URL, "/")), ".git")
}

type Tools struct {
	Server string   `yaml:"server"`
	Allow  []string `yaml:"allow"`
}

// ClusterName is the agent's name in the kagent namespace: <team>-<agent>.
func (s *Spec) ClusterName() string {
	return s.Metadata.Team + "-" + s.Metadata.Name
}

// File is one Agent Spec on disk: its path, raw document and typed form.
type File struct {
	Path string
	Raw  any // the YAML document as JSON-compatible values, for the schema
	Spec Spec
}

// Load reads one Agent Spec file.
func Load(p string) (*File, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	return Parse(p, b)
}

// Parse reads one Agent Spec from b; p is where it lives.
func Parse(p string, b []byte) (*File, error) {
	var raw any
	if err := yaml.Unmarshal(b, &raw); err != nil {
		return nil, fmt.Errorf("%s: not valid YAML: %w", p, err)
	}
	// Round-trip through JSON so the schema sees exactly what a JSON tool would.
	j, err := json.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	dec := json.NewDecoder(bytes.NewReader(j))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	f := &File{Path: p, Raw: doc}
	// A type mismatch is reported by the schema; keep whatever decoded.
	_ = yaml.Unmarshal(b, &f.Spec)
	return f, nil
}
