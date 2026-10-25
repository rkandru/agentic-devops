package dispatcher

import "time"

// Label names the Dispatcher drives.
const (
	LabelReady     = "ready-for-agent"
	LabelRunning   = "agent-running"
	LabelNeedsInfo = "needs-info"
	LabelHuman     = "ready-for-human"
)

// RepoConfig opts one repository in to the factory.
type RepoConfig struct {
	// Name is "owner/name".
	Name string
	// Agent is the kagent Agent that Coders for this repo run on.
	Agent string
}

// RunLimits bound a Run (spec: 60 minutes active, 3 CI Rounds).
type RunLimits struct {
	ActiveTime time.Duration
	CIRounds   int
}

// Config is the Dispatcher's configuration.
type Config struct {
	Repos         []RepoConfig
	SweepInterval time.Duration
	Limits        RunLimits
	// MaxConcurrentRuns caps how many Runs are unfinished at once, across all
	// repos. Less than 1 means 1.
	MaxConcurrentRuns int
	// ProtectedPaths are the factory-wide Protected Paths, which every repo
	// gets on top of its Factory Contract's own.
	ProtectedPaths []string
}

// DefaultConfig returns the phase 1 homelab defaults.
func DefaultConfig() Config {
	return Config{
		SweepInterval:     60 * time.Second,
		MaxConcurrentRuns: 1,
		Limits:            RunLimits{ActiveTime: 60 * time.Minute, CIRounds: 3},
		// The guards on the factory itself: the Contract, the CI gate that
		// vets agent work and CODEOWNERS (ADR 0010).
		ProtectedPaths: []string{ContractPath, ".github/workflows/", ".github/CODEOWNERS"},
	}
}
