# Configuration reference

Hearth reads its settings from environment variables once, when it
starts. This page lists every setting, grouped by area, with its default
and what it does.

To change a setting, edit `.env` or the compose file, then recreate the
containers:

```sh
docker compose up -d
```

> Note: A wrong or missing value stops Hearth with every mistake listed
> at once, never a quiet fallback.

Settings that end in `_FILE` name a file that holds a secret, so the
secret itself is never in the environment that every child process and
log can see. Mount these files read-only.

Many features have two kinds of settings: the ones here, which an
operator sets on the server, and the ones in Administration, which an
admin changes in the web app without a restart. Each chapter of this
guide says which is which.

> Note: This page is checked against the code: every setting Hearth
> reads is listed here with its default, and nothing is listed that
> Hearth no longer reads.

## The server

The address, the ports, the proxy and the master key.

### PUBLIC_URL

Required.

The address people use, such as `https://hearth.example.org`, with no
path. It sets the cookie's Secure flag, the passkeys' relying party and
the only origin a changing request may come from. It must be https;
plain http is accepted only for `localhost`. Capital letters in the name
and the scheme's own port (`:443`) make no difference.

### LISTEN

Default: `:8080`.

Where the web app and the API are served. With `HEARTH_ROLE=jobs`, only
`/healthz` and `/readyz` answer here.

### HEARTH_ROLE

Default: `all`.

What this process of `hearth serve` does: `web` (the web app, the API,
sync and the live events, no background jobs), `jobs` (every background
job and timed job, and the mail indexer) or `all` (both). A server where
background work should never slow people down runs one `web` and one
`jobs` container of the same image ([Installing and updating](install.md#running-background-work-apart)).

### METRICS_LISTEN

Default: empty (no metrics).

Where Prometheus scrapes `/metrics`, for example `:9090`. Never publish
this address; keep it on an internal network ([Monitoring](monitoring.md)).

### GRAFANA_DASHBOARD_URL

Default: empty (no link).

The address of a Grafana dashboard that watches this Hearth, for
example `https://grafana.example.org/d/hearth`. Administration > System
links to it for anything older than the last hour ([Monitoring](monitoring.md#viewing-the-system-state)).

### TRUSTED_PROXIES

Default: empty.

Addresses or CIDR ranges, comma-separated, whose `X-Forwarded-For`
header Hearth believes. Behind a proxy on the Docker host, list the
gateway of every Docker network the container is on. Without it every
visitor has the proxy's address, and the sign-in limit per network, the
audit log, the signing trail and the "another network" caution on the
Connect a device page all record the wrong one.

### MASTER_KEY_FILE

Required.

A file holding 32 random bytes as 64 hex characters or base64 (`openssl
rand -hex 32`). It seals the secrets kept in the database: two-factor
secrets, external storage passwords and tokens, and encryption keys.
Losing it loses them; see [Encryption and the master key](encryption.md).

### LOG_LEVEL

Default: `info`.

`debug`, `info`, `warn` or `error`.

### MIGRATE_ON_START

Default: `true`.

Apply database migrations when serving starts. Set `false` where a
separate step runs `hearth migrate` first, such as the Kubernetes
migration Job. Either way is safe with several containers: one migrates
while the others wait for its lock.

### SHUTDOWN_SECONDS

Default: `30`. Allowed: 1 to 600.

On SIGTERM, how long requests in flight (uploads) may take to finish
before the process exits. The event streams end at once and `/readyz`
answers 503 meanwhile. Responses already finished but still on their
way to slow readers get up to 20 seconds more, alongside the rest of
the stop.

After that grace the stop takes up to 28 seconds more in the web
container (mail sign-out, the last flushes), 26 in the jobs container
(running jobs released, the flushes) and 36 when one process does both;
`hearth stop-budget --json` prints the steps. Whatever stops the
container must wait longer than that: Docker's own default of 10
seconds cuts uploads short. The example compose file sets this value
itself next to `stop_grace_period` (80 seconds for 30) and stops with
an error if `.env` or the shell running compose sets it as well; change
the two together.

### SCRATCH_DIR

Default: empty (the system's temporary folder, never emptied).

A folder on disk for Hearth's large temporary files: the engines' job
folders, a notes export or workbook while it is imported, OneNote's
pages, OneDrive's spool, the PDF reader's compiled code (21 MB). It must
exist, be given as an absolute path and belong to this one Hearth
process: the server removes the files an earlier run left in it (those
named `hearth-...`) when it starts, and logs any it cannot remove
instead of stopping. Hearth refuses to start when it is the same folder
as a data folder (`STORAGE_DIR`, `SYNC_LINEAGE_DIR`, Office's shared
folder, the Typst mirror, the backup's folders, the caches, the local
roots), inside one, or holds one. Set it whenever `/tmp` is a tmpfs,
which is memory.

### WEB_DIR

Default: empty (the copy built into the binary).

Serve the web app from this folder instead. For working on the web app
only.

### APPS_OFF

Default: none.

Apps this server does not offer, by their ids and separated by commas,
for example `deck,forms`. An app named here is off for everybody and
cannot be turned on in Administration > Apps. An id Hearth does not know
stops the start. The ids and what each app takes with it are in
[Choosing the apps](apps-offered.md#what-off-means-for-each-app).

## Database and Valkey

Where Hearth keeps its records, its sessions and its live events.

### DATABASE_URL

Required.

The Postgres connection string, for example
`postgres://hearth:PASSWORD@hearth-postgres:5432/hearth?sslmode=disable`.

### DATABASE_MAX_CONNS

Default: `20`. Allowed: 2 to 500.

The size of each container's connection pool. Postgres's
`max_connections` must cover every container's pool plus about five
connections each.

### VALKEY_URL

Required.

Valkey (or Redis), which holds sessions, the sign-in counts and the live
events, for example `redis://default:PASSWORD@hearth-valkey:6379/0`.

## File storage

### STORAGE

Required.

Where files are kept: `local` (a folder) or `s3` (an S3-compatible
bucket). See [Storage](storage.md).

### STORAGE_DIR

Required with `STORAGE=local`.

The folder for files. Hearth keeps a small file named `.hearth-store` at
its top (and at the top of an S3 store). It does not start when the
database lists files but the store is empty and has no such file, so a
disk that is not mounted is never taken for a store whose files were
all deleted. While the file is missing, nothing is recorded as deleted.

### S3_ENDPOINT

Required with `STORAGE=s3`.

The bucket's endpoint, as host or host:port.

### S3_REGION

Default: empty.

The bucket's region, when the provider needs one.

### S3_BUCKET

Required with `STORAGE=s3`.

The bucket's name.

### S3_PREFIX

Default: empty.

A folder inside the bucket to keep Hearth's objects under.

### S3_ACCESS_KEY

Required with `STORAGE=s3`.

The access key ID.

### S3_SECRET_KEY_FILE

Required with `STORAGE=s3`.

A file holding the secret key.

### S3_USE_SSL

Default: `true`.

Use https to reach the endpoint.

### S3_PATH_STYLE

Default: `true`.

Address the bucket as `endpoint/bucket` rather than `bucket.endpoint`.
MinIO and most self-hosted stores need path style.

### EXTERNAL_LOCAL_ROOTS

Default: empty (none).

Server folders, comma-separated, inside which admins may mount external
storage of the kind "Server folder". See
[Storage](storage.md#adding-external-storage).

## Files and sync

Trash, versions, the sync apps, guests and sharing with other servers.

### TRASH_DAYS

Default: `30`. Allowed: 1 to 3650.

How many days deleted items stay in the trash. A retention policy can
keep them longer ([Retention and legal hold](retention.md)).

### MAX_VERSIONS

Default: `50`. Allowed: 1 to 1000.

How many versions are kept for each file, after older ones are thinned
out.

### FILES_SCAN_MINUTES

Default: `15`. Allowed: 1 to 1440.

How often Hearth compares its records with the files on disk, to pick
up changes made outside it.

### SYNC_RESTORE_GUARD

Default: `folder`. Allowed: `folder`, `kubernetes`.

Where Hearth keeps a value that tells it when the database was put back
from a backup; every sync app then compares its folders again instead of
trusting its last state. The value must be outside the database and the
file store, kept out of backups and never written by a restore. `folder`
keeps it in `SYNC_LINEAGE_DIR`; `kubernetes` keeps it in the ConfigMap
`SYNC_RESTORE_GUARD_CONFIGMAP`. Setting the other mode's setting as well
stops the start.

### SYNC_LINEAGE_DIR

Required with `SYNC_RESTORE_GUARD=folder`.

The folder for the value above, on the host.

### SYNC_RESTORE_GUARD_CONFIGMAP

Required with `SYNC_RESTORE_GUARD=kubernetes`.

The name of the ConfigMap, in the pod's own namespace, for the value
above. Hearth makes and renews it with the pod's service account, which
needs get, create and patch on it (the Helm chart's Role). A refusal
stops the start. Keep it out of every backup of the namespace and never
restore it.

### SYNC_GONE_DAYS

Default: `90`. Allowed: 1 to 3650.

How long the sync feed remembers removed files. A device away longer
than this compares all its folders again when it returns.

### SYNC_HASH_MB_PER_S

Default: `16`. Allowed: 1 to 1000.

How fast, in megabytes a second, the background reads files that have
no content hash yet (and large files without a chunk list for block
transfer). It also waits while the machine is busy.

### SYNC_TOKEN_IDLE_DAYS

Default: `180`. Allowed: 0 to 3650.

A sync device that makes no request for this many days is disconnected.
0 keeps it forever.

### GUEST_IDLE_DAYS

Default: `180`. Allowed: 0 to 3650.

A guest (someone outside the organisation, invited by address) who has
not signed in for this many days is switched off, and whoever shared
with them is told. 0 keeps guests forever.

### FEDERATION

Default: `on`.

`on` or `off`: sharing with people on other Hearth and compatible
servers, and chats and calls with people on other Hearth servers.

### SPACES_EMBED_HOSTS

Default: empty (embeds off).

Host names, comma-separated, whose pages a space's embed block may
show, such as `www.youtube.com`. Each name also allows the names below
it.

## Sessions and sign-in

How long sign-ins last and how wrong passwords are held back.

### SESSION_IDLE_HOURS

Default: `168`. Allowed: 1 to 2160.

A browser session unused for this many hours ends.

### SESSION_MAX_DAYS

Default: `30`. Allowed: 1 to 365.

A browser session ends this many days after sign-in, used or not. A
security policy can set shorter limits for some or all people
([Security policies](security-policies.md)).

### CONFIRM_MINUTES

Default: `30`. Allowed: 1 to 1440.

How long a password confirmation lasts before security changes and
admin actions ask for the password again.

### APP_SESSION_IDLE_DAYS

Default: `180`. Allowed: 1 to 3650.

A phone app's sign-in ends after this many days unused. While it is in
use it does not end.

### SIGNIN_FAILURES_PER_IP

Default: `300`. Allowed: 1 to 10000.

How many wrong tries one network (an IPv4 address or an IPv6 /64) may
make across all accounts within the window below. It is a ceiling
against floods; each account's own waits are fixed and not set here.

### SIGNIN_WINDOW_MINUTES

Default: `15`. Allowed: 1 to 1440.

The window for the count above, from the network's first wrong try.

### PASSWORD_HASHES_AT_ONCE

Default: `4`. Allowed: 1 to 64.

How many password checks (argon2id, 64 MiB of memory each) run at once.
More wait their turn.

## Outgoing system mail

Hearth sends invitations, sign-in codes, share notices and the weekly
summary through one SMTP server. Set all of these or none; without them
nothing is mailed.

When the server cannot be reached or says to try later, Hearth keeps
booking, calendar and signing mail and tries again for about a day: often
in the first hour and a half, then once an hour. An address the server
refuses for good is tried once. After the server has taken a mail, sending
it on is the server's work.

### MAIL_SMTP_HOST

Default: empty (mail off).

The SMTP server's host name.

### MAIL_SMTP_PORT

Required with `MAIL_SMTP_HOST`. Allowed: 1 to 65535.

The port: usually 465 with `tls` and 587 with `starttls`.

### MAIL_SMTP_TLS

Required with `MAIL_SMTP_HOST`.

`tls`, `starttls`, or `none`. `none` is accepted only for a relay on
localhost.

### MAIL_SMTP_USERNAME

Default: empty (no login).

The SMTP login.

### MAIL_SMTP_PASSWORD_FILE

Required with `MAIL_SMTP_USERNAME`.

A file holding the SMTP password.

### MAIL_FROM

Required with `MAIL_SMTP_HOST`.

The sender address, a plain address such as `noreply@example.org`.

### MAIL_FROM_NAME

Default: `Hearth Suite`.

The sender's display name.

## Mail

These settings are for the Mail app, where people read their own
mailboxes. See [Mailboxes and mail policy](mailboxes.md).

### MAIL_PRIVATE_SERVERS

Default: empty.

Mail servers on your own network that mailboxes may be on, by host name
or address as people type it, separated by commas. Every other mail
server must be on the internet. See
[Mailboxes](mailboxes.md#other-mail-settings).

### MAIL_LINK_THRESHOLD_MB

Default: `10`. Allowed: 1 to 1000.

Attachments larger than this many megabytes are sent as share links
instead of being attached.

### MAIL_OAUTH_CLIENTS

Default: empty (removed).

Hearth signs in to mail servers with a password, app password or
token, and to Gmail and Microsoft with their own sign-in. If it is still
set, Hearth does not start until it is removed.

### MAIL_GOOGLE_CLIENT_ID

Default: empty (Gmail with app passwords).

An OAuth client of your Google Cloud project, so people can add Gmail by
signing in with Google ([Mailboxes](mailboxes.md#registering-a-google-client)
has the steps).

### MAIL_GOOGLE_CLIENT_SECRET_FILE

Required with `MAIL_GOOGLE_CLIENT_ID`.

A file holding that client's secret.

### MAIL_MICROSOFT_CLIENT_ID

Default: empty (Outlook with app passwords, where Microsoft still takes them).

An app registration in Microsoft Entra ID, so people can add Outlook and
Microsoft 365 mailboxes by signing in with Microsoft
([Mailboxes](mailboxes.md#registering-a-microsoft-client) has the steps).

### MAIL_MICROSOFT_CLIENT_SECRET_FILE

Required with `MAIL_MICROSOFT_CLIENT_ID`.

A file holding that registration's client secret.

### MAIL_GROUP_MAILBOXES

Default: `false`.

Show each member the group mailboxes of their mail server in Mail, after
their own mailbox. `true` or `false`.

### MAIL_PROVISION_URL

Default: empty (no mailboxes made).

The origin of your Hearth Mail server, such as
`https://mail.example.org`. With it, Hearth can make mailboxes for new
members (Administration, Mailboxes): members' mailboxes are made there
and kept in step, and Administration, Mailboxes runs the server's
domains, mailboxes, groups and lists. Set it together with
`MAIL_PROVISION_TOKEN_FILE`, or neither.

### MAIL_PROVISION_TOKEN_FILE

Required with `MAIL_PROVISION_URL`.

A file holding an API key of an account on that mail server that may
make, change and delete accounts. Give it the mail server's
administrators' role: Hearth's admins are the mail admins, and a lesser
key cannot manage mailboxes whose account is an administrator there.

### INTERNAL_LISTEN

Default: empty (no channel for the mail server).

Where Hearth serves the internal API your Hearth Mail server calls: an
IP address and port, for example `172.31.187.2:8081` on a network only
Hearth and the mail server join. Hearth does not start with a name
(`hearth:8081`), `:8081` or `0.0.0.0:8081` (every interface). Through it the mail server asks Hearth whether a sender
is in the recipient's contacts, and finds recipients for phones.

Only `/internal/mail/` is served there. Use an address of its own, not
`LISTEN`'s or `METRICS_LISTEN`'s.

> Warning: Never publish this address. Keep it on the internal network
> that Hearth and the mail server share, and leave it out of the reverse
> proxy.

In Hearth Mail, set `HEARTH_MAIL_HEARTH_URL` to this listener, such as
`http://172.31.187.2:8081`. [Hearth Mail](mail-server.md#making-the-private-channel)
has the network, the key and the compose lines. A network you make
yourself needs an `ip_range` that leaves Hearth's address out, as there:
without it another container can take the address after a restart, and
Hearth does not start.

A request with a wrong key is refused and logged, at most one line a
minute for each address, with the number of refusals since the last
line.

### MAIL_SERVICE_KEY_FILE

Required with `INTERNAL_LISTEN`.

A file holding the key the mail server sends with every request, 32
characters or more (`openssl rand -hex 32`). Give Hearth Mail the same
key as `HEARTH_MAIL_HEARTH_KEY_FILE`. To replace it, change the file on both
servers and restart both.

### MAIL_CONSOLE_URL

Default: empty (no Server console button).

The address of the mail server's own administration console, such as
`https://mail-admin.example.org`: https, a host of its own (never
Hearth's), no path. With it and the two settings below, Administration,
Mailboxes, Domains has a Server console button that opens the console
with your Hearth sign-in and no second one. All three or none.

On Hearth's own host name with another port (`https://hearth.example.org:8443`)
the console stays off: there is no Server console button, and Hearth's log
says so at start. Give the console a host name of its own and set that
here, or remove the three settings.

> Warning: Hearth Mail has no such console and no longer takes a
> console sign-in through Hearth. Leave the three `MAIL_CONSOLE_*`
> settings unset; see
> [Mailboxes](mailboxes.md#the-mail-servers-other-settings).

### MAIL_CONSOLE_ACCOUNT

Required with `MAIL_CONSOLE_URL`.

The administrator account on the mail server that the console is signed
in as, by its address, such as `admin@example.org`.

### MAIL_CONSOLE_SIGNING_KEY_FILE

Required with `MAIL_CONSOLE_URL`.

A file holding Hearth's Ed25519 private key (PEM), made with `openssl
genpkey -algorithm ed25519`. The mail server is given the matching
public key.

## Virus scan

See [Virus scan](virus-scan.md).

### CLAMAV_ADDRESS

Default: empty (no virus scan).

clamd's `host:port`, such as `hearth-clamav:3310`.

### CLAMAV_TIMEOUT_SECONDS

Default: `120`. Allowed: 5 to 3600.

How long clamd may stay silent during one scan (taking a chunk or giving
its verdict). It is not a limit on the whole upload. Raise it to 300 for
bulk imports of large files.

### CLAMAV_RETRY_SECONDS

Default: `60`. Allowed: 0 to 600.

In strict mode, how long an upload waits for clamd when it does not
answer (during a signature reload or a restart) before the upload is
refused. 0 refuses at once. It is also how long clamd may be silent
before admins are told.

## PDF engine

The PDF tools, signing and the detection of places to sign run in
Hearth's own PDF engine, `hearth-pdf`, which the image ships.

### PDF_ENGINE

Default: empty (PDF tools off).

The engine's path: `/usr/local/bin/hearth-pdf` in the image.

### PDF_FONTS_DIR

Default: empty (Latin, Greek and Cyrillic only).

The fonts the engine draws text with beyond Western European scripts:
signatures, form values, added text, watermarks, headers and footers,
redaction labels and new PDFs from text. The image ships them in
`/usr/local/share/typst/fonts`, beside Typst's fonts:
`Inter-Regular.ttf`, `IBMPlexSansArabic-Regular.ttf`,
`NotoSansArabic-Regular.ttf`, `NotoSansHebrew-Regular.ttf`,
`NotoSansDevanagari-Regular.ttf`, `NotoSansCJKsc-Regular.otf`,
`NotoEmoji.ttf` and `NotoSansSymbols2-Regular.ttf`. A missing file is reported at start.

### PDF_SERVER_FONTS_DIR

Default: empty (none).

Complete fonts the engine may embed when an edit needs a letter that the
PDF's own copy of the same font lacks. A font is matched by its exact
name, never by a similar family. Only the folder's top level is read.
Without it, such letters need the person's agreement to a similar font.
Only use fonts whose licence allows this. The example compose file
points it at Hearth Office's core fonts, `/data/office/corefonts`. A
folder that is set but holds no fonts is reported at start.

### PDF_WORKERS

Default: `2`. Allowed: 1 to 32.

PDF jobs at once. More wait their turn.

### PDF_TIMEOUT_SECONDS

Default: `300`. Allowed: 10 to 3600.

The time limit of one PDF job.

### PDF_MEMORY_MB

Default: `1536`. Allowed: 256 to 16384.

The memory limit of one PDF job, set before the engine starts.

### PDF_TSA_URL

Default: empty (no timestamps).

An RFC 3161 timestamp authority for signatures, such as
`http://timestamp.digicert.com`. Without one, signatures carry no
trusted time and cannot be validated in the long term.

## Text recognition

Reading scans and pictures ([Search and text recognition](search.md#enabling-text-recognition)).

### OCR_HELPER

Default: empty (no text recognition).

The text recognition helper, `/usr/local/bin/hearth-ocr` in the image.
With `OCR_PROVIDER=local` (the default) it serves Recognise text in the
PDF workspace and the search index's reading of scans and pictures.

### OCR_MODELS_DIR

Required with `OCR_HELPER`.

The helper's models: `/usr/local/share/hearth-ocr/models` in the image.

### OCR_WORKERS

Default: `2`. Allowed: 1 to 16.

Recognise text jobs at once, across the server. Recognise text runs as
a background job; the search index's reading of scans has one slot of its
own.

### OCR_PROVIDER

Default: `local`. Allowed: `local`, `google-vision`, `mistral`.

What reads the text of every scanned PDF page and picture: the search
index's reading (search and the Copilot), Recognise text in the PDF
workspace, and so the places to sign that Fill & Sign finds on scans.

- `local`: Hearth's own reader (`OCR_HELPER`), on your server. Without
  `OCR_HELPER`, nothing is read.
- `google-vision`: Google Cloud Vision (document text detection), called
  directly at `vision.googleapis.com` with the key in
  `GOOGLE_VISION_API_KEY_FILE`. Every word comes with its place, so
  Recognise text and Fill & Sign work as with `local`. Scanned pages and
  pictures are sent to Google.
- `mistral`: Mistral OCR through your LiteLLM proxy (`LITELLM_URL`; the
  proxy must define the model `mistral-ocr`). It returns text without the
  places of the words: Recognise text adds each page's text as one block,
  so the PDF can be searched but its text cannot be selected word by
  word, and Fill & Sign finds no places on scans.

Hearth never switches to another reader when the one set fails: the
reading fails and says why. A provider missing its key or proxy stops
Hearth at start, naming the setting.

### GOOGLE_VISION_API_KEY_FILE

Default: empty. Required with `OCR_PROVIDER=google-vision`.

A file holding the Google Cloud Vision API key. The key is sent in a
request header, never in an address or a log.

### OCR_THREADS

Default: `2`. Allowed: 1 to 16.

Processor cores one reading may use.

### OCR_TIMEOUT_SECONDS

Default: `300`. Allowed: 10 to 3600.

The time limit of one reading.

### OCR_MEMORY_MB

Default: `2048`. Allowed: 512 to 16384.

The memory limit of one reading. A page takes about 1 GB with the small
model and 0.5 GB with the tiny one.

### OCR_TINY_MEMORY_PERCENT

Default: `65`. Allowed: 1 to 100.

When the container's memory use is at or above this share of its limit,
pages are read with the tiny model.

### OCR_TINY_CPU_PERCENT

Default: `70`. Allowed: 1 to 100.

When the container's processor use is at or above this share of its
quota, pages are read with the tiny model.

## Pictures and video

Thumbnails, picture editing and video poster frames.

### IMAGE_ENGINE

Default: empty (picture tools off).

The picture engine, `/usr/local/bin/hearth-image` in the image. Without
it, pictures show as the browser draws them, with no thumbnails and no
editing.

### IMAGE_WORKERS

Default: `4`. Allowed: 1 to 64.

Picture jobs at once (thumbnails, edits, batches). More wait their turn.

### IMAGE_THREADS

Default: `2`. Allowed: 1 to 16.

Processor cores one picture job may use.

### IMAGE_TIMEOUT_SECONDS

Default: `120`. Allowed: 5 to 3600.

The time limit of one picture job.

### IMAGE_MEMORY_MB

Default: `3072`. Allowed: 256 to 32768.

The memory limit of one picture job.

### IMAGE_MAX_MEGAPIXELS

Default: `100`. Allowed: 1 to 1000.

The largest picture read, checked from its header before it is decoded.

### IMAGE_MAX_INPUT_MB

Default: `256`. Allowed: 1 to 4096.

The largest picture file read, in megabytes.

### FFMPEG_PATH

Default: empty (no video thumbnails).

ffmpeg, for video poster frames and Talk's video stickers:
`/usr/local/bin/ffmpeg` in the image. It always runs inside the jail
program `hearth-jail`, which must sit beside Hearth's binary (the image
has it): no network, no file but the video it is given, at most 1 GB of
memory and 30 seconds a run. Hearth does not start with this set and the
jail missing, and never runs ffmpeg outside it. The jail lets ffmpeg
read no shared library, so it must be a static build, as the image's is.

A video on the server's own disk is handed to ffmpeg as it is. One on
other storage (S3, an external folder) or in a folder encrypted at rest
is copied into memory first, up to 512 MB; a larger one there gets no
poster frame.

## Typst

Typst documents (`.typ` files) open and preview in the browser without
any of these. The settings add Export PDF and packages.

### TYPST_ENGINE

Default: empty (no Export PDF).

The Typst compiler, `/usr/local/bin/typst` in the image. Every compile
runs inside the jail program `hearth-jail`, which must sit beside
Hearth's binary (the image has it); Hearth does not start without it.
Without the compiler, `.typ` files still open and preview in the
browser, with no Export PDF.

### TYPST_FONTS

Required with `TYPST_ENGINE`.

The bundled fonts: `/usr/local/share/typst/fonts` in the image.

### TYPST_WORKERS

Default: `2`. Allowed: 1 to 32.

Exports at once.

### TYPST_WAIT_SECONDS

Default: `10`. Allowed: 1 to 300.

How long an export waits for a free worker before it is refused as busy.

### TYPST_THREADS

Default: `2`. Allowed: 1 to 16.

Threads one export uses.

### TYPST_TIMEOUT_SECONDS

Default: `60`. Allowed: 5 to 600.

The time limit of one export.

### TYPST_MEMORY_MB

Default: `1536`. Allowed: 128 to 16384.

The memory limit of one export.

### TYPST_MAX_INPUT_MB

Default: `64`. Allowed: 1 to 1024.

The size limit of a document and the files it uses, together.

### TYPST_MAX_FILES

Default: `500`. Allowed: 1 to 10000.

How many files one document may use.

### TYPST_MAX_OUTPUT_MB

Default: `100`. Allowed: 1 to 2048.

The largest PDF an export may write.

### TYPST_PACKAGES

Default: empty (packages off).

The folder of Hearth's mirror of the Typst package registry.

### TYPST_PACKAGES_URL

Required with `TYPST_PACKAGES`.

The registry the mirror fetches from: `https://packages.typst.org`.

### TYPST_PACKAGE_MAX_MB

Default: `100`. Allowed: 1 to 1024.

The largest package archive fetched. Unpacked, a package may be four
times this size.

### TYPST_SHARED_FONTS

Default: empty (none).

A folder for fonts an admin adds for everyone's Typst documents.

## Office

See [Office](office.md).

### OFFICE_SHARED_DIR

Default: empty.

A folder shared with the Hearth Office container. Hearth writes the
editor's colour themes and extra fonts there.

### OFFICE_JWT_SECRET

Default: empty (Office files are not converted to PDF).

Hearth Office's JWT secret: the same value as the engine's own
`JWT_SECRET`, at least 32 characters. It signs Convert to PDF's requests
to the engine, and the save of an open document before it is sent. Without
it, Send in a document being edited says that the changes could not be
saved.

### SIGNER_URL

Default: empty (profiles are not signed).

The address of the profile signer, hearth-signer, on a network shared
with Hearth's web process only, such as `http://hearth-signer:8090`. Set
it together with SIGNER_SECRET_FILE. When it is set and the signer
refuses a profile or does not answer, the download fails; the profile is
never served unsigned then. See
[Signing the contacts and calendars profile](apps.md#signing-the-contacts-and-calendars-profile).

### SIGNER_SECRET_FILE

Default: empty.

A file holding the secret Hearth and the profile signer share, 32
characters or more. The signer reads the same file.

### LANGUAGETOOL_URL

Default: empty (no spelling and grammar check).

Your own LanguageTool server, such as `http://hearth-languagetool:8010`.
The Office editor's spelling and grammar add-in checks text through
Hearth with it.

## Copilot and search

See [Copilot and AI features](copilot.md) and [Search and text
recognition](search.md).

### LITELLM_URL

Default: empty (no models).

The LiteLLM proxy Hearth reaches its models through. It serves the
Copilot, the Office assistant, Dictate, read aloud and the search
index's search by meaning. Set it together with the key file.

### LITELLM_KEY_FILE

Required with `LITELLM_URL`.

A file holding Hearth's key for the proxy.

### QDRANT_URL

Default: empty (no search by meaning).

Hearth's own Qdrant, the vector store for search by meaning over files,
notes, mail and the rest. The embedding model is chosen in
Administration, Search index. Set it together with the key file.

### QDRANT_API_KEY_FILE

Required with `QDRANT_URL`.

A file holding Qdrant's API key.

## Reader and references

Translation in the Reader's Look up, and PubMed and Crossref for References.

### LIBRETRANSLATE_URL

Default: empty (phrases are not translated).

A LibreTranslate server for the reader's Look up, asked by Hearth from
the server, such as `http://libretranslate:5000`. Without it single
words still come from the dictionaries.

### NCBI_TOOL

Default: `hearth`.

The program name sent to NCBI with every PubMed request.

### NCBI_EMAIL

Default: empty.

A contact address sent to NCBI with PubMed requests. Use a role address,
not a person's.

### NCBI_API_KEY_FILE

Default: empty.

A file holding your NCBI API key. PubMed then allows 10 requests a
second instead of 3, for everyone who has not set a key of their own.

### CROSSREF_MAILTO

Default: empty.

A contact address sent to Crossref with DOI lookups, which puts them in
Crossref's faster pool. It is also sent to DataCite, Open Library and
OpenAlex in the requests' User-Agent, as Open Library asks of programs.
Use a role address, not a person's.

### OPENALEX_API_KEY_FILE

Default: empty.

A file holding an OpenAlex API key (free, from openalex.org). With it,
References looks up the DOI of a reference that comes without one by
its title. Without it no title lookups are made: OpenAlex allows only a
few requests a day without a key.

References are checked at their sources as they are added (DOIs at
Crossref and DataCite, PMIDs at PubMed, arXiv numbers at arXiv, ISBNs at
Open Library), with the settings above. A background job checks the
references stored before this and those whose source could not be
reached, asking again after 5 minutes, then waiting twice as long each
time, up to a day. Each service is paced at its published limit across
all of Hearth's instances.

When caching is enabled, Hearth can reuse the public paper details
it fetched for the abstracts on a PubMed results page. For up to
five minutes, the same member can save a result without fetching
those details again. The server keeps at most 32 pages of 256 KiB
each in memory. It checks the destination library on each save.

## Talk and calls

See [Talk and calls](calls.md). Phone dial-in has no settings here: its
numbers and the provider's addresses are set in Administration > Talk >
Phone dial-in ([Turning on dial-in](calls.md#turning-on-dial-in)).

### TALK

Default: `false`.

`true` turns Talk on. The app appears only then.

### TALK_SEALED_COPY_DEFAULT

Required with `TALK=true`.

`true` or `false`: whether new Talk accounts let Hearth keep a sealed
copy of their message key, so that signing in on any device opens their
messages, also after an admin resets their password. Each use of the
copy is recorded in the audit log.

### CALLS_LIVEKIT_URL

Default: empty (no calls).

Where browsers reach your LiveKit server, as a `wss://` address. With it,
the three settings below are required, and the camera, microphone and
screen sharing are allowed on Hearth's pages.

### CALLS_LIVEKIT_API_URL

Required with `CALLS_LIVEKIT_URL`.

Where Hearth reaches LiveKit's API (http or https), for example to take
someone out of a call.

### CALLS_LIVEKIT_KEY

Required with `CALLS_LIVEKIT_URL`.

The name of the API key LiveKit runs with (the name in `LIVEKIT_KEYS`).
The example settings in [Installing the LiveKit container](calls.md#installing-the-livekit-container)
name it `hearth-calls`.

### CALLS_LIVEKIT_SECRET

Required with `CALLS_LIVEKIT_URL`.

That key's secret, at least 32 characters. It signs room tokens and
LiveKit's webhooks to Hearth.

### CALLS_RECORDINGS_DIR

Default: empty (calls are not recorded).

The folder LiveKit's recorder writes recordings in, as an absolute path.
Hearth and the recorder must both have it at this path. With it, hosts
can record Talk's calls. It needs the four settings above. See
[Recording calls](calls.md#recording-calls).

### CALLS_RECORDINGS_MAX

Default: `1`.

How many calls can be recorded at the same time, 1 to 100. The recorder
needs processor time for each one.

### GIPHY_API_KEY

Default: empty (no GIFs).

A GIPHY API key for GIFs and stickers in Talk. Without it the switch in
Administration stays off. The browser searches GIPHY directly, as GIPHY
requires, so the key is given to signed-in browsers and the page allows
GIPHY's hosts. A beta key from developers.giphy.com allows 100 calls an
hour; a production key needs GIPHY's approval.

### TELEGRAM_BOT_TOKEN

Default: empty (no sticker packs from Telegram).

A Telegram bot's token, from @BotFather in Telegram. With it people can
add sticker packs from Telegram in Talk: the server reads a pack through
Telegram's Bot API and keeps its own converted copy. Without it no
import is offered. Only the server uses the token; it is never given to
a browser or an app. See [Sticker packs from Telegram](calls.md#sticker-packs-from-telegram).

### TELEGRAM_API_URL

Default: `https://api.telegram.org`

The Bot API server Hearth asks. Change it only when you run a Bot API
server of your own.

## Meeting accounts

Each service is off until you supply its own client ID and secret
file. Set both on every Hearth process. Use an HTTPS `PUBLIC_URL`.
For permissions, exact callback addresses and examples, see
[Setting up meeting services](meetings.md).

The meeting services below (the accounts, BigBlueButton, Jitsi Meet and plugNmeet)
can instead be entered in
[Administration > Meetings](meetings.md#setting-up-a-service-on-this-page),
which stores the secrets encrypted and applies them at the next start.
A service set here, in the environment, wins over one entered there.

### CONFERENCE_GOOGLE_CLIENT_ID

Default: empty.

The web application client ID for Google Meet.

### CONFERENCE_GOOGLE_CLIENT_SECRET_FILE

Required with `CONFERENCE_GOOGLE_CLIENT_ID`.

The path to the file containing that Google client's secret.

### CONFERENCE_ZOOM_CLIENT_ID

Default: empty.

The client ID for the user-managed Zoom app.

### CONFERENCE_ZOOM_CLIENT_SECRET_FILE

Required with `CONFERENCE_ZOOM_CLIENT_ID`.

The path to the file containing that Zoom client's secret.

### CONFERENCE_MICROSOFT_CLIENT_ID

Default: empty.

The Microsoft Entra application (client) ID for Teams.

### CONFERENCE_MICROSOFT_CLIENT_SECRET_FILE

Required with `CONFERENCE_MICROSOFT_CLIENT_ID`.

The path to the file containing the client secret's value. The secret
ID shown beside it in Microsoft Entra cannot be used as the value.

### CONFERENCE_WEBEX_CLIENT_ID

Default: empty.

The client ID of the Webex integration
([Webex](meetings.md#webex)).

### CONFERENCE_WEBEX_CLIENT_SECRET_FILE

Required with `CONFERENCE_WEBEX_CLIENT_ID`.

The path to the file containing that integration's client secret.

## Optional BigBlueButton connection

To schedule BigBlueButton meetings, enable [Talk](#talk) for the
invitation page and lobby. You can use BigBlueButton without LiveKit,
plugNmeet or individual meeting accounts.
See [Configuring BigBlueButton](meetings.md#configuring-bigbluebutton).

### BIGBLUEBUTTON_URL

Default: empty.

The HTTPS origin of a separate server, for example
`https://class.example.org`. Leave out `/bigbluebutton/api`, credentials,
query strings and fragments. Use a host name different from Hearth's,
even when the port differs.

### BIGBLUEBUTTON_SECRET_FILE

Required with `BIGBLUEBUTTON_URL`.

The path to the file containing the BigBlueButton server's shared API
secret. Keep it on the servers and rotate it on both together.

### BIGBLUEBUTTON_CA_FILE

Default: empty.

By default Hearth uses the system trust store. For a private authority,
set the path to one or more PEM CA certificates, without private keys.
They replace the system trust store for this connection alone. Browsers
need to trust the server too.

### BIGBLUEBUTTON_JOIN_HOSTS

Default: empty.

Only for several servers behind Scalelite (see
[Several servers with Scalelite](meetings.md#several-servers-with-scalelite)).
The names of the servers people may be sent on to when they join, separated
by commas: `bbb1.example.org, bbb2.example.org`. `*.class.example.org`
stands for every name below `class.example.org`. Add the port to a name
that does not use 443. Hearth's own name is never accepted. Left empty,
people join on the address in `BIGBLUEBUTTON_URL` and nowhere else.

### BIGBLUEBUTTON_RECORDING

Default: `false`.

Set `true` once the server records and makes the `video` format (see
[Recording BigBlueButton meetings](meetings.md#recording-bigbluebutton-meetings)).
Organisers can then allow recording per meeting and per booking type;
both stay off until they do. Finished recordings are saved to the
organiser's Files under Recordings and deleted on the meeting server.
Turning it off stops organisers allowing it; recordings made are still
fetched.

## Optional Jitsi Meet connection

To schedule Jitsi Meet meetings, enable [Talk](#talk) for the
invitation page and lobby. See
[Configuring Jitsi Meet](meetings.md#configuring-jitsi-meet).

### JITSI_URL

Default: empty.

The HTTPS origin of the Jitsi Meet server, for example
`https://meet.example.org`, without a path, credentials or query
string. `https://meet.jit.si` works but is a public server.

### JITSI_APP_ID

Default: empty.

The server's token app ID (`JWT_APP_ID`), one word. Set it together
with `JITSI_APP_SECRET_FILE`, or leave both empty for a server without
token authentication.

### JITSI_APP_SECRET_FILE

Default: empty.

The path to the file containing the server's token secret
(`JWT_APP_SECRET`), at least 32 bytes. Hearth signs each person's join
token with it and never shows or logs it.

### JITSI_APP_SECRET

Default: empty.

Refused: give the secret in a file with `JITSI_APP_SECRET_FILE`.

## Optional plugNmeet connection

See [Configuring plugNmeet](meetings.md#configuring-plugnmeet) for
installation and checks. Leave the settings empty to keep the
connector off. With Talk enabled,
set the URL and both credential files to offer plugNmeet in Calendar
and Appointments. Set up the provider's
[signed notifications](api.md#plugnmeet-notifications) to report when
a session ends.

Hearth checks the invitation and lobby before opening the provider.
The organiser moderates the meeting. Each room allows up to 100 people.
Talk calls keep their own settings. Changing the provider connection
can make existing invitations unavailable. Finish or cancel outstanding
meetings before changing the connection.

### PLUGNMEET_URL

Default: empty.

Use the HTTPS origin of a separate host, such as
`https://meet.example.org`. Leave out paths, credentials, query strings
and fragments. Use a different host from Hearth even on another port.

### PLUGNMEET_API_KEY_FILE

Required with `PLUGNMEET_URL`.

The path to a file containing the plugNmeet API key. Keep it on the
server. Use a dedicated API account for this installation.

### PLUGNMEET_API_SECRET_FILE

Required with `PLUGNMEET_URL`.

The path to a file holding the corresponding API secret, at least
32 bytes. Keep the same secret on Hearth and plugNmeet. Rotate it
together on both servers.

### PLUGNMEET_CA_FILE

Default: empty.

Leave this empty to use the system trust store. If the meeting server
uses a private certificate authority, supply the path to a PEM file
containing its CA certificates. This file replaces the system trust
store only for the plugNmeet connection. Keep private keys out of the
file. Visitors' browsers also need to trust the meeting server.

### PLUGNMEET_RECORDING

Default: `false`.

Set `true` once the meeting server runs plugNmeet's recorder (see
[Recording plugNmeet meetings](meetings.md#recording-plugnmeet-meetings)).
Organisers can then allow recording per meeting and per booking type;
both stay off until they do. Finished recordings are saved to the
organiser's Files under Recordings and deleted on the meeting server.
Turning it off stops organisers allowing it; meetings that already
allow it keep it until changed, and recordings made are still fetched.

## Passwords

See [Passwords](passwords.md).

### VAULTWARDEN_URL

Default: empty (Passwords off).

Vaultwarden's address as Hearth reaches it on the internal network, such
as `http://hearth-vaultwarden`. Set it with the two settings below.

### VAULTWARDEN_ADMIN_TOKEN_FILE

Required with `VAULTWARDEN_URL`.

A file holding Vaultwarden's admin token in plain text, at least 32
characters. Vaultwarden itself keeps only its hash.

### VAULTWARDEN_EMAIL_DOMAIN

Required with `VAULTWARDEN_URL`.

The domain of vault sign-in names, which are `<username>@<domain>`. No
mail is sent to these addresses.

### VAULTWARDEN_PUBLIC_URL

Default: empty (vaults reached through Hearth only).

Where Bitwarden's apps and browser extensions reach the same server, as
an https address. It is shown in the Passwords settings.

## Photos

The index behind Photos and a folder's Timeline view in Files: each picture's date, shape and
small copies, made in the background.

### PHOTOS

Default: `on`.

`on` or `off`: Photos, the Timeline view and their index.

### PHOTOS_RATE_DAY

Default: `60`. Allowed: 0 to 100000.

How many background photo jobs each Photos lane may start a minute by
day. What someone is looking at is never held back.

### PHOTOS_RATE_NIGHT

Default: `600`. Allowed: 0 to 100000.

The same, during the night window (`JOBS_NIGHT_HOURS`).

## Deploys and open pages

The web app's code is fetched in parts, each a file named after its
contents. A page that was open before a deploy goes on asking for the
files of the release it came from, which the new release does not have.
Hearth keeps them.

### WEB_ASSETS_DIR

Default: empty (nothing is kept).

A folder where each release's web files are copied at start, and from
which the server answers for whatever file its own release lacks. It
must outlive the container (a volume) and be writable by the server;
with several web instances, all of them mount the same one, so that
during a rollout a page from one release is answered by an instance of
the other. The Compose file sets it to a named volume, `web-assets`; the
Helm chart sets it when `webAssets.claimName` names a claim.

A folder that cannot be written stops the server at start, with the
reason. It needs no backup: a start fills it again.

Without it, a page that asks for a file that is gone loads itself
again, once, at the same address, and carries on in the new release.

### WEB_ASSETS_DAYS

Default: `14`. Allowed: 1 to 3650.

How long a file is kept after the last day a running release had it.

### WEB_ASSETS_MB

Default: `1024`. Allowed: 16 to 1048576.

The folder's size. Past it the oldest files of earlier releases are
removed first; the running release's own never are.

## Immich

People connect their own Immich in Settings, Immich, with their own API
key; the address offered to them is set in Administration, Immich (or
with `hearth immich default URL`). Photos then shows their Immich beside
the pictures in Files. Its photos are read live, through Hearth, with each
person's own key: nothing is copied or indexed.

### IMMICH_CACHE_DIR

Default: empty (no disk cache; browsers still keep the pictures).

A folder where the web server keeps the thumbnails it fetched from
people's Immich for Photos and the picker. It can be emptied at any time.

### IMMICH_CACHE_MB

Default: `512`. Allowed: 16 to 1048576.

The most the picture cache holds; the least recently used go first.

## Phone and desktop apps

See [Native apps and push notifications](apps.md).

### PUSH_APNS_KEY_FILE

Default: empty (no iPhone push).

Apple's push service: a file holding the team's `.p8` key. Set the four
`PUSH_APNS_*` settings together or not at all.

### PUSH_APNS_KEY_ID

Required with `PUSH_APNS_KEY_FILE`.

That key's ID.

### PUSH_APNS_TEAM_ID

Required with `PUSH_APNS_KEY_FILE`.

The Apple developer team ID.

### PUSH_APNS_TOPIC

Required with `PUSH_APNS_KEY_FILE`.

The app's bundle ID.

### PUSH_APNS_VOIP_TOPIC

Default: empty (calls do not ring a closed iPhone).

Hearth Talk's VoIP topic: its bundle ID followed by `.voip`. Needs the
other `PUSH_APNS_*` settings.

### PUSH_FCM_SERVICE_ACCOUNT_FILE

Default: empty (no Android push).

A Google service account's JSON key for Firebase Cloud Messaging.

### PUSH_WEB_VAPID_PUBLIC_KEY

Default: empty (no browser notifications).

Browsers' Web Push: the public half of a P-256 key pair, base64url. Set
the three `PUSH_WEB_VAPID_*` settings together or not at all.

To make the pair with OpenSSL, make the key once and keep `vapid.pem`
with your other secrets:

```sh
openssl ecparam -name prime256v1 -genkey -noout -out vapid.pem
```

The public key, for `PUSH_WEB_VAPID_PUBLIC_KEY`:

```sh
openssl ec -in vapid.pem -pubout -outform DER | tail -c 65 | base64 | tr '/+' '_-' | tr -d '=\n'
```

The private key, for `PUSH_WEB_VAPID_PRIVATE_KEY`:

```sh
openssl ec -in vapid.pem -outform DER | head -c 39 | tail -c 32 | base64 | tr '/+' '_-' | tr -d '=\n'
```

### PUSH_WEB_VAPID_PRIVATE_KEY

Required with `PUSH_WEB_VAPID_PUBLIC_KEY`.

The private half of that pair, base64url.

### PUSH_WEB_VAPID_SUBJECT

Required with `PUSH_WEB_VAPID_PUBLIC_KEY`.

A `mailto:` or `https:` address the browsers' push services can reach
the sender at.

### PUSH_WEB_TEST_SERVICE

Default: empty. For tests only.

An http origin the browser tests' stand-in push service listens on,
allowed beside the browsers' own push services. Needs the three
`PUSH_WEB_VAPID_*` settings.

### NATIVE_MIN_BUILD_IOS

Default: `0`. Allowed: 0 to 2147483647.

The oldest build of the iPhone and iPad app the API still serves. An
older one is told to update (HTTP 426, `app_update_required`). 0 allows
any.

### NATIVE_MIN_BUILD_MACOS

Default: `0`. Allowed: 0 to 2147483647.

The same for the Mac app.

### NATIVE_MIN_BUILD_ANDROID

Default: `0`. Allowed: 0 to 2147483647.

The same for the Android app.

### APP_RELEASES_DIR

Default: empty (no builds served).

An absolute path to the folder of Hearth's own app builds (`index.json`,
the signed manifests and the builds), mounted read-only. See
[Native apps](apps.md#distributing-the-apps).

## Background jobs

When background work waits for the server to be less busy.

### JOBS_PAUSE_MEMORY_PERCENT

Default: `80`. Allowed: 10 to 100.

Background work waits while the server's memory is at least this busy.

### JOBS_PAUSE_CPU_PERCENT

Default: `90`. Allowed: 10 to 100.

Background work waits while the server's processors are at least this
busy.

### JOBS_NIGHT_HOURS

Default: `01:00-07:00`.

The night window, as `HH:MM-HH:MM`, when heavier background work runs
faster. `off`: no night window.

### JOBS_TIME_ZONE

Default: `UTC`.

The time zone of the night window and of the backup schedule, as an IANA
name such as `Europe/Berlin`.

## Backups

See [Backups and restore](backups.md).

### BACKUP_RESTIC

Default: empty (Hearth's own backup off).

The restic program: `/usr/local/bin/restic` in the image.

### BACKUP_WORK_DIR

Required with `BACKUP_RESTIC`.

A folder on disk for restic's cache, a restore's staging and, while a
backup goes to several places, a compressed copy of the database.

### BACKUP_LOCAL_ROOTS

Default: empty (no local folders).

Folders on this server, comma-separated, that a backup may be written
to. Other places (S3, SFTP and the like) are set in Administration,
Backups.

### BACKUP_VAULTWARDEN_DIR

Default: empty.

Vaultwarden's data folder (read-only is enough), so the vaults are part
of the backup.

### BACKUP_MAIL_DATABASE_URL_FILE

Default: empty.

A file holding the address of Hearth Mail's database, as a role that may
only read it: `postgres://hearth_backup:<password>@mail-postgres:5432/hearth_mail`.
Administration > Backups then backs up the mail too ([Backing up the
mail](mail-server.md#backing-up-the-mail)).

### BACKUP_THREADS

Default: `2`. Allowed: 1 to 16.

Processor cores restic may use.

### BACKUP_TEST_DATABASE_URL

Default: empty (a database is made and dropped beside the main one).

An empty Postgres database for the weekly restore test, which empties it
again afterwards. One that holds other tables is refused. Without it,
Hearth makes and drops one next to `DATABASE_URL`'s, which needs the
CREATEDB right.

## Error reports

Sending errors to a Sentry-compatible service ([Monitoring](monitoring.md#sending-error-reports)).

### ERROR_REPORTS_SERVER_DSN

Default: empty (off).

A Sentry-compatible project key (GlitchTip or Sentry) for the server's
errors.

### ERROR_REPORTS_WEB_DSN

Default: empty (off).

The same for errors in the web app.

### ERROR_REPORTS_ENVIRONMENT

Default: `production`.

The environment name attached to reports.

## OpenTelemetry

Sending logs, errors, metrics and timelines to an OpenTelemetry receiver
([Monitoring](monitoring.md#sending-everything-to-an-opentelemetry-receiver)).
OpenTelemetry's other variables work as its documentation says, among them
`OTEL_EXPORTER_OTLP_HEADERS` (a key the receiver asks for),
`OTEL_SERVICE_NAME`, `OTEL_RESOURCE_ATTRIBUTES`, `OTEL_TRACES_SAMPLER`,
`OTEL_METRIC_EXPORT_INTERVAL` and the batch sizes (`OTEL_BSP_` and
`OTEL_BLRP_`). The certificate variables and
`OTEL_EXPORTER_OTLP_TIMEOUT` have no effect.

### OTEL_EXPORTER_OTLP_ENDPOINT

Default: empty (off).

The receiver's OTLP/HTTP address, for example `http://collector:4318`.
Hearth adds `/v1/traces`, `/v1/logs` and `/v1/metrics`.

### OTEL_EXPORTER_OTLP_TRACES_ENDPOINT

Default: empty.

The full address for timelines, used as it is, for example
`https://collector.example.org/otlp/v1/traces`. It takes the place of
`OTEL_EXPORTER_OTLP_ENDPOINT` for them.

### OTEL_EXPORTER_OTLP_LOGS_ENDPOINT

Default: empty.

The full address for logs and errors, used as it is, for example
`http://loki:3100/otlp/v1/logs`. It takes the place of
`OTEL_EXPORTER_OTLP_ENDPOINT` for them.

### OTEL_EXPORTER_OTLP_METRICS_ENDPOINT

Default: empty.

The full address for metrics, used as it is, for example
`http://prometheus:9090/api/v1/otlp/v1/metrics`. It takes the place of
`OTEL_EXPORTER_OTLP_ENDPOINT` for them.

### OTEL_TRACES_EXPORTER

Default: `otlp`.

`none` sends no timelines.

### OTEL_LOGS_EXPORTER

Default: `otlp`.

`none` sends no logs and errors.

### OTEL_METRICS_EXPORTER

Default: `otlp`.

`none` sends no metrics.

## Test switches

These let Hearth reach private and loopback addresses, which it refuses
in normal use so that nobody can make the server fetch from your
internal network.

> Warning: Use these switches only for tests on one machine. On a real
> server they let people make Hearth fetch from your internal network.

### FILES_LINK_ALLOW_PRIVATE

Default: `false`.

Let Upload from link fetch from private and loopback addresses. For
tests on one machine only.

### EXTERNAL_OWN_ALLOW_PRIVATE

Default: `false`.

Let people's own external storage and personal backup targets be on
private addresses. Without it only an admin's mounts reach your network.

### NOTES_CLIP_ALLOW_PRIVATE

Default: `false`.

Let the web clipper fetch pictures, and Save a web page in Notes fetch
pages, from private and loopback addresses. For tests on one machine only.

### COPILOT_WEB_ALLOW_PRIVATE

Default: `false`.

Let the Copilot read web pages on private and loopback addresses. For
tests on one machine only.

### MAIL_ALLOW_PRIVATE_SERVERS

Default: `false`.

Let mailboxes live on private and loopback addresses. For tests on one
machine only.

### FEDERATION_ALLOW_INSECURE

Default: `false`.

Let sharing with other servers use http and private addresses. For
tests on one machine only.

## Deployment variables

These are read by the compose file, not by Hearth.

### POSTGRES_PASSWORD

The password of Hearth's Postgres user, used to build `DATABASE_URL`.

### VALKEY_PASSWORD

Valkey's password (`requirepass`), used to build `VALKEY_URL`.

### REVISION

The commit the image was built from, passed as a build argument. Hearth
names the build with it in error reports and on `/healthz`.
