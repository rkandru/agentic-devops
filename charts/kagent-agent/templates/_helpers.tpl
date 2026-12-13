{{/* The agent's cluster name: <team>-<agent>, at most 63 characters. */}}
{{- define "kagent-agent.name" -}}
{{- $team := required "metadata.team is required (pass agents/<team>/<agent>/agent.yaml as a values file)" .Values.metadata.team -}}
{{- $agent := required "metadata.name is required (pass agents/<team>/<agent>/agent.yaml as a values file)" .Values.metadata.name -}}
{{- $name := printf "%s-%s" $team $agent -}}
{{- if gt (len $name) 63 -}}
{{- fail (printf "%s is %d characters; <team>-<agent> must be at most 63" $name (len $name)) -}}
{{- end -}}
{{- $name -}}
{{- end -}}

{{/* Labels on every rendered object. */}}
{{- define "kagent-agent.labels" -}}
platform.agentic/team: {{ .Values.metadata.team | quote }}
platform.agentic/agent: {{ .Values.metadata.name | quote }}
app.kubernetes.io/managed-by: kagent-agent-chart
{{- end -}}

{{/* metadata block shared by every object; call with (list $ "<suffix>"). */}}
{{- define "kagent-agent.metadata" -}}
{{- $root := index . 0 -}}
{{- $suffix := index . 1 -}}
name: {{ include "kagent-agent.name" $root }}{{ $suffix }}
namespace: {{ $root.Release.Namespace }}
labels:
  {{- include "kagent-agent.labels" $root | nindent 2 }}
{{- end -}}

{{/* The kagent skill source for one Agent Spec skill entry; call with (list $ $skill). */}}
{{- define "kagent-agent.skill" -}}
{{- $root := index . 0 -}}
{{- $s := index . 1 -}}
{{- if $s.central -}}
{{- $name := $s.central.name -}}
{{- $version := $s.central.version -}}
{{- $entry := dig $name $version dict $root.Values.skills -}}
{{- if not $entry -}}
{{- fail (printf "central skill %s %s is not in catalog/skills.yaml (pass it as a values file)" $name $version) -}}
{{- end -}}
name: {{ $name }}
source:
{{- if $entry.oci }}
  oci: {{ $entry.oci | quote }}
{{- else }}
  git:
    url: {{ required "catalog/skills.yaml has no repo" $root.Values.repo | quote }}
    {{- if not (kindIs "string" $entry.commit) }}
    {{- fail (printf "catalog/skills.yaml %s %s: commit must be a quoted 40-character SHA" $name $version) }}
    {{- end }}
    commit: {{ $entry.commit | quote }}
{{- end }}
{{- with $entry.path }}
  path: {{ . | quote }}
{{- end }}
{{- else if $s.git -}}
{{- $name := "" -}}
{{- if $s.git.path -}}
{{- $name = base $s.git.path -}}
{{- else -}}
{{- $name = base $s.git.url | trimSuffix ".git" -}}
{{- end -}}
name: {{ $name }}
source:
  git:
    url: {{ $s.git.url | quote }}
    commit: {{ $s.git.commit | quote }}
{{- with $s.git.path }}
  path: {{ . | quote }}
{{- end }}
{{- else -}}
{{- fail "a skill needs central or git" -}}
{{- end -}}
{{- end -}}
