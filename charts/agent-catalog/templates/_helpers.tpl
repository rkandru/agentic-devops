{{/* Every catalog file of one kind, parsed and checked: list of objects. */}}
{{- define "agent-catalog.load" -}}
{{- $root := index . 0 -}}
{{- $glob := index . 1 -}}
{{- $kind := index . 2 -}}
{{- $out := list -}}
{{- range $path, $_ := $root.Files.Glob $glob -}}
{{- $doc := $root.Files.Get $path | fromYaml -}}
{{- if hasKey $doc "Error" -}}{{- fail (printf "%s: %s" $path $doc.Error) -}}{{- end -}}
{{- if ne (default "" $doc.apiVersion) "platform.agentic/v1" -}}{{- fail (printf "%s: apiVersion must be platform.agentic/v1" $path) -}}{{- end -}}
{{- if ne (default "" $doc.kind) $kind -}}{{- fail (printf "%s: kind must be %s" $path $kind) -}}{{- end -}}
{{- $name := required (printf "%s: metadata.name is required" $path) (dig "metadata" "name" "" $doc) -}}
{{- if ne (base $path) (printf "%s.yaml" $name) -}}{{- fail (printf "%s: file name must be %s.yaml" $path $name) -}}{{- end -}}
{{- $out = append $out $doc -}}
{{- end -}}
{{- dict "items" $out | toYaml -}}
{{- end -}}

{{- define "agent-catalog.labels" -}}
app.kubernetes.io/managed-by: agent-catalog-chart
app.kubernetes.io/part-of: agent-catalog
platform.agentic/catalog-kind: {{ . }}
{{- end -}}
