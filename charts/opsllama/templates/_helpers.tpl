{{/*
Expand the name of the chart.
*/}}
{{- define "opsllama.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Create a default fully qualified app name.
We truncate at 63 chars because some Kubernetes name fields are limited to this.
*/}}
{{- define "opsllama.fullname" -}}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- $name := default .Chart.Name .Values.nameOverride }}
{{- if contains $name .Release.Name }}
{{- .Release.Name | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}
{{- end }}

{{/*
Create chart name and version as used by the chart label.
*/}}
{{- define "opsllama.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Common labels
*/}}
{{- define "opsllama.labels" -}}
helm.sh/chart: {{ include "opsllama.chart" . }}
{{ include "opsllama.selectorLabels" . }}
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{/*
Selector labels
*/}}
{{- define "opsllama.selectorLabels" -}}
app.kubernetes.io/name: {{ include "opsllama.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{/*
Controller component selector labels
*/}}
{{- define "opsllama.controller.selectorLabels" -}}
{{ include "opsllama.selectorLabels" . }}
app.kubernetes.io/component: controller
{{- end }}

{{/*
Bundled Ollama component selector labels
*/}}
{{- define "opsllama.ollama.selectorLabels" -}}
{{ include "opsllama.selectorLabels" . }}
app.kubernetes.io/component: ollama
{{- end }}

{{/*
Name of the bundled Ollama resources.
*/}}
{{- define "opsllama.ollama.fullname" -}}
{{- printf "%s-ollama" (include "opsllama.fullname" .) | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
ServiceAccount name to use.
*/}}
{{- define "opsllama.serviceAccountName" -}}
{{- if .Values.serviceAccount.create }}
{{- default (include "opsllama.fullname" .) .Values.serviceAccount.name }}
{{- else }}
{{- if not .Values.serviceAccount.name -}}
{{- fail "serviceAccount.name must be set when serviceAccount.create=false" -}}
{{- end -}}
{{- .Values.serviceAccount.name }}
{{- end }}
{{- end }}

{{/*
Resolved container image reference (tag defaults to chart appVersion).
*/}}
{{- define "opsllama.image" -}}
{{- $tag := default .Chart.AppVersion .Values.image.tag -}}
{{- printf "%s:%s" .Values.image.repository $tag }}
{{- end }}

{{/*
Resolved Ollama URL: bundled service when mode=bundled, otherwise the
configured external URL.
*/}}
{{- define "opsllama.ollamaURL" -}}
{{- if eq .Values.ollama.mode "bundled" -}}
{{- printf "http://%s:%v" (include "opsllama.ollama.fullname" .) .Values.ollama.bundled.port }}
{{- else -}}
{{- .Values.ollama.url }}
{{- end }}
{{- end }}

{{/*
Name of the ConfigMap holding AGENTS.md, if any (existing one wins).
*/}}
{{- define "opsllama.agentsConfigMapName" -}}
{{- if .Values.agentsConfigMap }}
{{- .Values.agentsConfigMap }}
{{- else if .Values.agentsContent }}
{{- printf "%s-agents" (include "opsllama.fullname" .) }}
{{- end }}
{{- end }}

{{/*
Validate configuration combinations.
*/}}
{{- define "opsllama.validate" -}}
{{- $id := .Values.serviceAccount.identity -}}
{{- if not (has $id (list "irsa" "podIdentity" "secret" "none")) -}}
{{- fail (printf "serviceAccount.identity must be one of irsa|podIdentity|secret|none, got %q" $id) -}}
{{- end -}}
{{- if and (eq $id "irsa") .Values.serviceAccount.create (not .Values.serviceAccount.roleArn) -}}
{{- fail "serviceAccount.roleArn is required when serviceAccount.identity=irsa and serviceAccount.create=true" -}}
{{- end -}}
{{- if and (eq $id "secret") (not .Values.serviceAccount.awsCredentialsSecret) -}}
{{- fail "serviceAccount.awsCredentialsSecret is required when serviceAccount.identity=secret" -}}
{{- end -}}
{{- if not (has .Values.ollama.mode (list "external" "bundled")) -}}
{{- fail (printf "ollama.mode must be external or bundled, got %q" .Values.ollama.mode) -}}
{{- end -}}
{{- if and (eq .Values.ollama.mode "external") (not .Values.ollama.url) -}}
{{- fail "ollama.url is required when ollama.mode=external (an empty URL renders an empty OPSLLAMA_OLLAMA_HOST and only fails once the controller is running)" -}}
{{- end -}}
{{- if and .Values.rbac.create .Values.rbac.recovery.enabled -}}
{{- if not .Values.rbac.recovery.namespaces -}}
{{- fail "rbac.recovery.enabled=true requires a non-empty rbac.recovery.namespaces allow-list" -}}
{{- end -}}
{{- if ne (len .Values.rbac.recovery.namespaces) (len (.Values.rbac.recovery.namespaces | uniq)) -}}
{{- fail "rbac.recovery.namespaces must not contain duplicate namespace entries" -}}
{{- end -}}
{{- range $ns := .Values.rbac.recovery.namespaces -}}
{{- if not $ns -}}
{{- fail "rbac.recovery.namespaces must not contain empty namespace names" -}}
{{- end -}}
{{- if hasPrefix "kube-" $ns -}}
{{- fail (printf "rbac.recovery.namespaces must not include system namespace %q (kube-* namespaces are always protected)" $ns) -}}
{{- end -}}
{{- if eq $ns $.Release.Namespace -}}
{{- fail (printf "rbac.recovery.namespaces must not include the chart's own release namespace %q" $ns) -}}
{{- end -}}
{{- if has $ns $.Values.rbac.excludeNamespaces -}}
{{- fail (printf "rbac.recovery.namespaces includes %q which is in rbac.excludeNamespaces" $ns) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end }}
