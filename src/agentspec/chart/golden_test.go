// Package chart holds the golden tests of charts/kagent-agent: helm template
// output for the fixture Agent Specs, kubeconform against the pinned kagent and
// External Secrets CRD schemas, and the labels every object must carry.
//
//	go test ./chart -update   # rewrite the golden files after a chart change
package chart

import (
	"bytes"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

var update = flag.Bool("update", false, "rewrite the golden files")

const (
	chartDir  = "../../../charts/kagent-agent"
	testdata  = "../testdata"
	goldenDir = "../testdata/golden"
	schemas   = "../../../schemas"
)

// The cases the ticket asks for, each a fixture Agent Spec under testdata/agents.
var cases = []struct{ name, agent string }{
	{"default-model", "demo/hello"},
	{"key-ref", "ci/own-key"},
	{"central-skill", "ci/central-skills"},
	{"external-skill", "ci/external-skill"},
	{"tool-allowlist", "ci/tool-allowlist"},
	{"external-service", "ci/external-service"},
	{"spec-example", "ci/jenkins-triage"},
}

func helmTemplate(t *testing.T, agentDir string, extra ...string) ([]byte, error) {
	t.Helper()
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skip("helm is not installed")
	}
	args := append([]string{"template", "agent", chartDir, "--namespace", "kagent",
		"--values", filepath.Join(agentDir, "agent.yaml"),
		"--values", filepath.Join(testdata, "catalog", "skills.yaml"),
		"--set-file", "promptText=" + filepath.Join(agentDir, "prompt.md"),
	}, extra...)
	var stderr bytes.Buffer
	cmd := exec.Command("helm", args...)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, &helmError{err, stderr.String()}
	}
	return out, nil
}

type helmError struct {
	err    error
	stderr string
}

func (e *helmError) Error() string { return e.err.Error() + ": " + e.stderr }

func TestGolden(t *testing.T) {
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := helmTemplate(t, filepath.Join(testdata, "agents", tc.agent))
			if err != nil {
				t.Fatal(err)
			}
			golden := filepath.Join(goldenDir, tc.name+".yaml")
			if *update {
				if err := os.MkdirAll(goldenDir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(golden, got, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatalf("%v (run go test ./chart -update)", err)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("helm template differs from %s (run go test ./chart -update and review the diff):\n%s", golden, got)
			}
		})
	}
}

// Every rendered object carries the team and agent labels.
func TestEveryObjectIsLabelled(t *testing.T) {
	for _, tc := range cases {
		team, agent, _ := strings.Cut(tc.agent, "/")
		out, err := helmTemplate(t, filepath.Join(testdata, "agents", tc.agent))
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		dec := yaml.NewDecoder(bytes.NewReader(out))
		for {
			var obj struct {
				Kind     string `yaml:"kind"`
				Metadata struct {
					Name      string            `yaml:"name"`
					Namespace string            `yaml:"namespace"`
					Labels    map[string]string `yaml:"labels"`
				} `yaml:"metadata"`
			}
			if err := dec.Decode(&obj); err != nil {
				break
			}
			if obj.Kind == "" {
				continue
			}
			n++
			l := obj.Metadata.Labels
			if l["platform.agentic/team"] != team || l["platform.agentic/agent"] != agent || l["app.kubernetes.io/managed-by"] != "kagent-agent-chart" {
				t.Errorf("%s: %s %s has labels %v", tc.name, obj.Kind, obj.Metadata.Name, l)
			}
			if obj.Metadata.Namespace != "kagent" || !strings.HasPrefix(obj.Metadata.Name, team+"-"+agent) {
				t.Errorf("%s: %s is %s/%s", tc.name, obj.Kind, obj.Metadata.Namespace, obj.Metadata.Name)
			}
		}
		if n < 2 {
			t.Errorf("%s: rendered only %d objects", tc.name, n)
		}
	}
}

// The golden output is valid against the CRD schemas of the pinned kagent and
// External Secrets versions (schemas/regen-crd-schemas.sh).
func TestKubeconform(t *testing.T) {
	bin, err := exec.LookPath("kubeconform")
	if err != nil {
		gopath, _ := exec.Command("go", "env", "GOPATH").Output()
		bin = filepath.Join(strings.TrimSpace(string(gopath)), "bin", "kubeconform")
		if _, err := os.Stat(bin); err != nil {
			t.Skip("kubeconform is not installed (go install github.com/yannh/kubeconform/cmd/kubeconform@latest)")
		}
	}
	goldens, _ := filepath.Glob(filepath.Join(goldenDir, "*.yaml"))
	if len(goldens) != len(cases) {
		t.Fatalf("found %d golden files, want %d", len(goldens), len(cases))
	}
	// Every schema is committed, so the check needs no network.
	args := append([]string{"-strict", "-summary",
		"-schema-location", schemas + "/kubernetes/{{.ResourceKind}}-{{.ResourceAPIVersion}}.json",
		"-schema-location", schemas + "/kagent/{{.ResourceKind}}_{{.ResourceAPIVersion}}.json",
		"-schema-location", schemas + "/external-secrets/{{.ResourceKind}}_{{.ResourceAPIVersion}}.json",
	}, goldens...)
	out, err := exec.Command(bin, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("kubeconform: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}

// The chart refuses inputs that agentspec validate would refuse, in case one
// reaches Argo CD anyway.
func TestChartRefusesBadInput(t *testing.T) {
	hello := filepath.Join(testdata, "agents", "demo", "hello")
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"name over 63", []string{"--set", "metadata.name=" + strings.Repeat("a", 60)}, "<team>-<agent> must be at most 63"},
		{"foreign keyRef", []string{"--set", "spec.model.provider=openai", "--set", "spec.model.name=x", "--set", "spec.model.keyRef=agents/platform/k"}, "must be under agents/demo/"},
		{"keyRef climbing out with ..", []string{"--set", "spec.model.provider=openai", "--set", "spec.model.name=x", "--set", "spec.model.keyRef=agents/demo/../platform/k"}, "must be under agents/demo/"},
		{"keyRef with a . segment", []string{"--set", "spec.model.provider=openai", "--set", "spec.model.name=x", "--set", "spec.model.keyRef=agents/demo/./k"}, "must be under agents/demo/"},
		{"keyRef with an empty segment", []string{"--set", "spec.model.provider=openai", "--set", "spec.model.name=x", "--set", "spec.model.keyRef=agents/demo//k"}, "must be under agents/demo/"},
		{"keyRef that is only the team folder", []string{"--set", "spec.model.provider=openai", "--set", "spec.model.name=x", "--set", "spec.model.keyRef=agents/demo/"}, "must be under agents/demo/"},
		{"keyRef of a team with the same prefix", []string{"--set", "spec.model.provider=openai", "--set", "spec.model.name=x", "--set", "spec.model.keyRef=agents/demo2/k"}, "must be under agents/demo/"},
		{"unknown provider", []string{"--set", "spec.model.provider=acme", "--set", "spec.model.name=x", "--set", "spec.model.keyRef=agents/demo/k"}, `model.provider "acme" is not one of`},
		{"unknown central skill", []string{"--set", "spec.skills[0].central.name=nope", "--set", "spec.skills[0].central.version=v1.0"}, "central skill nope v1.0 is not in catalog/skills.yaml"},
		{"unquoted SHA in skills.yaml", []string{"--set", "spec.skills[0].central.name=triage", "--set", "spec.skills[0].central.version=v1.0", "--set", "skills.triage.v1\\.0.commit=1234"}, "commit must be a quoted 40-character SHA"},
		{"empty prompt", []string{"--set-file", "promptText=" + os.DevNull}, "promptText is required"},
		{"no runtime", []string{"--set", "spec.runtime=null"}, "spec.runtime is required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := helmTemplate(t, hello, tc.args...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want ...%s...", err, tc.want)
			}
		})
	}
}
