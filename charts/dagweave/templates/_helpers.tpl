{{- define "dagweave.fullname" -}}
{{- if contains .Chart.Name .Release.Name }}{{ .Release.Name | trunc 63 | trimSuffix "-" }}{{ else }}{{ printf "%s-%s" .Release.Name .Chart.Name | trunc 63 | trimSuffix "-" }}{{ end }}
{{- end }}

{{- define "dagweave.labels" -}}
app.kubernetes.io/name: {{ .Chart.Name }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | default "unset" | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version }}
{{- end }}

{{- define "dagweave.selector" -}}
app.kubernetes.io/name: {{ .root.Chart.Name }}
app.kubernetes.io/instance: {{ .root.Release.Name }}
app.kubernetes.io/component: {{ .component }}
{{- end }}

{{- define "dagweave.image" -}}
{{- $tag := .image.tag | default .root.Chart.AppVersion -}}
{{- if not $tag }}{{ fail (printf "%s.image.tag is empty and the chart has no appVersion to fall back to. Name the build to run." .component) }}{{ end -}}
{{ .image.repository }}:{{ $tag }}
{{- end }}

{{- define "dagweave.host" -}}
{{- $u := urlParse . -}}
{{- if or (ne $u.scheme "https") (not $u.host) }}{{ fail (printf "%q must be an https URL with a host" .) }}{{ end -}}
{{ $u.host }}
{{- end }}

{{- /* "true" when the server runs the connector in its own process. */}}
{{- define "dagweave.embedded" -}}
{{- if and .Values.installConnector (not .Values.connector.deployment.enabled) }}true{{ end -}}
{{- end }}

{{- define "dagweave.generatedSecret" -}}
{{ include "dagweave.fullname" . }}-generated
{{- end }}
