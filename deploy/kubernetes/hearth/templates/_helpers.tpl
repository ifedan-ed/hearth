{{/* Names and labels shared by every object. */}}
{{- define "hearth.name" -}}{{ .Release.Name }}{{- end -}}
{{- define "hearth.labels" -}}
app.kubernetes.io/name: hearth
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end -}}
{{- define "hearth.selector" -}}
app.kubernetes.io/name: hearth
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}
{{/*
hearth.secretName: the chart's own Secret for .role. With secrets.create
the pods read <release>-secrets (a release resource) and the migration
Job its hook copy, <release>-migrate-secrets, which exists before the Job
on an install; otherwise both read secrets.existingSecret, which the
operator made before installing.
*/}}
{{- define "hearth.secretName" -}}
{{- $ := .root -}}
{{- if not $.Values.secrets.create }}{{ $.Values.secrets.existingSecret }}
{{- else if eq .role "migrate" }}{{ include "hearth.name" $ }}-migrate-secrets
{{- else }}{{ include "hearth.name" $ }}-secrets{{ end -}}
{{- end -}}

{{/*
hearth.check fails the render on settings the chart owns, so a value can
never silently lose to the chart's own (env wins over envFrom) or name a
file nothing mounts. Called once from the ConfigMap.
*/}}
{{- define "hearth.check" -}}
{{- $owned := list "PUBLIC_URL" "HEARTH_ROLE" "LISTEN" "METRICS_LISTEN" "MIGRATE_ON_START" "SYNC_LINEAGE_DIR" "SYNC_RESTORE_GUARD" "SYNC_RESTORE_GUARD_CONFIGMAP" "INTERNAL_LISTEN" "SCRATCH_DIR" "WEB_ASSETS_DIR" -}}
{{- range $where, $m := dict "config" .Values.config "web.config" .Values.web.config "jobs.config" .Values.jobs.config -}}
{{- range $k, $_ := $m -}}
{{- if has $k $owned }}{{ fail (printf "%s.%s: the chart sets %s itself" $where $k $k) }}{{ end -}}
{{- if hasSuffix "_FILE" $k }}{{ fail (printf "%s.%s: a *_FILE setting goes in secrets.files, which mounts the file" $where $k) }}{{ end -}}
{{- end -}}
{{- end -}}
{{- $paths := dict -}}
{{- range $name, $f := .Values.secrets.files -}}
{{- if not (kindIs "invalid" $f) -}}
{{- if not (hasSuffix "_FILE" $name) }}{{ fail (printf "secrets.files.%s: only *_FILE settings name files" $name) }}{{ end -}}
{{- if not $f.key }}{{ fail (printf "secrets.files.%s: key is required" $name) }}{{ end -}}
{{- if hasKey $paths $f.key }}{{ fail (printf "secrets.files.%s: key %s is already mounted for %s" $name $f.key (get $paths $f.key)) }}{{ end -}}
{{- $_ := set $paths $f.key $name -}}
{{- end -}}
{{- end -}}
{{- range $name, $e := .Values.secrets.env -}}
{{- if hasSuffix "_FILE" $name }}{{ fail (printf "secrets.env.%s: a *_FILE setting goes in secrets.files" $name) }}{{ end -}}
{{- end -}}
{{- /* All roles read the same provider registration. Refuse an incomplete
pair, a secret supplied as a value, or a mount missing from a role. */ -}}
{{- range $id, $file := dict
  "CONFERENCE_GOOGLE_CLIENT_ID" "CONFERENCE_GOOGLE_CLIENT_SECRET_FILE"
  "CONFERENCE_ZOOM_CLIENT_ID" "CONFERENCE_ZOOM_CLIENT_SECRET_FILE"
  "CONFERENCE_MICROSOFT_CLIENT_ID" "CONFERENCE_MICROSOFT_CLIENT_SECRET_FILE"
  "CONFERENCE_WEBEX_CLIENT_ID" "CONFERENCE_WEBEX_CLIENT_SECRET_FILE"
  "BIGBLUEBUTTON_URL" "BIGBLUEBUTTON_SECRET_FILE"
  "JITSI_APP_ID" "JITSI_APP_SECRET_FILE" -}}
{{- $raw := trimSuffix "_FILE" $file -}}
{{- range $where, $values := dict "config" $.Values.config "web.config" $.Values.web.config "jobs.config" $.Values.jobs.config "secrets.env" $.Values.secrets.env -}}
{{- if hasKey $values $raw }}{{ fail (printf "%s.%s: use secrets.files.%s" $where $raw $file) }}{{ end -}}
{{- if and (ne $where "config") (hasKey $values $id) }}{{ fail (printf "%s.%s: set config.%s for all roles" $where $id $id) }}{{ end -}}
{{- end -}}
{{- $mount := get $.Values.secrets.files $file -}}
{{- $enabled := not (empty (get $.Values.config $id)) -}}
{{- if ne $enabled (not (empty $mount)) }}{{ fail (printf "set config.%s and secrets.files.%s together" $id $file) }}{{ end -}}
{{- if and $enabled (not (hasPrefix "https://" $.Values.publicURL)) (hasPrefix "CONFERENCE_" $id) }}{{ fail "meeting accounts require an HTTPS publicURL" }}{{ end -}}
{{- end -}}
{{- if and .Values.secrets.files.BIGBLUEBUTTON_CA_FILE (not .Values.config.BIGBLUEBUTTON_URL) }}{{ fail "BIGBLUEBUTTON_CA_FILE requires BIGBLUEBUTTON_URL and its secret" }}{{ end -}}
{{- range $name, $file := .Values.secrets.files -}}
{{- if and (or (hasPrefix "CONFERENCE_" $name) (hasPrefix "BIGBLUEBUTTON_" $name) (hasPrefix "JITSI_" $name)) $file $file.roles -}}
{{- if not (and (has "web" $file.roles) (has "jobs" $file.roles)) }}{{ fail (printf "secrets.files.%s must be available to web and jobs" $name) }}{{ end -}}
{{- end -}}
{{- end -}}
{{- /* The mail channel is the listener and its key together, on web only
(config refuses one without the other). */ -}}
{{- $key := index .Values.secrets.files "MAIL_SERVICE_KEY_FILE" -}}
{{- if .Values.mailChannel.enabled -}}
{{- if or (kindIs "invalid" $key) (not $key) }}{{ fail "mailChannel.enabled: give secrets.files.MAIL_SERVICE_KEY_FILE (roles: [web]), the key Hearth Mail holds too" }}{{ end -}}
{{- if not (and $key.roles (eq (len $key.roles) 1) (has "web" $key.roles)) }}{{ fail "secrets.files.MAIL_SERVICE_KEY_FILE: roles [web] (only web serves the mail channel)" }}{{ end -}}
{{- else if and (not (kindIs "invalid" $key)) $key -}}
{{ fail "secrets.files.MAIL_SERVICE_KEY_FILE needs mailChannel.enabled (the listener it goes with)" }}
{{- end -}}
{{- end -}}

{{/*
hearth.forRole says whether a secrets.env or secrets.files entry applies
to the role in .role: every role unless the entry names its roles, none
when the entry is null (dropped). An empty entry ({}) is a real one,
though a template's `if` counts an empty map as false.
*/}}
{{- define "hearth.forRole" -}}
{{- if and (not (kindIs "invalid" .entry)) (or (not .entry.roles) (has .role .entry.roles)) }}yes{{ end -}}
{{- end -}}

{{/*
hearth.env: the settings of one role (.role: web, jobs, or migrate for
the migration Job, which takes web's): the shared ConfigMap, the role's
own plain settings, the secret variables and the *_FILE paths. The Job
reads no ConfigMap (see below).
*/}}
{{- define "hearth.env" -}}
{{- $ := .root -}}
{{- $role := .role -}}
{{- $as := ternary "web" $role (eq $role "migrate") -}}
{{- if ne $role "migrate" }}
envFrom:
  - configMapRef:
      name: {{ include "hearth.name" $ }}-config
{{- end }}
env:
  - name: PUBLIC_URL
    value: {{ $.Values.publicURL | quote }}
  {{- if ne $role "migrate" }}
  - name: HEARTH_ROLE
    value: {{ $role }}
  - name: LISTEN
    value: ":8080"
  - name: METRICS_LISTEN
    value: ":9090"
  # The migration Job migrates; servers never do (several replicas).
  - name: MIGRATE_ON_START
    value: "false"
  # Every temporary file goes to the pod's scratch volume (the server
  # sets TMPDIR to it and sweeps its leftovers at start).
  - name: SCRATCH_DIR
    value: /data/scratch
  {{- end }}
  {{- if and $.Values.mailChannel.enabled (ne $as "jobs") }}
  # The channel Hearth Mail calls: on the pod's own address, never all
  # interfaces (Hearth refuses those). IPv4 pod addresses.
  - name: POD_IP
    valueFrom:
      fieldRef: {fieldPath: status.podIP}
  - name: INTERNAL_LISTEN
    value: "$(POD_IP):{{ $.Values.mailChannel.port }}"
  {{- end }}
  {{- if and (eq $as "web") $.Values.webAssets.claimName }}
  # Earlier releases' web files stay served for the pages still open on
  # them (the claim below, shared by every web pod).
  - name: WEB_ASSETS_DIR
    value: /data/web-assets
  {{- end }}
  # Where the sync restore guard keeps its value (syncRestoreGuard.mode).
  - name: SYNC_RESTORE_GUARD
    value: {{ include "hearth.guardMode" $ | quote }}
  {{- if eq (include "hearth.guardMode" $) "folder" }}
  # Web reads and writes the guard's folder (the claim below); the other
  # roles never open it but config requires the setting.
  - name: SYNC_LINEAGE_DIR
    value: /run/hearth/lineage
  {{- else }}
  - name: SYNC_RESTORE_GUARD_CONFIGMAP
    value: {{ $.Values.syncRestoreGuard.objectName | quote }}
  {{- end }}
  {{- /* The pods take the shared settings from the ConfigMap and their
  role's here; the Job, a hook that runs before the ConfigMap exists on an
  install, takes both here, the role's over the shared. */}}
  {{- $plain := (index $.Values $as).config }}
  {{- if eq $role "migrate" }}
  {{- $plain = merge (deepCopy (index $.Values $as).config) (deepCopy $.Values.config) }}
  {{- end }}
  {{- range $k, $v := $plain }}
  - name: {{ $k }}
    value: {{ $v | quote }}
  {{- end }}
  {{- range $name, $e := $.Values.secrets.env }}
  {{- if include "hearth.forRole" (dict "entry" $e "role" $as) }}
  - name: {{ $name }}
    valueFrom:
      secretKeyRef:
        name: {{ $e.secret | default (include "hearth.secretName" (dict "root" $ "role" $role)) }}
        key: {{ $e.key | default $name }}
  {{- end }}
  {{- end }}
  {{- range $name, $f := $.Values.secrets.files }}
  {{- if include "hearth.forRole" (dict "entry" $f "role" $as) }}
  - name: {{ $name }}
    value: /run/hearth/secrets/{{ $f.key }}
  {{- end }}
  {{- end }}
{{- end -}}

{{- define "hearth.securityContext" -}}
securityContext:
  runAsNonRoot: true
  runAsUser: 65532
  runAsGroup: 65532
  allowPrivilegeEscalation: false
  readOnlyRootFilesystem: true
  capabilities:
    drop: [ALL]
  seccompProfile:
    type: RuntimeDefault
{{- end -}}

{{/*
hearth.volumes: one role's volumes. The secret files are one projected
volume gathered from every Secret the entries name. Everything else the
processes write is a volume of the pod's own: the scratch volume
(SCRATCH_DIR: the engines' job folders, spools), a small /tmp and the
caches of `caches`, emptyDirs; the root file system is read-only.
*/}}
{{- define "hearth.volumes" -}}
{{- $ := .root -}}
{{- $role := .role -}}
{{- $as := ternary "web" .role (eq .role "migrate") -}}
{{- $bySecret := dict -}}
{{- range $name, $f := $.Values.secrets.files -}}
{{- if include "hearth.forRole" (dict "entry" $f "role" $as) -}}
{{- $s := $f.secret | default (include "hearth.secretName" (dict "root" $ "role" $role)) -}}
{{- $_ := set $bySecret $s (append (get $bySecret $s | default list) $f.key) -}}
{{- end -}}
{{- end -}}
volumes:
  - name: secrets
    projected:
      # Readable by the pod's group (fsGroup 65532), not by others.
      defaultMode: 0440
      sources:
        {{- range $s, $keys := $bySecret }}
        - secret:
            name: {{ $s }}
            items:
              {{- range $keys }}
              - {key: {{ . }}, path: {{ . }}}
              {{- end }}
        {{- end }}
  - name: tmp
    emptyDir:
      sizeLimit: {{ (index $.Values $as).tmpSize }}
  {{- if ne .role "migrate" }}
  - name: backup-work
    emptyDir: {sizeLimit: {{ $.Values.caches.backupWork }}}
  - name: typst-packages
    emptyDir: {sizeLimit: {{ $.Values.caches.typstPackages }}}
  - name: immich-cache
    emptyDir: {sizeLimit: {{ $.Values.caches.immichCache }}}
  # A claim of the pod's own, made and deleted with it: full, a write
  # fails instead of the pod being evicted.
  - name: scratch
    ephemeral:
      volumeClaimTemplate:
        metadata:
          labels:
            {{- include "hearth.selector" $ | nindent 12 }}
            app.kubernetes.io/component: {{ .role }}
        spec:
          accessModes: [ReadWriteOnce]
          {{- with $.Values.scratch.storageClassName }}
          storageClassName: {{ . }}
          {{- end }}
          resources:
            requests:
              storage: {{ (index $.Values .role).scratchSize }}
  {{- end }}
  {{- if and (eq .role "web") $.Values.webAssets.claimName }}
  # The web app's files of this and earlier releases (WEB_ASSETS_DIR):
  # one volume all web pods share, which outlives them.
  - name: web-assets
    persistentVolumeClaim:
      claimName: {{ $.Values.webAssets.claimName }}
  {{- end }}
  {{- if and (eq .role "web") (eq (include "hearth.guardMode" $) "folder") }}
  # The sync restore guard's folder (docs/sync-api.md 6.8): one volume all
  # web pods share, outside Postgres and S3, never backed up or restored.
  - name: lineage
    persistentVolumeClaim:
      claimName: {{ required "syncLineage.claimName: a claim for the sync restore guard (ReadWriteMany across nodes)" $.Values.syncLineage.claimName }}
  {{- end }}
{{- end -}}

{{- define "hearth.mounts" -}}
volumeMounts:
  - {name: secrets, mountPath: /run/hearth/secrets, readOnly: true}
  - {name: tmp, mountPath: /tmp}
  {{- if ne .role "migrate" }}
  # The image's own folders, so the settings in values.yaml match it.
  - {name: backup-work, mountPath: /data/backup-work}
  - {name: typst-packages, mountPath: /data/typst-packages}
  - {name: immich-cache, mountPath: /data/immich-cache}
  - {name: scratch, mountPath: /data/scratch}
  {{- end }}
  {{- if and (eq .role "web") .root.Values.webAssets.claimName }}
  - {name: web-assets, mountPath: /data/web-assets}
  {{- end }}
  {{- if and (eq .role "web") (eq (include "hearth.guardMode" .root) "folder") }}
  - {name: lineage, mountPath: /run/hearth/lineage}
  {{- end }}
{{- end -}}

{{/*
The sync restore guard's place (syncRestoreGuard.mode): folder or
kubernetes, nothing else.
*/}}
{{- define "hearth.guardMode" -}}
{{- $m := .Values.syncRestoreGuard.mode -}}
{{- if not (has $m (list "folder" "kubernetes")) -}}
{{- fail (printf "syncRestoreGuard.mode must be folder or kubernetes, not %q" $m) -}}
{{- end -}}
{{- $m -}}
{{- end -}}

{{/*
The web pods' service account (called with the root): with the guard in
a ConfigMap, the chart's own (templates/restore-guard-rbac.yaml) with its
token mounted; otherwise no token at all. Only web runs the guard.
*/}}
{{- define "hearth.serviceAccount" -}}
{{- if eq (include "hearth.guardMode" .) "kubernetes" -}}
serviceAccountName: {{ include "hearth.name" . }}
automountServiceAccountToken: true
{{- else -}}
automountServiceAccountToken: false
{{- end -}}
{{- end -}}

{{/*
hearth.shutdownSeconds: the SHUTDOWN_SECONDS a role's process runs with:
its role's config, else the shared config, else the server's default
(stopping.shutdownSecondsDefault, config.go's). The role's wins as it
does in the pod (env over the ConfigMap).
*/}}
{{- define "hearth.shutdownSeconds" -}}
{{- $v := .root.Values -}}
{{- index (index $v .role).config "SHUTDOWN_SECONDS" | default $v.config.SHUTDOWN_SECONDS | default $v.stopping.shutdownSecondsDefault | int -}}
{{- end -}}

{{/*
hearth.grace: terminationGracePeriodSeconds for a role, so the kubelet
never kills a pod still in its own orderly stop: web's preStop sleep,
then after SIGTERM the role's SHUTDOWN_SECONDS for requests in flight,
the waits after it (stopping.afterGraceSeconds, internal/stopping's,
which CI checks), and stopping.exitMargin to close and exit.
*/}}
{{- define "hearth.grace" -}}
{{- $st := .root.Values.stopping -}}
{{- $shutdown := include "hearth.shutdownSeconds" . | int -}}
{{- $after := index $st.afterGraceSeconds .role | int -}}
{{- $pre := ternary .root.Values.preStopSleep 0 (eq .role "web") -}}
{{- add $pre $shutdown $after $st.exitMargin -}}
{{- end -}}
