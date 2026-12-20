{{- define "firstline.name" -}}
{{- if contains .Chart.Name .Release.Name }}{{ .Release.Name | trunc 63 | trimSuffix "-" }}{{ else }}{{ printf "%s-%s" .Release.Name .Chart.Name | trunc 63 | trimSuffix "-" }}{{ end -}}
{{- end }}
{{- define "firstline.selector" -}}
app.kubernetes.io/name: {{ .Chart.Name }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}
{{- define "firstline.labels" -}}
{{ include "firstline.selector" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version }}
{{- end }}
{{- define "firstline.check" -}}
{{- if not .Values.publicUrl }}{{ fail "publicUrl is required, for example https://firstline.example.com" }}{{ end -}}
{{- if and (gt (int .Values.replicas) 1) (not .Values.database.existingSecret) }}{{ fail "more than one replica needs Postgres: set database.existingSecret" }}{{ end -}}
{{- if and .Values.database.existingSecret (not .Values.secretKey.existingSecret) }}{{ fail "Postgres needs secretKey.existingSecret, so every replica uses the same key" }}{{ end -}}
{{- end }}
