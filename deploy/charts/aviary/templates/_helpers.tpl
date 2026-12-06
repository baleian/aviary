{{/* The labels of a component of Aviary: (list $ "supervisor"). */}}
{{- define "aviary.labels" -}}
app.kubernetes.io/name: aviary
app.kubernetes.io/component: {{ index . 1 }}
{{- end }}

{{/* The labels of the sandboxes' worker pool, as JSON. The sandboxes'
templates select their workers by them. */}}
{{- define "aviary.pool" -}}
{{ dict "aviary.io/pool" .Release.Namespace | toJson }}
{{- end }}

{{/* The harnesses as the Supervisors take them, as JSON: each with its
image, and its resources or else the sandboxes'. */}}
{{- define "aviary.harnesses" -}}
{{- $harnesses := dict -}}
{{- range $name, $harness := .Values.harnesses -}}
{{- if not (regexMatch "@sha256:[0-9a-f]{64}$" (toString $harness.image)) -}}
{{- fail (printf "harnesses.%s.image: %q does not name a digest, as registry.example.com/harness@sha256:... does" $name (toString $harness.image)) -}}
{{- end -}}
{{- $resources := mergeOverwrite (deepCopy $.Values.sandbox.resources) ($harness.resources | default dict) -}}
{{- $limits := $resources.limits | default dict -}}
{{- if not (and $limits.cpu $limits.memory) -}}
{{- fail (printf "harnesses.%s.resources.limits or sandbox.resources.limits must have both cpu and memory" $name) -}}
{{- end -}}
{{- $_ := set $harnesses $name (dict "image" $harness.image "resources" $resources) -}}
{{- end -}}
{{- if and $harnesses (not (regexMatch "@sha256:[0-9a-f]{64}$" (toString .Values.runner.image))) -}}
{{- fail (printf "runner.image: %q does not name a digest, as registry.example.com/aviary-runner@sha256:... does, which the harnesses need" (toString .Values.runner.image)) -}}
{{- end -}}
{{- toJson $harnesses -}}
{{- end }}

{{/* Whether the chart installs its PostgreSQL: unless database.external
names one. */}}
{{- define "aviary.postgres" -}}
{{- with .Values.database.external -}}
{{- if not (or .secret .substrateOwner .substrateReadWrite .aviary) }}true{{ end -}}
{{- end -}}
{{- end }}

{{/* The Secret with the connection strings of the database, in the release
namespace and in ate-system. */}}
{{- define "aviary.databaseSecret" -}}
{{- .Values.database.external.secret | default "aviary-database" -}}
{{- end }}

{{/* The host of the chart's PostgreSQL. */}}
{{- define "aviary.postgresHost" -}}
{{- printf "aviary-postgres.%s.svc:5432" .Release.Namespace -}}
{{- end }}

{{/* The fixed passwords of the chart's PostgreSQL, which its network
policy guards. */}}
{{- define "aviary.postgresPasswords" -}}
admin: postgres
substrateOwner: substrate-owner
substrateReadWrite: substrate-readwrite
aviary: aviary
{{- end }}

{{/* The connection strings of the database: those of database.external,
or those of the chart's PostgreSQL. */}}
{{- define "aviary.connections" -}}
{{- if include "aviary.postgres" . -}}
{{- $passwords := include "aviary.postgresPasswords" . | fromYaml -}}
{{- $at := printf "@%s/aviary?sslmode=disable" (include "aviary.postgresHost" .) -}}
substrateOwner: {{ printf "postgresql://substrate_owner_user:%s%s" $passwords.substrateOwner $at | quote }}
substrateReadWrite: {{ printf "postgresql://substrate_readwrite_user:%s%s" $passwords.substrateReadWrite $at | quote }}
aviary: {{ printf "postgresql://aviary:%s%s" $passwords.aviary $at | quote }}
{{- else -}}
{{- with .Values.database.external -}}
substrateOwner: {{ required "database.external.substrateOwner is required without database.external.secret" .substrateOwner | quote }}
substrateReadWrite: {{ required "database.external.substrateReadWrite is required without database.external.secret" .substrateReadWrite | quote }}
aviary: {{ required "database.external.aviary is required without database.external.secret" .aviary | quote }}
{{- end -}}
{{- end -}}
{{- end }}

{{/* The Secret in the release namespace with the URL of the event log. */}}
{{- define "aviary.eventsSecret" -}}
{{- .Values.events.external.secret | default "aviary-events" -}}
{{- end }}

{{/* The fixed password of the chart's Valkey, which its network policy
guards. */}}
{{- define "aviary.valkeyPassword" -}}
aviary-valkey
{{- end }}

{{/* The environment that gives a container the database's URL. */}}
{{- define "aviary.databaseEnv" -}}
- name: AVIARY_DATABASE_URL
  valueFrom:
    secretKeyRef:
      name: {{ include "aviary.databaseSecret" . }}
      key: aviary
{{- end }}

{{/* The container that migrates the database's schema before a pod's
Supervisor starts. It waits for the database, which may start with the
Supervisors. The Supervisors of two releases can share a schema, so the
previous release's keep running meanwhile. */}}
{{- define "aviary.migrate" -}}
- name: migrate
  image: {{ .Values.supervisor.image }}
  args: ["migrate"]
  env:
    {{- include "aviary.databaseEnv" . | nindent 4 }}
  resources:
    {{- toYaml .Values.supervisor.resources | nindent 4 }}
  securityContext:
    {{- include "aviary.containerSecurity" . | nindent 4 }}
{{- end }}

{{- define "aviary.podSecurity" -}}
runAsNonRoot: true
seccompProfile:
  type: RuntimeDefault
{{- end }}

{{- define "aviary.containerSecurity" -}}
allowPrivilegeEscalation: false
readOnlyRootFilesystem: true
capabilities:
  drop: [ALL]
{{- end }}

{{/* The Secret in the release namespace with the access key of the
conversations' object storage, if any. */}}
{{- define "aviary.conversationsSecret" -}}
{{- $own := .Values.objectStorage.conversations -}}
{{- if not $own.location -}}
{{- include "substrate.objectStorageSecret" . -}}
{{- else if $own.secret -}}
{{- $own.secret -}}
{{- else if $own.accessKeyId -}}
aviary-conversations
{{- end -}}
{{- end }}

{{/* The Supervisors' environment for the object storage that keeps the
sessions' conversations: objectStorage.conversations, or the snapshots'
storage under aviary/. */}}
{{- define "aviary.conversationsEnv" -}}
{{- $own := .Values.objectStorage.conversations }}
{{- if $own.location }}
- name: AVIARY_OBJECTS_LOCATION
  value: {{ $own.location | quote }}
- name: AWS_REGION
  value: {{ $own.region | quote }}
{{- with $own.endpoint }}
- name: AWS_ENDPOINT_URL
  value: {{ . | quote }}
{{- end }}
- name: AWS_S3_USE_PATH_STYLE
  value: {{ $own.pathStyle | quote }}
{{- with include "aviary.conversationsSecret" . }}
- name: AWS_ACCESS_KEY_ID
  valueFrom:
    secretKeyRef:
      name: {{ . }}
      key: accessKeyId
- name: AWS_SECRET_ACCESS_KEY
  valueFrom:
    secretKeyRef:
      name: {{ . }}
      key: secretAccessKey
{{- end }}
{{- else }}
- name: AVIARY_OBJECTS_LOCATION
  value: {{ printf "%s/aviary/" (include "substrate.location" . | trimSuffix "/") | quote }}
{{- include "substrate.objectStorageEnv" . }}
{{- end }}
{{- end }}
