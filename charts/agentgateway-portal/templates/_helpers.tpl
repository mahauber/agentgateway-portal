{{- define "agp.fullname" -}}
{{- if contains .Chart.Name .Release.Name -}}
{{- .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name .Chart.Name | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end }}

{{- define "agp.selectorLabels" -}}
app.kubernetes.io/name: {{ .Chart.Name }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{- define "agp.labels" -}}
{{ include "agp.selectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/component: portal
app.kubernetes.io/part-of: agentgateway-portal
app.kubernetes.io/managed-by: {{ .Release.Service }}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version }}
{{- end }}

{{- define "agp.serviceAccountName" -}}
{{- if .Values.serviceAccount.create -}}
{{- default (include "agp.fullname" .) .Values.serviceAccount.name -}}
{{- else -}}
{{- required "serviceAccount.name is required when serviceAccount.create is false" .Values.serviceAccount.name -}}
{{- end -}}
{{- end }}

{{- define "agp.keysNamespace" -}}
{{- default .Release.Namespace .Values.keys.namespace -}}
{{- end }}

{{- define "agp.image" -}}
{{- $tag := default .Chart.AppVersion .Values.image.tag -}}
{{- if .Values.image.digest -}}
{{- printf "%s:%s@%s" .Values.image.repository $tag .Values.image.digest -}}
{{- else -}}
{{- printf "%s:%s" .Values.image.repository $tag -}}
{{- end -}}
{{- end }}

{{- define "agp.peers" -}}
{{- range . }}
- {{ toYaml . | nindent 2 | trim }}
{{- end }}
{{- end }}

{{- define "agp.gatewaysJSON" -}}
{{- $out := list }}
{{- range .Values.gateways }}
{{- $g := dict "name" .name "displayName" (default .name .displayName) "keysNamespace" .keysNamespace "gatewayNamespace" .gatewayNamespace "gatewayName" .gatewayName }}
{{- with .policyName }}{{ $_ := set $g "policyName" . }}{{ end }}
{{- with .listener }}{{ $_ := set $g "listener" . }}{{ end }}
{{- with .modelNamespace }}{{ $_ := set $g "modelNamespace" . }}{{ end }}
{{- with .baseURL }}{{ $_ := set $g "baseURL" . }}{{ end }}
{{- with .kubeconfigSecret }}{{ $_ := set $g "kubeconfig" (printf "/etc/agentgateway-portal/gateways/%s/%s" $g.name (default "kubeconfig" .key)) }}{{ end }}
{{- $out = append $out $g }}
{{- end }}
{{- toPrettyJson $out }}
{{- end }}

{{- define "agp.alertChannelsJSON" -}}
{{- $out := list }}
{{- range .Values.alerts.channels }}
{{- $name := .name }}
{{- if eq .type "email" }}
{{- $c := dict "name" $name "type" .type "host" .host "port" (int .port) "from" .from "to" .to "tls" (default "starttls" .tls) }}
{{- with .username }}{{ $_ := set $c "usernameFile" (printf "/etc/agentgateway-portal/alerts/%s/username/username" $name) }}{{ end }}
{{- with .password }}{{ $_ := set $c "passwordFile" (printf "/etc/agentgateway-portal/alerts/%s/password/password" $name) }}{{ end }}
{{- $out = append $out $c }}
{{- else }}
{{- $c := dict "name" $name "type" .type "urlFile" (printf "/etc/agentgateway-portal/alerts/%s/url/url" $name) }}
{{- if .signingKey }}{{ $_ := set $c "signingKeyFile" (printf "/etc/agentgateway-portal/alerts/%s/signing-key/signing-key" $name) }}{{ end }}
{{- $out = append $out $c }}
{{- end }}
{{- end }}
{{- toPrettyJson $out }}
{{- end }}

{{- define "agp.localKeysNamespaces" -}}
{{- $default := include "agp.keysNamespace" . }}
{{- $seen := dict $default true }}
{{- $out := list }}
{{- range .Values.gateways }}
{{- if and (not .kubeconfigSecret) (not (hasKey $seen .keysNamespace)) }}
{{- $_ := set $seen .keysNamespace true }}
{{- $out = append $out .keysNamespace }}
{{- end }}
{{- end }}
{{- toJson $out }}
{{- end }}

{{- define "agp.budgetModes" -}}
{{- if .Values.keys.budgetModes -}}
{{- join "," .Values.keys.budgetModes -}}
{{- else if .Values.gatewayPolicy.enabled -}}
hard,soft,throttle
{{- else -}}
hard
{{- end -}}
{{- end }}

{{- define "agp.durationSeconds" -}}
{{- $units := dict "ns" 0.000000001 "us" 0.000001 "µs" 0.000001 "ms" 0.001 "s" 1.0 "m" 60.0 "h" 3600.0 -}}
{{- $total := 0.0 -}}
{{- range regexFindAll "[0-9]+(\\.[0-9]+)?(ns|us|µs|ms|s|m|h)" . -1 -}}
{{- $n := regexFind "^[0-9]+(\\.[0-9]+)?" . -}}
{{- $total = addf $total (mulf (float64 $n) (get $units (trimPrefix $n .))) -}}
{{- end -}}
{{- $total -}}
{{- end }}

{{- define "agp.rotationIntervalDays" -}}
{{- $lifetime := float64 (include "agp.durationSeconds" .Values.keys.maxLifetime) -}}
{{- range .Values.keys.rotationIntervalDays -}}
{{- if gt (mulf (float64 .) 86400.0) $lifetime -}}
{{- fail (printf "keys.rotationIntervalDays: %v days exceed keys.maxLifetime %s; a key cannot live long enough to fall due" . $.Values.keys.maxLifetime) -}}
{{- end -}}
{{- end -}}
{{- join "," .Values.keys.rotationIntervalDays -}}
{{- end }}

{{- define "agp.budgetGateway" -}}
{{- $b := .budgets }}
{{- $root := .root }}
{{- $ns := default .keysNamespace $b.namespace }}
{{- $policies := list }}
{{- range $b.policies }}{{ $policies = append $policies (dict "namespace" .namespace "name" .name) }}{{ end }}
{{- $entries := dict }}
{{- range $name, $e := $b.entries }}{{ $_ := set $entries $name (dict "journal" (default "" $e.journal) "label" (default "" $e.label)) }}{{ end }}
{{- $org := $root.Values.gatewayPolicy.rateLimit.organisationBudget }}
{{- if and (eq .gateway "default") $root.Values.gatewayPolicy.enabled $org.enabled }}
{{- $policies = append $policies (dict "namespace" .keysNamespace "name" $root.Values.gateway.policyName) }}
{{- if not (hasKey $entries $org.descriptor) }}{{ $_ := set $entries $org.descriptor (dict "journal" "organisation" "label" "Organisation") }}{{ end }}
{{- end }}
{{- if not $policies }}
{{- fail (printf "budgets of gateway %s: policies must name at least one AgentgatewayPolicy" .gateway) }}
{{- end }}
{{- $defaults := list }}
{{- range $b.defaults }}
{{- $exact := mulf (float64 .amount) (float64 $root.Values.keys.unitsPerCurrencyUnit) }}
{{- $units := round $exact 0 | int64 }}
{{- if gt (maxf (subf $exact (float64 $units)) (subf (float64 $units) $exact)) 0.000001 }}
{{- fail (printf "budgets.defaults: the amount %v is not a whole number of budget units at keys.unitsPerCurrencyUnit %v" .amount $root.Values.keys.unitsPerCurrencyUnit) }}
{{- end }}
{{- if gt $units 4294967295 }}
{{- fail (printf "budgets.defaults: the amount %v is more than the largest counter, 4294967295 units at keys.unitsPerCurrencyUnit" .amount) }}
{{- end }}
{{- $defaults = append $defaults (dict "descriptor" .descriptor "values" (default list .values) "units" (printf "%d" $units)) }}
{{- end }}
{{- $rl := dict "namespace" (default .keysNamespace $b.rateLimit.namespace) "configMap" (printf "budget-ratelimit-%s" .gateway) }}
{{- with $b.rateLimit.address }}{{ $_ := set $rl "address" . }}{{ end }}
{{- $managed := true }}
{{- if hasKey $b "portalManaged" }}{{ $managed = $b.portalManaged }}{{ end }}
{{- $alerts := dict }}
{{- range $name, $a := $b.alerts }}
{{- $one := dict }}
{{- with $a.channel }}{{ $_ := set $one "channel" . }}{{ end }}
{{- if hasKey $a "thresholds" }}{{ $_ := set $one "thresholds" (default list $a.thresholds) }}{{ end }}
{{- $_ := set $alerts $name $one }}
{{- end }}
{{- toJson (dict "gateway" .gateway "namespace" $ns "portalManaged" $managed "policies" $policies "entries" $entries "rateLimit" $rl "defaults" $defaults "alerts" $alerts) }}
{{- end }}

{{- define "agp.budgetGateways" -}}
{{- $out := list }}
{{- if .Values.budgets.enabled }}
{{- $out = append $out (include "agp.budgetGateway" (dict "budgets" .Values.budgets "gateway" "default" "keysNamespace" (include "agp.keysNamespace" .) "root" .) | fromJson) }}
{{- end }}
{{- range .Values.gateways }}
{{- if and .budgets .budgets.enabled }}
{{- if .kubeconfigSecret }}
{{- fail (printf "gateways %s: budgets are controlled in the portal's own cluster only" .name) }}
{{- end }}
{{- $out = append $out (include "agp.budgetGateway" (dict "budgets" .budgets "gateway" .name "keysNamespace" .keysNamespace "root" $) | fromJson) }}
{{- end }}
{{- end }}
{{- toJson $out }}
{{- end }}

{{- define "agp.budgetsJSON" -}}
{{- $out := list }}
{{- range include "agp.budgetGateways" . | fromJsonArray }}
{{- $out = append $out (omit . "defaults") }}
{{- end }}
{{- toPrettyJson $out }}
{{- end }}
