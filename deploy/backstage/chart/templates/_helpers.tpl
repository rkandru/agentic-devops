{{- define "backstage.labels" -}}
app.kubernetes.io/name: backstage
app.kubernetes.io/part-of: agent-platform
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}
{{- define "backstage.selector" -}}
app.kubernetes.io/name: backstage
app.kubernetes.io/component: backend
{{- end }}
{{- define "backstage.pgSelector" -}}
app.kubernetes.io/name: backstage
app.kubernetes.io/component: postgres
{{- end }}
{{- define "backstage.dbHost" -}}
{{- if .Values.database.inCluster -}}
backstage-postgres.{{ .Release.Namespace }}.svc.cluster.local
{{- else -}}
{{ required "database.host is required when database.inCluster is false" .Values.database.host }}
{{- end -}}
{{- end }}
