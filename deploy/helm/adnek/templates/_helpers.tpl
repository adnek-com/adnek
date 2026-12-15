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

{{/* repository:tag, or with image.digest repository:tag@digest (repository@digest when tag is empty). */}}
{{- define "adnek.image" -}}
{{- $i := .Values.image -}}
{{- if $i.digest -}}
{{ $i.repository }}{{ with $i.tag }}:{{ . }}{{ end }}@{{ $i.digest }}
{{- else -}}
{{ $i.repository }}:{{ $i.tag | default .Chart.AppVersion }}
{{- end -}}
{{- end -}}

{{/* Secret holding the connection URLs used by the Deployments. */}}
{{- define "adnek.secretName" -}}
{{ .Values.secrets.existingSecret | default (include "adnek.fullname" .) }}
{{- end -}}

{{/* "true" when templates/secret.yaml renders Secrets from the values, "" otherwise. */}}
{{- define "adnek.createSecret" -}}
{{- if and .Values.secrets.create (not .Values.secrets.existingSecret) }}true{{ end -}}
{{- end -}}

{{/*
env entries for secrets.<connection>URLFrom ({name, key} of another Secret, e.g. CloudNativePG's <cluster>-app / uri).
They override the same key of the combined Secret (env wins over envFrom). Argument: a list of env names to emit.
*/}}
{{- define "adnek.urlRefs" -}}
{{- $s := .root.Values.secrets -}}
{{- $refs := dict "ADNEK_POSTGRES_URL" $s.postgresURLFrom "ADNEK_CLICKHOUSE_URL" $s.clickhouseURLFrom "ADNEK_CLICKHOUSE_READ_URL" $s.clickhouseReadURLFrom "ADNEK_NATS_URL" $s.natsURLFrom "ADNEK_VALKEY_URL" $s.valkeyURLFrom -}}
{{- range $env := .keys }}
{{- with index $refs $env }}
- name: {{ $env }}
  valueFrom:
    secretKeyRef:
      name: {{ .name }}
      key: {{ .key }}
{{- end }}
{{- end }}
{{- end -}}

{{/*
Pod affinity: the component's affinity (else the global one), plus the podAntiAffinity preset (soft/hard, per component
or global) against pods of the same release and component on one node, unless the affinity has its own podAntiAffinity.
Argument: dict root, name, c.
*/}}
{{- define "adnek.affinity" -}}
{{- $v := .root.Values -}}
{{- $aff := deepCopy (.c.affinity | default $v.affinity | default dict) -}}
{{- $preset := ternary .c.podAntiAffinity $v.podAntiAffinity (hasKey .c "podAntiAffinity") -}}
{{- if and $preset (not (hasKey $aff "podAntiAffinity")) -}}
{{- $term := dict "topologyKey" "kubernetes.io/hostname" "labelSelector" (dict "matchLabels" (dict "app.kubernetes.io/instance" .root.Release.Name "app.kubernetes.io/component" .name)) -}}
{{- if eq $preset "hard" -}}
{{- $_ := set $aff "podAntiAffinity" (dict "requiredDuringSchedulingIgnoredDuringExecution" (list $term)) -}}
{{- else -}}
{{- $_ := set $aff "podAntiAffinity" (dict "preferredDuringSchedulingIgnoredDuringExecution" (list (dict "weight" 100 "podAffinityTerm" $term))) -}}
{{- end -}}
{{- end -}}
{{- with $aff }}{{ toYaml . }}{{ end -}}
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
{{- $nats := or $s.natsURL $s.natsURLFrom -}}
{{- $valkey := or $s.valkeyURL $s.valkeyURLFrom -}}
{{- $known := not $s.existingSecret -}}
{{- if not (or $s.create $s.existingSecret) -}}
{{- fail "secrets.create=false needs secrets.existingSecret, a Secret with the keys ADNEK_POSTGRES_URL, ADNEK_CLICKHOUSE_URL, ADNEK_SECRET_KEY, ADNEK_NATS_URL (mode split, or mode all without embeddedNATS), ADNEK_VALKEY_URL (more than one worker pod) and optionally ADNEK_CLICKHOUSE_READ_URL, ADNEK_SECRET_KEY_PREVIOUS, ADNEK_PSEUDONYM_KEY, ADNEK_SMTP_PASSWORD, ADNEK_ADMIN_PASSWORD, ADNEK_RECORDINGS_S3_ACCESS_KEY, ADNEK_RECORDINGS_S3_SECRET_KEY (connection URLs may come from secrets.*URLFrom instead)" -}}
{{- end -}}
{{- if $s.existingSecret -}}
{{- $sec := lookup "v1" "Secret" .Release.Namespace $s.existingSecret -}}
{{- if $sec -}}
{{- $known = true -}}
{{- $nats = or $s.natsURLFrom (index ($sec.data | default dict) "ADNEK_NATS_URL") -}}
{{- $valkey = or $s.valkeyURLFrom (index ($sec.data | default dict) "ADNEK_VALKEY_URL") -}}
{{- end -}}
{{- else -}}
{{- if not (or $s.postgresURL $s.postgresURLFrom) -}}
{{- fail "secrets.postgresURL is required (or secrets.postgresURLFrom, or secrets.existingSecret)" -}}
{{- end -}}
{{- if not (or $s.clickhouseURL $s.clickhouseURLFrom) -}}
{{- fail "secrets.clickhouseURL is required (or secrets.clickhouseURLFrom, or secrets.existingSecret)" -}}
{{- end -}}
{{- if not (or $s.secretKey $s.allowMissingSecretKey) -}}
{{- fail "secrets.secretKey (ADNEK_SECRET_KEY) is required: generate it with `openssl rand -base64 32` and back it up. Without it the collector drops every user ID, SSO, notification channels (Slack, Teams, webhooks), authenticator apps and passkeys are off, and visit links break on restart. To accept that, set secrets.allowMissingSecretKey=true" -}}
{{- end -}}
{{- end -}}
{{- if not .Values.allowExampleHosts -}}
{{- if contains "example.com" (toString .Values.config.ADNEK_BASE_URL) -}}
{{- fail "config.ADNEK_BASE_URL still points at example.com: set your adnek address (tracking snippets, OAuth issuer and passkey RP ID derive from it), or allowExampleHosts=true for tests" -}}
{{- end -}}
{{- if and .Values.ingress.enabled (contains "example.com" .Values.ingress.host) -}}
{{- fail "ingress.host still points at example.com: set your adnek host, or allowExampleHosts=true for tests" -}}
{{- end -}}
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

{{/* Pod spec lines shared by the Deployments and the migration Job: serviceAccountName (the token stays unmounted) and
the init containers in .list; one without a securityContext gets the chart's restricted one, and one with a partial
securityContext gets the missing keys from it. Argument: dict root, list. */}}
{{- define "adnek.podExtras" -}}
{{- with .root.Values.serviceAccount.name }}
serviceAccountName: {{ . }}
{{- end }}
{{- if .list }}
initContainers:
{{- $sc := include "adnek.securityContext" .root | fromYaml }}
{{- range .list }}
  - {{ merge (deepCopy .) (dict "securityContext" $sc) | toYaml | nindent 4 | trim }}
{{- end }}
{{- end }}
{{- end -}}

{{/* Roles of a component as a dict of booleans (collector, worker, api, mcp, web); "all" sets every one. Argument: roles. */}}
{{- define "adnek.roles" -}}
{{- $roles := splitList "," . -}}
{{- range list "collector" "worker" "api" "mcp" "web" }}
{{ . }}: {{ or (has "all" $roles) (has . $roles) }}
{{- end }}
{{- end -}}

{{/* true when the component's pods download GeoIP in the background (worker role). Argument: dict root, c. */}}
{{- define "adnek.geoipDownload" -}}
{{- if and .root.Values.geoip.download.enabled (include "adnek.roles" .c.roles | fromYaml).worker }}true{{ end -}}
{{- end -}}

{{/*
NetworkPolicy egress rules (networkPolicy.egress): DNS, the datastores in peers (postgres, clickhouse, nats, valkey),
public addresses on internetPorts, then networkPolicy.egress.extra. Argument: dict root, peers, internetPorts.
*/}}
{{- define "adnek.egressRules" -}}
{{- $e := .root.Values.networkPolicy.egress -}}
{{- if $e.dns.enabled }}
- ports: [{ port: 53, protocol: UDP }, { port: 53, protocol: TCP }]
  {{- with $e.dns.to }}
  to:
    {{- toYaml . | nindent 4 }}
  {{- end }}
{{- end }}
{{- range $peer := .peers }}
{{- $p := index $e $peer }}
# {{ $peer }}
- ports:
    {{- range $p.ports }}
    - { port: {{ . }}, protocol: TCP }
    {{- end }}
  {{- with $p.to }}
  to:
    {{- toYaml . | nindent 4 }}
  {{- end }}
{{- end }}
{{- with .internetPorts }}
# public internet: everything but private (RFC 1918, ULA), link-local and CGNAT ranges
- ports:
    {{- range . }}
    - { port: {{ . }}, protocol: TCP }
    {{- end }}
  to:
    - ipBlock: { cidr: 0.0.0.0/0, except: [10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16, 169.254.0.0/16, 100.64.0.0/10] }
    - ipBlock: { cidr: "::/0", except: ["fc00::/7", "fe80::/10"] }
{{- end }}
{{- with $e.extra }}
{{ toYaml . }}
{{- end }}
{{- end -}}

{{/* Annotations that order a migration resource (Job, its NetworkPolicy) by migrations.hook. Argument: dict root, kind (job|policy). */}}
{{- define "adnek.migrateHookAnnotations" -}}
{{- $hook := .root.Values.migrations.hook | default "helm" -}}
{{- if eq $hook "helm" }}
helm.sh/hook: pre-install,pre-upgrade
helm.sh/hook-weight: {{ ternary "0" "-5" (eq .kind "job") | quote }}
helm.sh/hook-delete-policy: before-hook-creation,hook-succeeded
{{- else if eq $hook "argocd" }}
{{- if eq .kind "job" }}
argocd.argoproj.io/hook: Sync
argocd.argoproj.io/hook-delete-policy: BeforeHookCreation,HookSucceeded
{{- end }}
argocd.argoproj.io/sync-wave: {{ ternary "-1" "-2" (eq .kind "job") | quote }}
{{- end }}
{{- end -}}
