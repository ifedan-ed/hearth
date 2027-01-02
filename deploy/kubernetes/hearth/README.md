# Hearth's Helm chart
Hearth on Kubernetes as two Deployments of the one image, as the Compose
install runs it:

- web (`HEARTH_ROLE=web`): the web app, the API, WebDAV and sync, the live
  event stream, every mailbox's push stream. The Service, the Ingress and
  the HorizontalPodAutoscaler point at it.
- jobs (`HEARTH_ROLE=jobs`): every background job (indexing, embeddings,
  text recognition, previews made ahead, imports, backups, timed jobs). No
  traffic, no autoscaler; a headless Service for its metrics only.

Pods keep nothing of their own: sessions, locks and live events are in
Valkey, metadata and jobs in Postgres, files in S3 (`STORAGE=s3`). The
chart deploys neither those nor any companion below: each is yours,
referenced by its address.

```
helm install hearth deploy/kubernetes/hearth -f my-values.yaml
```

examples/full.yaml switches every companion on and mounts every secret
file Hearth reads; start from it.

## What is in it

- Deployments hearth-web and hearth-jobs: non-root (65532), read-only root
  file system, no capabilities, RuntimeDefault seccomp, no service account
  token. Probes: startup and liveness on /healthz (the process answers),
  readiness on /readyz (Postgres, Valkey, the file store, and on web the
  event stream's subscription; 503 while draining). A rolling update starts
  a new pod before an old one stops.
- The migration Job, a pre-install and pre-upgrade hook running `hearth
  migrate`; the pods run with `MIGRATE_ON_START=false`.
- HorizontalPodAutoscaler on web only, a PodDisruptionBudget per role (web
  minAvailable 1; jobs maxUnavailable 1, so a node drain never waits on
  the one jobs pod), NetworkPolicies per role, an optional ServiceMonitor
  over both roles' :9090 (each series labelled with its role), an Ingress
  (nginx: unbuffered, long timeouts, any body size).

## Settings

Every Hearth setting is an environment variable (the configuration reference,
docs/manual/admin/configuration.md):

- `config`: plain settings for both roles, in a ConfigMap.
- `web.config`, `jobs.config`: plain settings for one role (for example
  `SIGNER_URL`, which only web uses).
- `secrets.env`: variables read from a Secret. `NAME: {}` takes key NAME
  of the chart's Secret (`secrets.existingSecret`); `secret` and `key`
  name another; `roles: [web]` limits it to one role; `NAME: null` drops a
  default entry.
- `secrets.files`: each `*_FILE` setting pointed at a key of a Secret,
  mounted read-only as /run/hearth/secrets/<key>, from as many Secrets as
  the entries name (one projected volume). Same fields; `key` is required
  and unique.

The chart sets `PUBLIC_URL` (from `publicURL`), `HEARTH_ROLE`, `LISTEN`,
`METRICS_LISTEN`, `MIGRATE_ON_START`, `SYNC_RESTORE_GUARD` with
`SYNC_LINEAGE_DIR` or `SYNC_RESTORE_GUARD_CONFIGMAP`, `SCRATCH_DIR`,
`WEB_ASSETS_DIR` (when `webAssets.claimName` is set), `INTERNAL_LISTEN` and every
`*_FILE` path itself, and refuses them in `config`: a render fails rather
than one value silently winning over another.

Connections: Postgres must serve every pod at once, a rolling update's
extra pods included: (web maxReplicas + 1 + jobs replicas + 1) x
(DATABASE_MAX_CONNS + 5) + 5. Six web pods, one jobs pod and the default
10 need 140, so max_connections 150. No pgbouncer in transaction mode in
front of Hearth (session advisory locks and LISTEN).

### Meeting accounts

The chart enables no meeting provider by default. Choose only the
providers you need from [the full example](examples/full.yaml). For
Google Meet, register the
[exact redirect and permissions](../../../docs/manual/admin/meetings.md#registering-an-application)
using your HTTPS `publicURL`. Create the Kubernetes Secret before the
upgrade. Add the public client ID and a reference to the client secret
in the existing values.

```yaml
config:
  CONFERENCE_GOOGLE_CLIENT_ID: example-google-client
secrets:
  files:
    CONFERENCE_GOOGLE_CLIENT_SECRET_FILE:
      secret: hearth-meetings
      key: conference-google-client-secret
```

Keep the settings shared across web, jobs and the migration Job.
Leave `roles` off each file and use a distinct key for each. Restart
both Deployments after rotating Secret contents. Allow outbound HTTPS
to the relevant providers. Add any nonstandard port to
`networkPolicy.egressPorts`. BigBlueButton uses a separate server
secret with no user consent or callback. To offer scheduling in
Calendar and Appointments, set `TALK` to `"true"`, choose a
`TALK_SEALED_COPY_DEFAULT` and keep the jobs Deployment running.
See [the scheduling checks](../../../docs/manual/admin/meetings.md#checking-and-removing-access).

With `ingress.enabled` and `ingress.className: nginx`, the chart adds a
second Ingress for the exact callbacks of configured account providers.
It relies on [ingress-nginx merging paths on the same host](https://kubernetes.github.io/ingress-nginx/how-it-works/).
The main Ingress owns TLS. The callback Ingress keeps the same service
and access restrictions and turns off
[access and rewrite logs](https://kubernetes.github.io/ingress-nginx/user-guide/nginx-configuration/annotations/#enable-access-log)
on those paths only. Check the effective configuration, especially if
you use rewrites. With another controller or an external proxy, apply
equivalent rules there.

The chart cannot control
[controller error logs](https://kubernetes.github.io/ingress-nginx/user-guide/nginx-configuration/configmap/#error-log-path),
tracing or load balancer logs. Before accepting sign-ins,
[check every hop](../../../docs/manual/admin/install.md#keeping-sign-in-addresses-private)
for request URLs, headers and error messages. Use a status-only access
format and filter errors before storage. On a dedicated ingress-nginx
controller, `error-log-path: /dev/null` discards raw nginx errors for
that controller. Maintain protection even when a client is removed
and the extra callback path disappears.

### Resources

From the Compose install's limits and its measurements:

| | requests | limits | scratch volume | /tmp (emptyDir) |
|---|---|---|---|---|
| web | 250m, 512Mi, 2Gi disk | 4 CPUs, 8Gi | 20Gi | 256Mi |
| jobs | 250m, 1Gi, 2Gi disk | 4 CPUs, 6Gi | 20Gi | 256Mi |

Web peaked at 250 MiB and jobs at 566 MiB over 25 minutes of a backlog;
the limits are Compose's ceilings, which leave room for two PDF engine runs
(1.5 GB each) and a 100-megapixel photo at once. The lanes pause at 80 %
of jobs' memory limit before the limit is reached.

Temporary files go to the scratch volume: the chart sets `SCRATCH_DIR`
to it, and the server sets TMPDIR there and sweeps its leftovers at
start, so the engines' job folders (internal/confined), the notes and
workbook import spool (up to 1 GB a request), OneNote's pages and
OneDrive's spool all land on it. It is a generic ephemeral volume, a
claim made and deleted with the pod (`scratch.storageClassName`, the
cluster's default when empty): when it is full, the write fails and only
that request or job fails. An emptyDir past its sizeLimit instead evicts
the whole pod with every request on it, which is why /tmp, which keeps
only what a library names there itself, is a small one. The sizes are
not measured.

Other writable folders, emptyDirs: /tmp, and the per-pod caches in
`caches` at the image's own paths: /data/backup-work (restic's cache, a
restore's staging and the database's copy while a backup goes to several
places, `BACKUP_WORK_DIR`), /data/typst-packages (the Typst
mirror, `TYPST_PACKAGES`, and admins' fonts beneath it,
`TYPST_SHARED_FONTS`), /data/immich-cache (`IMMICH_CACHE_DIR`). Web also
mounts the restore guard's claim. The requests' 2Gi of disk is their
usual fill, so the scheduler places pods where it is free.

### Upgrades and open pages

The web app's code is fetched in parts, each a file named after its
contents, and an image holds only its own release's. Set
`webAssets.claimName` to a claim every web pod mounts (ReadWriteMany
across nodes, about 1 Gi, writable by user 65532): each pod copies its
release's files there at start and serves from it whatever its own
release lacks. A page opened before an upgrade then goes on working,
and during a rollout a page from the new release is served its files by
a pod still on the old one, and the other way round. Files no running
release has had for `WEB_ASSETS_DAYS` (14) are removed, and the folder
stays within `WEB_ASSETS_MB` (1024).

The volume is one all web pods share, not one per pod: a pod's own
volume is empty when the pod is new, which is exactly when the earlier
release's files are asked for, and it would not help a page answered by
another pod. Without the claim nothing is kept: a page that asks for a
file that is gone loads itself again, once, and carries on in the new
release.

### Stopping

The grace period is worked out, not typed (templates/_helpers.tpl,
`hearth.grace`), from each role's own SHUTDOWN_SECONDS (`web.config` or
`jobs.config` over `config`, else the server's default of 30) and the
`stopping` values, which are internal/stopping's figures, not settings.
After SIGTERM a process gives requests in flight SHUTDOWN_SECONDS, then
waits in turn, each bounded: the mail followers signing out (10 s, web),
running jobs released (8 s, jobs), the three last flushes (6 s each);
then it closes and exits within `stopping.exitMargin` (8 s: the error
reporter's 3 s flush and the exit). So:

- web: preStop sleep + SHUTDOWN_SECONDS + 10 + 18 + 8 = 71 s with the
  defaults
- jobs: SHUTDOWN_SECONDS + 8 + 18 + 8 = 64 s (no preStop: no traffic to
  wait for)

CI fails when `stopping` differs from internal/stopping, when serve.go
waits through anything else, or when a role's grace does not cover its
own SHUTDOWN_SECONDS and the waits (a render with
`web.config.SHUTDOWN_SECONDS=300` gives web 341 s). A WebDAV PUT or
download longer than SHUTDOWN_SECONDS is still cut at a deploy: uploads
through the apps resume; raise SHUTDOWN_SECONDS (up to 600) for slow
clients.

### Settings at install, upgrade and rollback

The ConfigMap (and, with `secrets.create`, the chart's Secret) are
ordinary release resources: an upgrade changes them in place, a
`helm rollback` restores them with the Deployments, `helm uninstall`
removes them. The migration Job is a pre-install and pre-upgrade hook,
so on an install it runs before any of them exists: it carries its plain
settings itself, reads the operator's Secrets directly, and with
`secrets.create` a hook copy of the Secret (deleted once the Job
succeeds). A failed migration stops the upgrade before any pod or
setting changes. The Job's 256Mi is enough for `hearth migrate` today; a
migration that loads rows into memory would need more.

### The mail channel

Hearth Mail calls Hearth on a listener of its own (`INTERNAL_LISTEN`,
`MAIL_SERVICE_KEY_FILE`). With `mailChannel.enabled`, web listens on its
pod's own address (IPv4) at `mailChannel.port`, the web Service serves
it as port mail-channel (never the Ingress), and the NetworkPolicy lets
in only `mailChannel.from`. The key goes in `secrets.files` as
`MAIL_SERVICE_KEY_FILE` with `roles: [web]`; Hearth Mail holds the same
key and calls `http://<release>.<namespace>.svc:8081`. The chart refuses
one without the other.

## Companions

All outside the chart, referenced by address. The default egress ports
(`networkPolicy.egressPorts`) cover each; external storage people add
(SFTP 22, SMB 445, FTP 21, WebDAV on other ports) needs its port added.

| Companion | Settings | Secrets | Port | Notes |
|---|---|---|---|---|
| Postgres | `DATABASE_URL`, `DATABASE_MAX_CONNS` | `DATABASE_URL` (env) | 5432 | One primary; HA is the operator's (CloudNativePG, a managed one) |
| Valkey | `VALKEY_URL` | `VALKEY_URL` (env) | 6379 | One instance holds the sessions; losing it signs everyone out |
| S3 | `STORAGE=s3`, `S3_ENDPOINT`, `S3_BUCKET`, `S3_USE_SSL`, `S3_PATH_STYLE`, `S3_REGION`, `S3_PREFIX`, `S3_ACCESS_KEY` | `S3_SECRET_KEY_FILE` | 9000 or 443 | Every byte passes through the web pods (no presigned links) |
| Qdrant | `QDRANT_URL` | `QDRANT_API_KEY_FILE` | 6333 | Search by meaning. One node with a volume (a StatefulSet); its index can be rebuilt from the files |
| LiteLLM | `LITELLM_URL` | `LITELLM_KEY_FILE` | 4000 or 443 | Every model call (embeddings, the Copilot, Office's assistant) |
| Hearth Mail | `MAIL_LINK_THRESHOLD_MB`, `MAIL_PROVISION_URL`; its admin console through Hearth: `MAIL_CONSOLE_URL`, `MAIL_CONSOLE_ACCOUNT` (web.config); the mail channel: `mailChannel` | `MAIL_PROVISION_TOKEN_FILE`, `MAIL_CONSOLE_SIGNING_KEY_FILE`, `MAIL_SERVICE_KEY_FILE` (roles: [web]); its backup: `BACKUP_MAIL_DATABASE_URL_FILE` | 443 (JMAP, management API), 993 (IMAP), 465/587, its PostgreSQL's 5432 for the backup | People's mailboxes, and new members' mailboxes through its management API key. Its own chart is one replica |
| Google, Microsoft mail | `MAIL_GOOGLE_CLIENT_ID`, `MAIL_MICROSOFT_CLIENT_ID` | `MAIL_GOOGLE_CLIENT_SECRET_FILE`, `MAIL_MICROSOFT_CLIENT_SECRET_FILE` | 443, 993 | Their OAuth apps |
| Google Meet | `CONFERENCE_GOOGLE_CLIENT_ID` | `CONFERENCE_GOOGLE_CLIENT_SECRET_FILE` | 443 | Separate web client for meetings |
| Zoom | `CONFERENCE_ZOOM_CLIENT_ID` | `CONFERENCE_ZOOM_CLIENT_SECRET_FILE` | 443 | User-managed OAuth app |
| Microsoft Teams | `CONFERENCE_MICROSOFT_CLIENT_ID` | `CONFERENCE_MICROSOFT_CLIENT_SECRET_FILE` | 443 | Work or school accounts with delegated Graph permissions |
| Webex | `CONFERENCE_WEBEX_CLIENT_ID` | `CONFERENCE_WEBEX_CLIENT_SECRET_FILE` | 443 | A Webex integration (developer.webex.com) |
| Jitsi Meet | `JITSI_URL`, optional `JITSI_APP_ID` | optional `JITSI_APP_SECRET_FILE` | 443 | HTTPS origin with its own host; the app id and secret for token authentication |
| BigBlueButton | `BIGBLUEBUTTON_URL` | `BIGBLUEBUTTON_SECRET_FILE`, optional `BIGBLUEBUTTON_CA_FILE` | 443 | HTTPS origin with its own host. Omit the CA file for public trust. Add `BIGBLUEBUTTON_RECORDING: "true"` once the server makes videos of recordings, and `BIGBLUEBUTTON_JOIN_HOSTS` with the servers' names behind Scalelite |
| SMTP (Hearth's own mail) | `MAIL_SMTP_HOST`, `MAIL_SMTP_PORT`, `MAIL_SMTP_TLS`, `MAIL_SMTP_USERNAME`, `MAIL_FROM`, `MAIL_FROM_NAME` | `MAIL_SMTP_PASSWORD_FILE` | 465, 587 | Invitations, shares, reminders |
| Office engine | the engine's addresses are admin settings (`hearth office set`) | `OFFICE_JWT_SECRET` (env) | 80 or 443 | One replica, sticky (editing sessions in memory, its own database inside). It fetches documents from web over WOPI: allow it in `networkPolicy.extraIngressFrom`. See Known limitations |
| ClamAV | `CLAMAV_ADDRESS`, `CLAMAV_TIMEOUT_SECONDS`, `CLAMAV_RETRY_SECONDS` | | 3310 | Signatures on a volume; about 1 GB, up to 5 GB scanning large photos |
| LanguageTool | `LANGUAGETOOL_URL` | | 8010 | Stateless |
| LibreTranslate | `LIBRETRANSLATE_URL` | | 5000 | Stateless |
| Profile signer (cmd/hearth-signer) | `SIGNER_URL` (web.config) | `SIGNER_SECRET_FILE` (roles: [web]) | 8090 | Holds the signing certificate; web alone talks to it |
| Vaultwarden | `VAULTWARDEN_URL`, `VAULTWARDEN_EMAIL_DOMAIN`, `VAULTWARDEN_PUBLIC_URL` | `VAULTWARDEN_ADMIN_TOKEN_FILE` | 80 | SQLite, one replica with its volume |
| plugNmeet | `TALK`, `PLUGNMEET_URL` | `PLUGNMEET_API_KEY_FILE`, `PLUGNMEET_API_SECRET_FILE`, optional `PLUGNMEET_CA_FILE` | 443 | Use a separate HTTPS origin for scheduled meetings. Omit the CA file for public trust. Add `PLUGNMEET_RECORDING: "true"` once the server runs plugNmeet's recorder. The web and jobs pods both need the connection |
| LiveKit | `TALK`, `TALK_SEALED_COPY_DEFAULT`, `CALLS_LIVEKIT_URL`, `CALLS_LIVEKIT_API_URL`, `CALLS_LIVEKIT_KEY` | `CALLS_LIVEKIT_SECRET` (env) | 443 | Outside the chart and best outside the cluster: media over UDP and TURN needs host networking or a load balancer per node. Hearth reaches its API over https |
| Immich | each person's own server, set in Hearth | | 2283 or 443 | |
| PubMed, PMC, Crossref, OpenAlex | `NCBI_EMAIL`, `CROSSREF_MAILTO` | `NCBI_API_KEY_FILE`, `OPENALEX_API_KEY_FILE` | 443 | References and the Copilot |
| Push to the apps | `PUSH_APNS_KEY_ID`, `PUSH_APNS_TEAM_ID`, `PUSH_APNS_TOPIC`, `PUSH_APNS_VOIP_TOPIC` | `PUSH_APNS_KEY_FILE`, `PUSH_FCM_SERVICE_ACCOUNT_FILE` | 443 | Straight to Apple and Google |
| Error tracker (Sentry protocol) | `ERROR_REPORTS_ENVIRONMENT` | `ERROR_REPORTS_SERVER_DSN`, `ERROR_REPORTS_WEB_DSN` (env) | 443 | |
| The PDF timestamp authority | `PDF_TSA_URL` | | 80 | |
| GIPHY | | `GIPHY_API_KEY` (env) | 443 | Talk's GIFs |
| Telegram's Bot API | `TELEGRAM_API_URL` | `TELEGRAM_BOT_TOKEN` (env) | 443 | Talk's sticker packs, from the jobs pods |

## Known limitations

These hold today and are the next phase's work (the five folders that
assume one machine, and the restore guard's volume):

- The restore guard's folder (`syncLineage.claimName`,
  `SYNC_LINEAGE_DIR`, the default `syncRestoreGuard.mode: folder`):
  every web pod mounts one claim, so web pods on several nodes need a
  ReadWriteMany volume (NFS, CephFS), and flock across machines on it is
  untested. `syncRestoreGuard.mode: kubernetes` needs no volume: Hearth
  keeps the value in a ConfigMap (`syncRestoreGuard.objectName`) through
  the API, with a ServiceAccount and Role the chart adds for web; keep
  that ConfigMap out of backups (it carries Velero's exclude label).
- Office's shared folder (`OFFICE_SHARED_DIR`): web writes colour themes
  and admins' fonts into a folder the Office engine reads. Not mounted by
  the chart: in a cluster the editor shows its own themes, not the
  admins', and admins' fonts do not reach it. Office editing itself works.
- The native apps' builds (`APP_RELEASES_DIR`): written by a release
  script on the Compose host. Not set: "Get the apps" lists nothing and
  the desktop apps' updaters find no update.
- The Typst package mirror and its fonts (`TYPST_PACKAGES`,
  `TYPST_SHARED_FONTS`): one emptyDir per pod. Each pod fetches the list
  and the versions its documents import, held to the checksums recorded
  in Postgres, so compiles agree; but each pod fetches once more after it
  starts, a signed-out reader is told a package is not mirrored until a
  signed-in person opened it on that pod, and fonts an admin adds land on
  one pod only.
- Vaultwarden's folder (`BACKUP_VAULTWARDEN_DIR`): another pod's volume,
  not mounted, so Hearth's own backup leaves the Passwords part out.
- The backup's work folder (`BACKUP_WORK_DIR`): one emptyDir per pod,
  which is right (a lost cache is read again), but a restore's staging,
  and the compressed copy of the database a backup to several places makes,
  are bounded by `caches.backupWork`, past which the pod is evicted.
- With STORAGE=s3 Hearth's own backup leaves the file store out (the
  bucket's own replication and versioning keep it), a file's time is the
  store's, and a folder move copies every object.
- Migrations run while old pods still serve, so a migration must not drop
  or rename what the previous release reads.
- A slow reader connected straight to a web pod can lose the last
  socket buffer of a download when that pod stops (see Tested). A reader
  at 32 MB/s, as a proxy in front of Hearth, was not affected; a real
  ingress controller was not tested.
- PDF_SERVER_FONTS_DIR (the Office core fonts PDF edits borrow letters
  from) lives in the Office folder on Compose; unset here, an edit to a
  PDF that embeds only a subset of Georgia or Arial may lack a letter.

## Checks

On every run of the GitHub tests (job chart, scripts/ci/chart-check.sh):
helm lint, and helm template of nine renders (the defaults,
examples/full.yaml, full.yaml with a SHUTDOWN_SECONDS of each role's own,
the chart making its own Secret, each meeting client separately,
BigBlueButton alone and full.yaml with an external ingress) through kubeconform (strict,
Kubernetes 1.37.3's schemas and the ServiceMonitor's CRD schema), then
scripts/ci/chart-check.py: both roles, the HPA on web only, a
PodDisruptionBudget per role, every `*_FILE` setting internal/config
reads mounted by the full example, every setting the chart passes one
internal/config reads, the settings its load always requires present in
each container and the migration Job, the probes, each role's grace
against its own SHUTDOWN_SECONDS and internal/stopping (whose figures the
`stopping` values must equal), the settings as release resources and the
Job reading only what exists before it, every folder a setting points
into mounted, provider file references and the exact callback Ingress
rules, then values the chart must refuse. A new `*_FILE` in
internal/config fails it until the chart and examples/full.yaml carry it.

scripts/test-kubernetes.sh installs the chart on any cluster
(`KUBECONFIG`, with `HEARTH_IMAGE` already loaded into it) and proves it
serves; see its header for what it checks. It makes the namespaces
`hearth`, `hearth-deps` and `hearth-client` and removes them at the end;
on a cluster that already has one of them it stops and changes nothing
there.

## Tested

2026-12-05, after the review (the stop budget from internal/stopping,
each role's own SHUTDOWN_SECONDS, settings as release resources, the
scratch claim per pod): the same k3s v1.37.3+k3s1 setup with the image
of main at 4c809bcaa (SCRATCH_DIR in the server), passed twice in a row:
everything below, plus a bound 20Gi scratch claim per pod (two web, one
jobs) and the picture engine's job folder on it (the thumbnail; the
server sets TMPDIR to SCRATCH_DIR); the migration Job reading no
ConfigMap (142 goose migrations).

The first run:

2026-12-05: chart 0.2.0 installed by scripts/test-kubernetes.sh on a
throwaway one-node k3s v1.37.3+k3s1 (containerd 2.3.7, Debian 13, 4
processors, 16 GB), with the Hearth image of main at a46e8da17, helm
v4.3.2 and kubectl v1.37.3; Postgres 18.6, Valkey 9.1.2, Silo
(STORAGE=s3) and Qdrant 1.20.2 as plain pods, the other companions off;
the restore guard's claim ReadWriteOnce on local-path. Two web pods and
one jobs pod. Passed three times, the last two in a row with the final
script:

- the migration Job completed (137 goose migrations) before the pods,
  which run MIGRATE_ON_START=false; each pod logged its role
- /readyz through the Service; a pod outside the allowed namespace
  refused by the NetworkPolicy (k3s enforces it)
- signed in on one web pod, the session used on the other
- 64 MiB uploaded over WebDAV and downloaded through the Service, equal
  SHA-256; 40 requests through the Service split between the two web
  pods (16/24, 23/17, 14/26: their request ids in each pod's log)
- a picture's thumbnail from the picture engine in its jail (seccomp and
  Landlock) inside the pod's RuntimeDefault profile
- jobs done by the jobs pod (hearth_jobs_total on its :9090, none on web's)
- a rolling restart of web (13 s) during a 512 MiB download at 32 MB/s
  and a 64 MiB upload at 4 MB/s, each about 16 s: both whole, equal
  SHA-256; the event stream reconnected
- a slow request finished on a pod being deleted (the drain)
- the HPA on web only; the web PodDisruptionBudget allowed one eviction
  and refused the second

Found: a download read at 4 MB/s straight from a pod that is deleted lost
its last 0.7 MB in 1 of 2 tries (the client hung): the server exits as
soon as its last handler returns, and what the kernel had not yet sent
goes with the pod's network. Readers at 32 MB/s, as a proxy in front of
Hearth reads, got every byte in every run.

Before this, the chart was last run on kind on 2026-11-23, as one
Deployment of role "all".
