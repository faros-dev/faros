{{- define "faros.name" -}}
{{- .Release.Name | trunc 53 | trimSuffix "-" -}}
{{- end -}}

{{- define "faros.labels" -}}
app.kubernetes.io/name: faros
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- /* "+" is not allowed in a label value, and Flux appends "+<digest>" to the version of a chart it installs from an OCI repository. */}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end -}}

{{- define "faros.selector" -}}
app.kubernetes.io/name: faros
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/component: server
{{- end -}}

{{- define "faros.postgresSelector" -}}
app.kubernetes.io/name: faros
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/component: postgres
{{- end -}}

{{- define "faros.databaseSecret" -}}
{{- if .Values.database.existingSecret -}}
{{ .Values.database.existingSecret }}
{{- else -}}
{{ include "faros.name" . }}
{{- end -}}
{{- end -}}

{{- define "faros.githubSecret" -}}
{{- if .Values.github.existingSecret -}}
{{ .Values.github.existingSecret }}
{{- else -}}
{{ include "faros.name" . }}
{{- end -}}
{{- end -}}

{{- define "faros.oidcSecret" -}}
{{- if .Values.oidc.existingSecret -}}
{{ .Values.oidc.existingSecret }}
{{- else -}}
{{ include "faros.name" . }}
{{- end -}}
{{- end -}}

{{- define "faros.databaseURL" -}}
{{- if .Values.postgres.enabled -}}
postgres://faros:{{ .Values.postgres.password }}@{{ include "faros.name" . }}-postgres:5432/faros?sslmode=disable
{{- else -}}
{{ required "set database.url, database.existingSecret or postgres.enabled" .Values.database.url }}
{{- end -}}
{{- end -}}
