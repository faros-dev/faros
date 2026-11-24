{{- define "agent.name" -}}
{{- .Release.Name | trunc 53 | trimSuffix "-" -}}
{{- end -}}

{{- define "agent.labels" -}}
app.kubernetes.io/name: reagent-agent
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- /* "+" is not allowed in a label value, and Flux appends "+<digest>" to the version of a chart it installs from an OCI repository. */}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end -}}

{{- define "agent.selector" -}}
app.kubernetes.io/name: reagent-agent
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/component: agent
{{- end -}}

{{- define "agent.tokenSecret" -}}
{{- .Values.registrationTokenSecret | default (printf "%s-registration" (include "agent.name" .)) -}}
{{- end -}}
