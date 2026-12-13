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
		"-schema-location", schemas + "/kubernetes/{{.ResourceKind}}{{.KindSuffix}}.json",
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

// The smoke-check hook Jobs (ticket 07) are bounded so a failing hook can never
// hold an Application's sync for long (PLATFORM-BUILD-NOTES finding 15), run
// as the platform's read-only ServiceAccount, and are locked down.
func TestSmokeJobs(t *testing.T) {
	hello := filepath.Join(testdata, "agents", "demo", "hello")
	type job struct {
		Metadata struct {
			Name        string            `yaml:"name"`
			Annotations map[string]string `yaml:"annotations"`
		} `yaml:"metadata"`
		Spec struct {
			BackoffLimit          *int `yaml:"backoffLimit"`
			ActiveDeadlineSeconds int  `yaml:"activeDeadlineSeconds"`
			PodFailurePolicy      struct {
				Rules []struct {
					Action string `yaml:"action"`
				} `yaml:"rules"`
			} `yaml:"podFailurePolicy"`
			Template struct {
				Metadata struct {
					Labels map[string]string `yaml:"labels"`
				} `yaml:"metadata"`
				Spec struct {
					ServiceAccountName string `yaml:"serviceAccountName"`
					SecurityContext    struct {
						RunAsNonRoot   bool `yaml:"runAsNonRoot"`
						SeccompProfile struct {
							Type string `yaml:"type"`
						} `yaml:"seccompProfile"`
					} `yaml:"securityContext"`
					Containers []struct {
						Image string `yaml:"image"`
						Env   []struct {
							Name  string `yaml:"name"`
							Value string `yaml:"value"`
						} `yaml:"env"`
						SecurityContext struct {
							ReadOnlyRootFilesystem   bool `yaml:"readOnlyRootFilesystem"`
							AllowPrivilegeEscalation *bool `yaml:"allowPrivilegeEscalation"`
							Capabilities             struct {
								Drop []string `yaml:"drop"`
							} `yaml:"capabilities"`
						} `yaml:"securityContext"`
						Resources struct {
							Limits map[string]string `yaml:"limits"`
						} `yaml:"resources"`
					} `yaml:"containers"`
				} `yaml:"spec"`
			} `yaml:"template"`
		} `yaml:"spec"`
	}
	jobs := func(t *testing.T, args ...string) map[string]job {
		out, err := helmTemplate(t, hello, append([]string{"--show-only", "templates/smoke-job.yaml"}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]job{}
		dec := yaml.NewDecoder(bytes.NewReader(out))
		for {
			var j job
			if dec.Decode(&j) != nil {
				break
			}
			got[j.Metadata.Annotations["argocd.argoproj.io/hook"]] = j
		}
		return got
	}

	got := jobs(t, "--set", "smokeCheck.revision=0123456789abcdef0123456789abcdef01234567", "--set", "spec.smoke.prompt=Say hi")
	for phase, name := range map[string]string{"PostSync": "demo-hello-smoke", "SyncFail": "demo-hello-smoke-syncfail"} {
		j, ok := got[phase]
		if !ok {
			t.Fatalf("no %s Job", phase)
		}
		s := j.Spec
		c := s.Template.Spec.Containers[0]
		env := map[string]string{}
		for _, e := range c.Env {
			env[e.Name] = e.Value
		}
		switch {
		case j.Metadata.Name != name:
			t.Errorf("%s: name %s", phase, j.Metadata.Name)
		case j.Metadata.Annotations["argocd.argoproj.io/hook-delete-policy"] != "BeforeHookCreation,HookSucceeded":
			t.Errorf("%s: delete policy %q", phase, j.Metadata.Annotations["argocd.argoproj.io/hook-delete-policy"])
		case s.BackoffLimit == nil || *s.BackoffLimit > 1 || s.ActiveDeadlineSeconds == 0 || s.ActiveDeadlineSeconds > 600:
			t.Errorf("%s: backoffLimit %v activeDeadlineSeconds %d", phase, s.BackoffLimit, s.ActiveDeadlineSeconds)
		case len(s.PodFailurePolicy.Rules) == 0 || s.PodFailurePolicy.Rules[0].Action != "FailJob":
			t.Errorf("%s: podFailurePolicy %+v", phase, s.PodFailurePolicy)
		case s.Template.Spec.ServiceAccountName != "agent-smoke" || s.Template.Metadata.Labels["platform.agentic/component"] != "agent-smoke":
			t.Errorf("%s: identity %s labels %v", phase, s.Template.Spec.ServiceAccountName, s.Template.Metadata.Labels)
		case !s.Template.Spec.SecurityContext.RunAsNonRoot || s.Template.Spec.SecurityContext.SeccompProfile.Type != "RuntimeDefault":
			t.Errorf("%s: pod securityContext %+v", phase, s.Template.Spec.SecurityContext)
		case !c.SecurityContext.ReadOnlyRootFilesystem || c.SecurityContext.AllowPrivilegeEscalation == nil || *c.SecurityContext.AllowPrivilegeEscalation ||
			len(c.SecurityContext.Capabilities.Drop) != 1 || c.SecurityContext.Capabilities.Drop[0] != "ALL":
			t.Errorf("%s: container securityContext %+v", phase, c.SecurityContext)
		case c.Resources.Limits["memory"] == "" || c.Resources.Limits["cpu"] == "":
			t.Errorf("%s: limits %v", phase, c.Resources.Limits)
		case !strings.Contains(c.Image, "@sha256:"):
			t.Errorf("%s: image %s is not pinned by digest", phase, c.Image)
		case env["PHASE"] != phase || env["AGENT_NAME"] != "demo-hello" || env["AGENT_PATH"] != "agents/demo/hello" ||
			env["REVISION"] != "0123456789abcdef0123456789abcdef01234567" || env["SMOKE_PROMPT"] != "Say hi":
			t.Errorf("%s: env %v", phase, env)
		}
	}

	if out, err := helmTemplate(t, hello, "--set", "smokeCheck.enabled=false"); err != nil || bytes.Contains(out, []byte("kind: Job")) {
		t.Errorf("smokeCheck.enabled=false: err %v, still renders a Job", err)
	}

	// A long <team>-<agent> still gives Job names within the 63-character job-name label.
	long := jobs(t, "--set", "metadata.name="+strings.Repeat("a", 55))
	for phase, j := range long {
		if n := len(j.Metadata.Name); n > 63 {
			t.Errorf("%s: name %s is %d characters", phase, j.Metadata.Name, n)
		}
	}
}
