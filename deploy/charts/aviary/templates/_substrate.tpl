{{/*
The templates that templates/substrate/upstream.yaml includes in Agent
Substrate's manifests, where deploy/substrate/kustomization.yaml leaves
AVIARY_VALUE_<name> or AVIARY_INCLUDE_<name>.
*/}}

{{/* A release image by its name: (list $ "atelet"). */}}
{{- define "substrate.image" -}}
{{- $root := index . 0 -}}
{{- $name := index . 1 -}}
{{- $images := $root.Values.substrate.images -}}
{{- $digest := required (printf "substrate.images.digests.%s is required" $name) (index $images.digests $name) -}}
{{- printf "%s/%s:%s@%s" $images.registry $name $images.tag $digest -}}
{{- end }}

{{/* The host of the Supervisors, which are the credential provider aviary.io. */}}
{{- define "substrate.supervisor" -}}
{{- printf "aviary-supervisor.%s.svc" .Release.Namespace -}}
{{- end }}

{{- define "substrate.credentialProviderPort" -}}
50051
{{- end }}

{{- define "substrate.credentialProviderAddress" -}}
{{- printf "%s:%s" (include "substrate.supervisor" .) (include "substrate.credentialProviderPort" .) -}}
{{- end }}

{{- define "substrate.credentialProviderServerName" -}}
{{- include "substrate.supervisor" . -}}
{{- end }}

{{/* The callers that own every atespace: kubectl ate in ate-system, and the Supervisors. */}}
{{- define "substrate.bootstrapOwners" -}}
{{- printf "system:serviceaccount:ate-system:ate-client,system:serviceaccount:%s:aviary-supervisor" .Release.Namespace -}}
{{- end }}

{{/* The callers that the router lets in: kubectl ate, and the Supervisors. */}}
{{- define "substrate.ingressAllowedSpiffeIds" -}}
{{- printf "spiffe://cluster.local/ns/ate-system/sa/atenet-client,spiffe://cluster.local/ns/%s/sa/aviary-supervisor" .Release.Namespace -}}
{{- end }}

{{/* Restart the API server and atelet when what they read at start changes. */}}
{{- define "substrate.configChecksum" -}}
{{- print (include (print .Template.BasePath "/substrate/config.yaml") .) (include (print .Template.BasePath "/substrate/object-storage.yaml") .) | sha256sum -}}
{{- end }}

{{- define "substrate.objectStorageChecksum" -}}
{{- include (print .Template.BasePath "/substrate/object-storage.yaml") . | sha256sum -}}
{{- end }}

{{- define "substrate.databaseEnv" -}}
- name: ATE_API_POSTGRES_OWNER_CONNECTION_STRING
  valueFrom:
    secretKeyRef:
      name: {{ include "aviary.databaseSecret" . }}
      key: substrateOwner
- name: ATE_API_POSTGRES_READ_WRITE_CONNECTION_STRING
  valueFrom:
    secretKeyRef:
      name: {{ include "aviary.databaseSecret" . }}
      key: substrateReadWrite
{{- end }}

{{/* The object storage's location: objectStorage.location, or the chart's store. */}}
{{- define "substrate.location" -}}
{{- .Values.objectStorage.location | default "s3://aviary/" -}}
{{- end }}

{{/* The location of the gVisor releases, in place of gs://gvisor. */}}
{{- define "substrate.gvisor" -}}
{{- $location := .Values.substrate.gvisor.location | trimSuffix "/" -}}
{{- if not (regexMatch "^(gs|s3)://[^/]+" $location) -}}
{{- fail "substrate.gvisor.location must be a gs:// or s3:// location, such as s3://bucket/gvisor" -}}
{{- end -}}
{{- $location -}}
{{- end }}

{{/* The Secret in ate-system with the object storage's access key, if any. */}}
{{- define "substrate.objectStorageSecret" -}}
{{- if not .Values.objectStorage.location -}}
aviary-store
{{- else if .Values.objectStorage.secret -}}
{{- .Values.objectStorage.secret -}}
{{- else if .Values.objectStorage.accessKeyId -}}
substrate-object-storage
{{- end -}}
{{- end }}

{{- define "substrate.objectStorageEnv" -}}
{{- $endpoint := .Values.objectStorage.endpoint }}
{{- $pathStyle := .Values.objectStorage.pathStyle }}
{{- if not .Values.objectStorage.location }}
{{- $endpoint = printf "http://aviary-store.%s.svc:7070" .Release.Namespace }}
{{- $pathStyle = true }}
{{- end }}
- name: AWS_REGION
  value: {{ .Values.objectStorage.region | quote }}
{{- with $endpoint }}
- name: AWS_ENDPOINT_URL
  value: {{ . | quote }}
{{- end }}
- name: AWS_S3_USE_PATH_STYLE
  value: {{ $pathStyle | quote }}
{{- with include "substrate.objectStorageSecret" . }}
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
{{- end }}

{{- define "substrate.serviceAccountAnnotations" -}}
{{- with .Values.substrate.serviceAccountAnnotations }}
{{- toYaml . }}
{{- end }}
{{- end }}

{{- define "substrate.ateletArgs" -}}
- --snapshot-upload-delay={{ .Values.substrate.snapshots.uploadDelay }}
- --snapshot-detach-delay={{ .Values.substrate.snapshots.detachDelay }}
{{- if include "substrate.imageCredentialProvider" . }}
- --image-credential-provider-config=/run/image-credential-provider/config.yaml
- --image-credential-provider-bin-dir=/run/image-credential-provider/bin
{{- end }}
{{- with .Values.substrate.atelet.localhostRegistry }}
- --localhost-registry-replacement={{ . }}
{{- end }}
{{- end }}

{{- define "substrate.imageCredentialProvider" -}}
{{- with .Values.substrate.atelet.imageCredentialProvider -}}
{{- if and .binDir .config }}true{{ end -}}
{{- end -}}
{{- end }}

{{- define "substrate.ateletCredentialProviderMounts" -}}
{{- if include "substrate.imageCredentialProvider" . }}
- name: image-credential-provider-bin
  mountPath: /run/image-credential-provider/bin
  readOnly: true
- name: image-credential-provider-config
  mountPath: /run/image-credential-provider/config.yaml
  readOnly: true
{{- end }}
{{- end }}

{{- define "substrate.ateletCredentialProviderVolumes" -}}
{{- if include "substrate.imageCredentialProvider" . }}
- name: image-credential-provider-bin
  hostPath:
    path: {{ .Values.substrate.atelet.imageCredentialProvider.binDir }}
    type: Directory
- name: image-credential-provider-config
  hostPath:
    path: {{ .Values.substrate.atelet.imageCredentialProvider.config }}
    type: File
{{- end }}
{{- end }}
