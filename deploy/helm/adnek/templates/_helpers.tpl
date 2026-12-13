{{- define "adnek.fullname" -}}
{{- if contains .Chart.Name .Release.Name -}}
{{- .Release.Name | trunc 50 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name .Chart.Name | trunc 50 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}

{{- define "adnek.selectorLabels" -}}
app.kubernetes.io/name: {{ .Chart.Name }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{- define "adnek.labels" -}}
{{ include "adnek.selectorLabels" . }}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}

{{- define "adnek.image" -}}
{{ .Values.image.repository }}:{{ .Values.image.tag | default .Chart.AppVersion }}
{{- end -}}

{{/* Secret holding the connection URLs used by the Deployments. */}}
{{- define "adnek.secretName" -}}
{{ .Values.secrets.existingSecret | default (include "adnek.fullname" .) }}
{{- end -}}

{{/* The Deployments to render: .Values.components (mode split) or the single "all" component (mode all). */}}
{{- define "adnek.components" -}}
{{- if eq .Values.mode "all" -}}
{{- toYaml (dict "all" (merge (dict "enabled" true "roles" "all") (deepCopy .Values.all))) -}}
{{- else -}}
{{- toYaml .Values.components -}}
{{- end -}}
{{- end -}}

{{/*
Fail early on configurations that config.Validate would reject at runtime. With existingSecret the Secret is read via
lookup at install time; helm template / --dry-run cannot see it, so the NATS/Valkey checks are skipped there.
*/}}
{{- define "adnek.validate" -}}
{{- $s := .Values.secrets -}}
{{- $nats := $s.natsURL -}}
{{- $valkey := $s.valkeyURL -}}
{{- $known := not $s.existingSecret -}}
{{- if $s.existingSecret -}}
{{- $sec := lookup "v1" "Secret" .Release.Namespace $s.existingSecret -}}
{{- if $sec -}}
{{- $known = true -}}
{{- $nats = index ($sec.data | default dict) "ADNEK_NATS_URL" | default "" -}}
{{- $valkey = index ($sec.data | default dict) "ADNEK_VALKEY_URL" | default "" -}}
{{- end -}}
{{- else -}}
{{- $_ := required "secrets.postgresURL is required (or set secrets.existingSecret)" $s.postgresURL -}}
{{- $_ := required "secrets.clickhouseURL is required (or set secrets.existingSecret)" $s.clickhouseURL -}}
{{- end -}}
{{- $np := .Values.networkPolicy -}}
{{- if and .Values.serviceMonitor.enabled $np.enabled (not $np.metricsFrom) -}}
{{- fail "serviceMonitor.enabled needs networkPolicy.metricsFrom (e.g. your Prometheus namespace): the NetworkPolicy admits the metrics port only from there, or set networkPolicy.enabled=false" -}}
{{- end -}}
{{- if eq .Values.mode "all" -}}
{{- $a := .Values.all -}}
{{- $multi := or (gt (int $a.replicas) 1) $a.autoscaling.enabled -}}
{{- if and $a.embeddedNATS $multi -}}
{{- fail "all.embeddedNATS runs the queue inside the pod: use all.replicas=1 without autoscaling, or set all.embeddedNATS=false with secrets.natsURL" -}}
{{- end -}}
{{- if and $known (not $a.embeddedNATS) (not $nats) -}}
{{- fail "secrets.natsURL (ADNEK_NATS_URL) is required with all.embeddedNATS=false" -}}
{{- end -}}
{{- if and $known $multi (not $valkey) -}}
{{- fail "secrets.valkeyURL (ADNEK_VALKEY_URL) is required with more than one pod (in-memory sessions are per process)" -}}
{{- end -}}
{{- else -}}
{{- if and $known (not $nats) -}}
{{- fail "secrets.natsURL (ADNEK_NATS_URL) is required in mode split: collector and worker run in separate pods" -}}
{{- end -}}
{{- $w := .Values.components.worker -}}
{{- if and $known $w.enabled (or (gt (int $w.replicas) 1) $w.autoscaling.enabled) (not $valkey) -}}
{{- fail "secrets.valkeyURL (ADNEK_VALKEY_URL) is required with more than one worker pod (in-memory sessions are per process)" -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{- define "adnek.securityContext" -}}
allowPrivilegeEscalation: false
readOnlyRootFilesystem: true
capabilities:
  drop: [ALL]
{{- end -}}

{{- define "adnek.podSecurityContext" -}}
runAsNonRoot: true
runAsUser: 65532
runAsGroup: 65532
fsGroup: 65532
seccompProfile:
  type: RuntimeDefault
{{- end -}}
