{{- define "zeep-orbit.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "zeep-orbit.fullname" -}}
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

{{- define "zeep-orbit.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "zeep-orbit.labels" -}}
helm.sh/chart: {{ include "zeep-orbit.chart" . }}
{{ include "zeep-orbit.selectorLabels" . }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}

{{- define "zeep-orbit.selectorLabels" -}}
app.kubernetes.io/name: {{ include "zeep-orbit.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{- define "zeep-orbit.serviceAccountName" -}}
{{- if .Values.serviceAccount.create }}
{{- default (include "zeep-orbit.fullname" .) .Values.serviceAccount.name }}
{{- else }}
{{- default "default" .Values.serviceAccount.name }}
{{- end }}
{{- end }}

{{- define "zeep-orbit.image" -}}
{{- $repo := .Values.image.repository }}
{{- $tag := .Values.image.tag | default .Chart.AppVersion }}
{{- if .Values.image.digest }}
{{- printf "%s@%s" $repo .Values.image.digest }}
{{- else }}
{{- printf "%s:%s" $repo $tag }}
{{- end }}
{{- end }}

{{- define "zeep-orbit.getKubeVersion" -}}
{{- default "1.27" (printf "%s.%s" (toString .Capabilities.KubeVersion.Major) (toString .Capabilities.KubeVersion.Minor)) }}
{{- end }}

{{- define "zeep-orbit.builder.fullname" -}}
{{- printf "%s-builder" (include "zeep-orbit.fullname" .) | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "zeep-orbit.registryProxy.fullname" -}}
{{- printf "%s-registry-proxy" (include "zeep-orbit.fullname" .) | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "zeep-orbit.builder.secretName" -}}
{{- default (include "zeep-orbit.fullname" .) .Values.builder.existingSecret }}
{{- end }}

{{- define "zeep-orbit.builder.image" -}}
{{- printf "%s:%s" .Values.builder.image.repository (default .Chart.AppVersion .Values.builder.image.tag) }}
{{- end }}

{{- define "zeep-orbit.registryProxy.image" -}}
{{- printf "%s:%s" .Values.builder.registryProxy.image.repository (default .Chart.AppVersion .Values.builder.registryProxy.image.tag) }}
{{- end }}

{{/*
The builder and proxy pods use their own app.kubernetes.io/name so the Orbit
Service and Deployment selectors (name + instance) never match them.
*/}}
{{- define "zeep-orbit.builder.selectorLabels" -}}
app.kubernetes.io/name: {{ printf "%s-builder" (include "zeep-orbit.name" .) | trunc 63 | trimSuffix "-" }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/component: builder
{{- end }}

{{- define "zeep-orbit.registryProxy.selectorLabels" -}}
app.kubernetes.io/name: {{ printf "%s-registry-proxy" (include "zeep-orbit.name" .) | trunc 63 | trimSuffix "-" }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/component: registry-proxy
{{- end }}

{{/*
Validates one entry of builder.networkPolicy.dns.cidrs and prints it. A
malformed entry fails the render. A prefix wider than /24 (IPv4) or /64 (IPv6)
also fails it: these entries open port 53 (TCP and UDP) to the whole range, and
a DNS destination is a resolver, not a network. A wide range, or /0, would let
code in a build step tunnel over port 53 to any host in it, and the network
self-test (whose canary is on port 443) would still report "verified". List
each resolver on its own. Call with the entry as the context.
*/}}
{{- define "zeep-orbit.networkPolicy.dnsCidr" -}}
{{- $c := toString . -}}
{{- if not (regexMatch "^([0-9]{1,3}(\\.[0-9]{1,3}){3}|[0-9A-Fa-f:]*:[0-9A-Fa-f:.]*)/[0-9]{1,3}$" $c) -}}
{{- fail (printf "builder.networkPolicy.dns.cidrs: %q is not a CIDR (expected e.g. 172.20.0.10/32)" $c) -}}
{{- end -}}
{{- $bits := int (regexFind "[0-9]+$" $c) -}}
{{- if and (contains ":" $c) (lt $bits 64) -}}
{{- fail (printf "builder.networkPolicy.dns.cidrs: %q is too wide (IPv6 prefix must be /64 or longer): list each DNS resolver on its own, a wide range opens port 53 to everything in it" $c) -}}
{{- else if and (not (contains ":" $c)) (lt $bits 24) -}}
{{- fail (printf "builder.networkPolicy.dns.cidrs: %q is too wide (IPv4 prefix must be /24 or longer): list each DNS resolver on its own, a wide range opens port 53 to everything in it" $c) -}}
{{- end -}}
{{- $c -}}
{{- end }}

{{/*
Without Redis the replicas cannot reach each other, and Realtime would refuse
every connection: fail the render instead.
*/}}
{{- define "zeep-orbit.realtime.validate" -}}
{{- if and .Values.realtime.enabled (not .Values.realtime.redis.existingSecret) -}}
{{- if .Values.autoscaling.enabled -}}
{{- fail "realtime.enabled with autoscaling.enabled requires realtime.redis.existingSecret" -}}
{{- end -}}
{{- if gt (int .Values.replicaCount) 1 -}}
{{- fail "realtime.enabled with replicaCount > 1 requires realtime.redis.existingSecret (or set replicaCount: 1)" -}}
{{- end -}}
{{- end -}}
{{- end -}}
