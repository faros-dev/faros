{{- define "reagent.name" -}}
{{- .Release.Name | trunc 53 | trimSuffix "-" -}}
{{- end -}}

{{- define "reagent.labels" -}}
app.kubernetes.io/name: reagent
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- /* "+" is not allowed in a label value, and Flux appends "+<digest>" to the version of a chart it installs from an OCI repository. */}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end -}}

{{- define "reagent.selector" -}}
app.kubernetes.io/name: reagent
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/component: server
{{- end -}}

{{- define "reagent.postgresSelector" -}}
app.kubernetes.io/name: reagent
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/component: postgres
{{- end -}}

{{- define "reagent.databaseSecret" -}}
{{- if .Values.database.existingSecret -}}
{{ .Values.database.existingSecret }}
{{- else -}}
{{ include "reagent.name" . }}
{{- end -}}
{{- end -}}

{{- define "reagent.githubSecret" -}}
{{- if .Values.github.existingSecret -}}
{{ .Values.github.existingSecret }}
{{- else -}}
{{ include "reagent.name" . }}
{{- end -}}
{{- end -}}

{{- define "reagent.oidcSecret" -}}
{{- if .Values.oidc.existingSecret -}}
{{ .Values.oidc.existingSecret }}
{{- else -}}
{{ include "reagent.name" . }}
{{- end -}}
{{- end -}}

{{- define "reagent.databaseURL" -}}
{{- if .Values.postgres.enabled -}}
postgres://reagent:{{ .Values.postgres.password }}@{{ include "reagent.name" . }}-postgres:5432/reagent?sslmode=disable
{{- else -}}
{{ required "set database.url, database.existingSecret or postgres.enabled" .Values.database.url }}
{{- end -}}
{{- end -}}
