package dispatcher

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// ContractPath is where a repo keeps its Factory Contract, on its default branch.
const ContractPath = "factory-contract.yaml"

// Contract is a repo's Factory Contract: its opt-in to the factory (ADR 0010).
type Contract struct {
	Version int `yaml:"version"`
	Harness struct {
		Image string `yaml:"image"`
	} `yaml:"harness"`
	// Setup commands the Coder runs once after cloning.
	Setup []string `yaml:"setup"`
	// Checks the Coder must run, and pass, before submitting.
	Checks []string `yaml:"checks"`
	// RequiredChecks names the CI checks that must be green before a pull request is ready. At least one is required.
	RequiredChecks []string `yaml:"requiredChecks"`
	// ProtectedPaths are extra Protected Paths, on top of the factory-wide defaults.
	ProtectedPaths []string `yaml:"protectedPaths"`
}

// ErrNoContract is returned by LoadContract when the repo has not opted in.
var ErrNoContract = errors.New("no " + ContractPath + " on the default branch")

// ErrInvalidContract is wrapped by ParseContract's errors.
var ErrInvalidContract = errors.New("invalid " + ContractPath)

// ParseContract reads a Factory Contract, rejecting unknown fields so a typo
// such as `protectedPath` cannot silently drop a protection.
func ParseContract(data []byte) (Contract, error) {
	var c Contract
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		return Contract{}, fmt.Errorf("%w: %v", ErrInvalidContract, err)
	}
	if c.Version != 1 {
		return Contract{}, fmt.Errorf("%w: version must be 1, got %d", ErrInvalidContract, c.Version)
	}
	if len(c.RequiredChecks) == 0 {
		return Contract{}, fmt.Errorf("%w: requiredChecks must name at least one CI check, or a pull request is never gated on green CI", ErrInvalidContract)
	}
	for _, p := range c.ProtectedPaths {
		if _, err := path.Match(p, ""); err != nil {
			return Contract{}, fmt.Errorf("%w: protectedPaths entry %q: %v", ErrInvalidContract, p, err)
		}
	}
	return c, nil
}

// LoadContract reads repo's Factory Contract from its default branch. It
// returns ErrNoContract if there is none.
func (d *Dispatcher) LoadContract(ctx context.Context, repo string) (Contract, error) {
	data, ok, err := d.forge.ReadFile(ctx, repo, ContractPath)
	if err != nil {
		return Contract{}, err
	}
	if !ok {
		return Contract{}, ErrNoContract
	}
	return ParseContract(data)
}

// refusedPaths returns the changed paths that fall under a Protected Path: the
// factory-wide defaults plus the Contract's own. A Protected Path protects
// itself and, as a directory, everything beneath it; it may also be a glob.
func refusedPaths(changed, defaults []string, c Contract) []string {
	var protected []string
	for _, p := range append(append([]string{}, defaults...), c.ProtectedPaths...) {
		p = strings.TrimPrefix(strings.TrimPrefix(p, "./"), "/")
		if p = strings.TrimSuffix(p, "/"); p != "" {
			protected = append(protected, p)
		}
	}
	var refused []string
	for _, changedPath := range changed {
		for _, p := range protected {
			if matched, _ := path.Match(p, changedPath); matched || changedPath == p || strings.HasPrefix(changedPath, p+"/") {
				refused = append(refused, changedPath)
				break
			}
		}
	}
	sort.Strings(refused)
	return refused
}
