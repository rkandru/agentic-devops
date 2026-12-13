// Command crd2schema turns CustomResourceDefinitions into kubeconform JSON
// schemas, one <kind>_<version>.json per served version (lowercase kind, as
// kubeconform's {{.ResourceKind}} expects). It reads YAML or JSON on stdin: a
// single CRD, a multi-document stream, or a `kubectl get crd -o json` List.
//
// Objects that declare properties are made strict (additionalProperties:
// false), so a field rendered in the wrong place fails instead of being
// silently pruned by the API server. x-kubernetes-int-or-string becomes
// string-or-integer.
//
//	kubectl get crd -o json agents.api.kagent.dev | crd2schema -out schemas/kagent
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"
)

func main() {
	out := flag.String("out", ".", "directory to write schemas into")
	group := flag.String("group", "", "only CRDs of this API group")
	kinds := flag.String("kinds", "", "only these kinds (comma-separated)")
	flag.Parse()
	n, err := convert(os.Stdin, *out, *group, *kinds)
	if err != nil {
		fmt.Fprintln(os.Stderr, "crd2schema:", err)
		os.Exit(1)
	}
	if n == 0 {
		fmt.Fprintln(os.Stderr, "crd2schema: no matching CRDs on stdin")
		os.Exit(1)
	}
}

type crd struct {
	Kind string `yaml:"kind"`
	Spec struct {
		Group string `yaml:"group"`
		Names struct {
			Kind string `yaml:"kind"`
		} `yaml:"names"`
		Versions []struct {
			Name   string `yaml:"name"`
			Served bool   `yaml:"served"`
			Schema struct {
				OpenAPIV3Schema map[string]any `yaml:"openAPIV3Schema"`
			} `yaml:"schema"`
		} `yaml:"versions"`
	} `yaml:"spec"`
	Items []crd `yaml:"items"`
}

func convert(r io.Reader, out, group, kinds string) (int, error) {
	want := map[string]bool{}
	for _, k := range strings.Split(kinds, ",") {
		if k != "" {
			want[k] = true
		}
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return 0, err
	}
	dec := yaml.NewDecoder(r)
	n := 0
	for {
		var doc crd
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			return n, nil
		}
		if err != nil {
			return n, err
		}
		docs := []crd{doc}
		if doc.Kind == "List" {
			docs = doc.Items
		}
		for _, c := range docs {
			if c.Kind != "CustomResourceDefinition" || (group != "" && c.Spec.Group != group) || (len(want) > 0 && !want[c.Spec.Names.Kind]) {
				continue
			}
			for _, v := range c.Spec.Versions {
				if !v.Served || v.Schema.OpenAPIV3Schema == nil {
					continue
				}
				s := strict(v.Schema.OpenAPIV3Schema)
				b, err := json.MarshalIndent(s, "", "  ")
				if err != nil {
					return n, err
				}
				name := fmt.Sprintf("%s_%s.json", strings.ToLower(c.Spec.Names.Kind), v.Name)
				if err := os.WriteFile(filepath.Join(out, name), append(b, '\n'), 0o644); err != nil {
					return n, err
				}
				n++
			}
		}
	}
}

func strict(v any) any {
	switch t := v.(type) {
	case map[string]any:
		m := map[string]any{}
		for k, x := range t {
			m[k] = strict(x)
		}
		if _, ok := m["properties"]; ok && m["x-kubernetes-preserve-unknown-fields"] != true {
			if _, set := m["additionalProperties"]; !set {
				m["additionalProperties"] = false
			}
		}
		if m["x-kubernetes-int-or-string"] == true {
			delete(m, "type")
			m["oneOf"] = []any{map[string]any{"type": "string"}, map[string]any{"type": "integer"}}
		}
		return m
	case []any:
		for i := range t {
			t[i] = strict(t[i])
		}
		return t
	}
	return v
}
