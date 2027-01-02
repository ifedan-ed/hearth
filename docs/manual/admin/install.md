# Installing and updating

Hearth is one Go program, `hearth`, shipped as a container image. It
keeps its data in Postgres, its sessions and live events in Valkey, and
files on disk or in an S3 bucket. Everything else (the office editor,
the virus scanner, search by meaning, calls, the password vault) is an
optional service beside it.

These steps use Docker Compose on one Linux server. For Kubernetes, see
[Installing on Kubernetes](#installing-on-kubernetes) at the end.

This page covers:

- the requirements;
- building the image and preparing the folder;
- the compose file and starting Hearth;
- configuring a reverse proxy (any will do; examples for Caddy, Traefik and nginx);
- updating Hearth;
- installing on Kubernetes.

## Checking the requirements

For Hearth with the core services only, start with:

- 2 processor cores and 4 GB of memory for Hearth, plus 2 GB for
  Postgres (the reference deployment gives Hearth 8 cores and 16 GB);
- disk for the files, plus about 20% for versions and trash. It must tell
  capital and small letters apart in file names, as the usual Linux disks
  do ([Storage](storage.md));
- Docker Engine 24 or later with the Compose plugin;
- a domain name for Hearth and a reverse proxy that gets certificates
  for it (examples below).

What such a server can do, and what calls and Office need as more people
use them, is under [Performance and sizing](performance.md).

Each optional service adds to that:

| Service | What it gives | Memory |
| --- | --- | --- |
| A jobs container | background work kept apart from people's requests | 6 GB |
| Hearth Office | editing Word, Excel and PowerPoint files; converting them to PDF | 4 GB |
| ClamAV | the virus scan on upload | 5 GB |
| Qdrant | search by meaning (needs a model through LiteLLM) | 1 GB |
| LanguageTool | spelling and grammar in Office | 1.5 GB |
| Vaultwarden | Passwords | 256 MB |
| LiveKit | calls in Talk | 1 GB |
| LiveKit SIP and the dial-in agent | phone dial-in to meetings | 30 MB idle |

> Note: Hearth is tested with Postgres 18 and Valkey 9. Postgres needs
> the `pg_trgm` extension available (it is part of the standard images).

## Building the image

For the published image, follow the [quick start](quick-start.md).
The steps below build the same image from source. The build compiles the
web app, the Go server and the helper engines (PDF, pictures, text
recognition, Typst), so the first build takes a long time and about
30 GB of disk; later builds reuse Docker's caches.

```sh
git clone --depth 1 https://github.com/ifedan-ed/hearth.git
cd hearth
scripts/ci/engine-commit.sh . HEAD:.engine/pdfcraft
docker build --build-context pdfcraft-git=.git \
  --build-arg REVISION=$(git rev-parse --short HEAD) -t hearth:local .
```

The third command makes the commit of the PDF engine that the build asks
for, from its files in `.engine/pdfcraft`.

The build checks the first page's size budget and fails rather than
produce a slow image. Base images are pinned by digest, so two builds of
the same commit give the same result.

## Preparing the folder

Make a folder for the deployment, for example `/srv/hearth`, with this
layout:

```
/srv/hearth/
  docker-compose.yml
  .env
  postgres/postgresql.conf
  secrets/master.key
  data/files/
  data/sync-lineage/
```

1. From the deployment folder, copy the PostgreSQL settings from your
   Hearth checkout. Replace `/path/to/hearth` with its location. The
   PostgreSQL process in the container needs to read this file.

   ```sh
   install -d -m 755 postgres
   install -m 644 /path/to/hearth/deploy/postgres/postgresql.conf postgres/postgresql.conf
   ```

   These settings assume 2 GB for PostgreSQL. Raise `shared_buffers`
   and `effective_cache_size` if you give it more memory.

2. Make the master key. It seals secrets in the database (two-factor
   secrets, external storage passwords, encryption keys).

   ```sh
   mkdir -p secrets data/files data/sync-lineage
   (umask 077 && set -C && openssl rand -hex 32 > secrets/master.key)
   ```

3. Give the data folders to the user the container runs as (65532):

   ```sh
   sudo chown -R 65532:65532 data/files data/sync-lineage secrets/master.key
   sudo chmod 700 data/sync-lineage
   ```

> Warning: Keep a copy of the master key somewhere safe, apart from the
> server. Without it the secrets it seals cannot be read again
> ([Encryption and the master key](encryption.md)).

> Warning: `data/sync-lineage` must stay out of your backups and must
> never be restored. Hearth uses it to notice that the database was put
> back from a backup, and then tells every sync app to compare its
> folders again ([Backups and restore](backups.md)).

## Writing the compose file

This is a working starting point with Hearth, its Postgres and its
Valkey. Replace `hearth.example.org` with your address.

```yaml
name: hearth

services:
  hearth:
    image: hearth:local
    restart: unless-stopped
    env_file: .env
    environment:
      PUBLIC_URL: https://hearth.example.org
      DATABASE_URL: postgres://hearth:${POSTGRES_PASSWORD}@hearth-postgres:5432/hearth?sslmode=disable
      VALKEY_URL: redis://default:${VALKEY_PASSWORD}@hearth-valkey:6379/0
      MASTER_KEY_FILE: /run/hearth/master.key
      STORAGE: local
      STORAGE_DIR: /data/files
      SYNC_LINEAGE_DIR: /data/sync-lineage
      # The gateway of the network below: the proxy's connections
      # arrive from it.
      TRUSTED_PROXIES: 172.31.184.1
      # The engines inside the image.
      FFMPEG_PATH: /usr/local/bin/ffmpeg
      PDF_ENGINE: /usr/local/bin/hearth-pdf
      PDF_FONTS_DIR: /usr/local/share/typst/fonts
      IMAGE_ENGINE: /usr/local/bin/hearth-image
      OCR_HELPER: /usr/local/bin/hearth-ocr
      OCR_MODELS_DIR: /usr/local/share/hearth-ocr/models
      TYPST_ENGINE: /usr/local/bin/typst
      TYPST_FONTS: /usr/local/share/typst/fonts
      # Large temporary files on disk, in the volume below.
      SCRATCH_DIR: /data/scratch
      # The web app's files of this and earlier releases, for pages left open.
      WEB_ASSETS_DIR: /data/web-assets
    volumes:
      - ./data/files:/data/files
      - ./data/sync-lineage:/data/sync-lineage
      - scratch:/data/scratch
      - web-assets:/data/web-assets
      - ./secrets/master.key:/run/hearth/master.key:ro
    ports:
      - 127.0.0.1:8080:8080
    depends_on:
      hearth-postgres:
        condition: service_healthy
      hearth-valkey:
        condition: service_healthy
    healthcheck:
      test: ["CMD", "/hearth", "healthcheck"]
      interval: 30s
      timeout: 5s
      retries: 3
      start_period: 180s
    mem_limit: 4g
    # A read-only image, a small /tmp in memory (large files go to
    # SCRATCH_DIR), no capabilities, and a stop longer than
    # SHUTDOWN_SECONDS (30) plus the stop's own 36 seconds.
    read_only: true
    tmpfs:
      - /tmp:size=256m,mode=1777
    cap_drop: [ALL]
    security_opt:
      - no-new-privileges:true
    stop_grace_period: 80s

  hearth-postgres:
    image: postgres:18-alpine
    restart: unless-stopped
    command: ["postgres", "-c", "config_file=/etc/postgresql/postgresql.conf"]
    environment:
      POSTGRES_USER: hearth
      POSTGRES_DB: hearth
      POSTGRES_PASSWORD: ${POSTGRES_PASSWORD:?set POSTGRES_PASSWORD in .env}
    volumes:
      - ./data/postgres:/var/lib/postgresql
      - ./postgres:/etc/postgresql:ro
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U hearth -d hearth"]
      interval: 10s
      retries: 10
    shm_size: 256m
    stop_grace_period: 60s
    mem_limit: 2g

  hearth-valkey:
    image: valkey/valkey:9-alpine
    restart: unless-stopped
    command: ["sh", "-c", "exec docker-entrypoint.sh valkey-server --requirepass \"$$VALKEY_PASSWORD\" --appendonly yes --save '' --maxmemory 256mb --maxmemory-policy noeviction"]
    environment:
      VALKEY_PASSWORD: ${VALKEY_PASSWORD:?set VALKEY_PASSWORD in .env}
    volumes:
      - ./data/valkey:/data
    healthcheck:
      test: ["CMD-SHELL", "REDISCLI_AUTH=\"$$VALKEY_PASSWORD\" valkey-cli --user default ping | grep -qx PONG"]
      interval: 10s
      retries: 10
    # Leave room for buffers and rewriting the append-only file.
    mem_limit: 512m

volumes:
  scratch:
  web-assets:

networks:
  default:
    ipam:
      config:
        - subnet: 172.31.184.0/24
          gateway: 172.31.184.1
```

Pin the Postgres and Valkey images to exact versions (or digests) once
you have chosen them, so an update is always a decision you make.

Create `.env` beside the compose file on the first installation.
Keep the existing passwords on an upgrade.

```sh
(
  umask 077
  set -eC
  {
    printf 'POSTGRES_PASSWORD='
    openssl rand -hex 24
    printf 'VALKEY_PASSWORD='
    openssl rand -hex 32
  } > .env
)
```

Every other setting is described in the
[configuration reference](configuration.md).

> Note: A wrong value stops Hearth at start with every mistake listed at
> once, so you can fix them in one go.

## Starting Hearth

1. Start the services:

   ```sh
   docker compose config --quiet
   docker compose up -d --wait
   ```

   Hearth applies its database migrations before it starts serving.

2. Check that it is ready:

   ```sh
   curl -fsS --retry 60 --retry-connrefused --retry-delay 2 http://127.0.0.1:8080/readyz
   ```

   `/healthz` answers as soon as the process runs; `/readyz` answers
   only when Postgres, Valkey, the file store and the event stream all
   work.

3. Save a strong password in your password manager. Place just that
   password in a new file named `admin-password.txt` with mode `600`
   in the deployment folder. Replace the email address with yours.
   Hearth reads the password from standard input.

   ```sh
   docker compose exec -T hearth /hearth user create \
     --username admin --email admin@example.org --admin < admin-password.txt &&
     rm admin-password.txt
   ```

4. Open `https://hearth.example.org` (after setting up the proxy below)
   and sign in. Go to Administration to invite people, set up sign-in
   and choose the security policies.

## Running background work apart

On a server with more than a handful of people, run two containers of
the same image: one answers people (`HEARTH_ROLE=web`), the other does
every background job (`HEARTH_ROLE=jobs`): indexing, previews made
ahead, text recognition, imports, backups and timed jobs. Give the
jobs container its own memory limit and a lower processor weight, so
heavy work never slows the web pages.

Give the two processes separate temporary folders. Each cleans its
own `SCRATCH_DIR` at startup. The image provides `web` and `jobs`
under `/data/scratch`. Keep the same meeting settings, credentials
and certificate mounts on both services.

With the compose file of the quick start, change these lines of the
`hearth` service. `&volumes` names its list, so the jobs container can
use the same one:

```yaml
    environment:
      <<: *env
      HEARTH_ROLE: web
      SCRATCH_DIR: /data/scratch/web
    volumes: &volumes
      # the lines that are there
```

Then add the second service after it:

```yaml
  hearth-jobs:
    image: ghcr.io/ifedan-ed/hearth:${HEARTH_TAG:?set HEARTH_TAG in .env}
    restart: unless-stopped
    env_file: .env
    environment:
      <<: *env
      HEARTH_ROLE: jobs
      SCRATCH_DIR: /data/scratch/jobs
    volumes: *volumes
    depends_on:
      hearth: { condition: service_healthy }
    cpu_shares: 256
    mem_limit: 6g
    read_only: true
    tmpfs:
      - /tmp:size=256m,mode=1777
    cap_drop: [ALL]
    security_opt:
      - no-new-privileges:true
    stop_grace_period: 80s
```

If `hearth` is on another network for a service it uses, such as
`proofing` for LanguageTool, put `hearth-jobs` on it too. The jobs
container serves only `/healthz` and `/readyz` on its `LISTEN` address and
needs no port on the host. On an upgrade, recreate both: `docker compose
up -d --wait hearth hearth-jobs`.

## Configuring the reverse proxy

Hearth listens on plain HTTP and expects a proxy in front for HTTPS.
Whatever proxy you use, it must:

- pass the live event stream (`text/event-stream`) without buffering;
- allow request bodies of any size (uploads are sent in chunks, but a
  WebDAV client may send a whole file at once);
- allow long requests (an hour), for large downloads and the event
  stream;
- set `X-Forwarded-For` from the real client. Hearth believes the header
  only from the addresses in `TRUSTED_PROXIES`. Without that setting,
  every visitor looks like the proxy: the sign-in limit per network,
  the audit log and the signing trail all record the wrong address;
- pass the `Authorization` request header and the `WWW-Authenticate`
  response header through unchanged, and never answer a `401` itself:
  [Kerberos sign-in](signin.md#signing-in-with-kerberos) is an exchange
  of the two. The configurations below do.

When the proxy runs on the Docker host, its connections come from the
gateway of the Docker network Hearth is on (`172.31.184.1` in the
example). If the container is on several networks, list every gateway.

### Keeping sign-in addresses private

Use [Hearth's request log](monitoring.md#reading-the-logs) for
troubleshooting. It records the route, result, duration and a request
ID. Most installations can leave the proxy's access log off.

A booking management link can let the holder change or cancel an
appointment. A meeting link can grant entry to the lobby. A sign-in
callback can carry a temporary code. Keep the entire address out of
proxy logs, including its path. Removing only the query is insufficient.

The examples below also protect proxy errors. Check any other
load balancer, ingress, host, log collector or debugging tool in front
of Hearth. Keep headers such as `Referer`, `Location`, cookies, tokens
and request bodies out of logs. Forward the original request to Hearth
over a trusted connection. Always share the HTTPS address.

To check the setup, use a test server and an invented link such as
`/p/booking/example-private-check`. Try a successful request, a
redirect and an unavailable test backend. Search all log destinations
for the test marker. Avoid putting a real invitation in this check.
Changing the configuration affects future records. Check existing
logs and their retention separately.

### Configuring Caddy

The example leaves access logging off. Its global
[log filter](https://caddyserver.com/docs/caddyfile/directives/log#filter)
also removes URLs and headers from proxy errors. Merge the global
block with any existing options at the top of your Caddyfile
(`/etc/caddy/Caddyfile` when Caddy came from a package).
It affects every site using that default logger. It works with Caddy 2.6
and later; Debian's and Ubuntu's own packages will do.

```
{
	log default {
		format filter {
			wrap json
			fields {
				request>uri delete
				request>headers delete
				resp_headers delete
			}
		}
	}
}

http://hearth.example.org {
	redir https://hearth.example.org/ 303
}

hearth.example.org {
	encode zstd gzip
	reverse_proxy 127.0.0.1:8080
}
```

If you also want a proxy access log, add this block inside the HTTPS
site. It keeps the method, status, duration and size. Apply the same
filter to any other log destination that receives these requests.

```
log {
	format filter {
		wrap json
		fields {
			request>uri delete
			request>headers delete
			resp_headers delete
		}
	}
}
```

Check the file, then load it:

```sh
caddy validate --config /etc/caddy/Caddyfile
sudo systemctl reload caddy
```

Caddy needs ports 80 and 443 for itself. If another program holds one of
them, the reload can wait without an answer or an error. Stop it with
Ctrl+C and see which program it is:

```sh
sudo ss -ltnp 'sport = :80 or sport = :443'
```

Once the port is free, run `sudo systemctl restart caddy`.

Caddy gets the certificate, flushes the event stream as it comes and
sets `X-Forwarded-For` itself. `encode` compresses pages and API answers.
Files being saved and ranged requests come with `Cache-Control:
no-transform`, which `encode` respects, so they keep their length and
their ranges.

Large uploads work, with one limit that has no setting: over HTTP/2,
Caddy lets each upload stream send 1 MiB per round trip. Near the server
that is full speed; from far away it is the ceiling (about 7 MB/s at
150 ms from the server). nginx has no such ceiling (see below).

### Configuring Traefik

With Traefik in Docker, label the `hearth` service and put it on
Traefik's network (then list that network's gateway, or Traefik's
address, in `TRUSTED_PROXIES`):

```yaml
    labels:
      traefik.enable: "true"
      traefik.http.routers.hearth.rule: Host(`hearth.example.org`)
      traefik.http.routers.hearth.entrypoints: websecure
      traefik.http.routers.hearth.tls.certresolver: letsencrypt
      traefik.http.routers.hearth.observability.accesslogs: "false"
      traefik.http.services.hearth.loadbalancer.server.port: "8080"
      traefik.http.middlewares.hearth-private.headers.customrequestheaders.Referer: ""
      traefik.http.middlewares.hearth-private.headers.customresponseheaders.Referrer-Policy: no-referrer
      traefik.http.middlewares.hearth-compress.compress: "true"
      traefik.http.routers.hearth.middlewares: hearth-private,hearth-compress
```

Use a release with [per-router logging](https://doc.traefik.io/traefik/reference/routing-configuration/http/routing/observability/).
Keep the privacy middleware and access log setting on every Hearth
router, including the download routes below. Protect
[process logs](https://doc.traefik.io/traefik/reference/install-configuration/observability/logs-and-accesslogs/)
separately. This example uses a dedicated Linux proxy and discards its
process log. On a shared proxy, arrange filtering before storage and
check each output instead.

Traefik streams responses and sets no body limit by default. Raise the
entry point's timeouts for long uploads.

```yaml
# traefik.yml for a proxy dedicated to Hearth
log:
  filePath: /dev/null
entryPoints:
  websecure:
    address: ":443"
    transport:
      respondingTimeouts:
        readTimeout: 3600s
        writeTimeout: 3600s
        idleTimeout: 3600s
```

Traefik's compress middleware does not read `Cache-Control:
no-transform`, so it compresses files being saved and ranged answers
too, and a saved file then loses its length and cannot resume. Give
`/api/v1/files/content` and `/api/v1/public/<token>/content` a router of
their own without `hearth-compress`. Over HTTP/2, Traefik has the same
1 MiB-per-round-trip upload limit as Caddy, with no setting.

### Configuring nginx

Put these directives inside `http`. This example keeps a
[status log](https://nginx.org/en/docs/http/ngx_http_log_module.html#access_log)
for the HTTPS host. It skips callbacks and discards raw
[error logs](https://nginx.org/en/docs/ngx_core_module.html#error_log)
on the two Hearth hosts. If you need errors, use a filter that removes
request details before writing them anywhere.

```nginx
log_format hearth_status '$time_iso8601 $status $body_bytes_sent $request_time';

# The live event stream and Talk use WebSockets on some paths.
map $http_upgrade $connection_upgrade {
    ""      "";
    default upgrade;
}
# A file being saved (download=true) or fetched in ranges must not be
# compressed on the way: compressed, it loses its size and cannot resume.
map "$arg_download:$http_range" $hearth_as_it_is {
    default 0;
    "~*^(1|t|true):" 1;
    "~^[^:]*:." 1;
}

server {
    listen 443 ssl http2;
    server_name hearth.example.org;
    access_log /var/log/nginx/hearth.access.log hearth_status;
    error_log /dev/null;

    ssl_certificate     /etc/letsencrypt/live/hearth.example.org/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/hearth.example.org/privkey.pem;

    # Uploads: no size limit, sent on to Hearth as they arrive, and a
    # large HTTP/2 window (see below).
    client_max_body_size 0;
    proxy_request_buffering off;
    http2_body_preread_size 16m;
    client_body_buffer_size 16m;
    client_body_timeout 3600s;

    # Answers passed on as they come (the event stream, downloads).
    proxy_buffering off;
    proxy_read_timeout 3600s;
    proxy_send_timeout 3600s;

    gzip on;
    gzip_types text/css text/plain application/javascript application/json image/svg+xml;

    proxy_http_version 1.1;
    proxy_set_header Host $host;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection $connection_upgrade;
    proxy_set_header X-Forwarded-For $remote_addr;
    proxy_set_header X-Forwarded-Proto https;
    proxy_set_header Referer "";

    location ~ ^/api/v1/(meeting-connections/[^/]+|auth/sso|mail/oauth|mounts/oauth)/callback$ {
        access_log off;
        proxy_hide_header Referrer-Policy;
        add_header Referrer-Policy no-referrer always;
        proxy_pass http://127.0.0.1:8080;
    }
    location ~ ^/api/v1/(files/content|public/[^/]+/content)$ {
        if ($hearth_as_it_is) {
            gzip off;
        }
        proxy_pass http://127.0.0.1:8080;
    }
    location / {
        proxy_pass http://127.0.0.1:8080;
    }
}

server {
    listen 80;
    server_name hearth.example.org;
    access_log off;
    error_log /dev/null;
    return 303 https://hearth.example.org/;
}
```

nginx needs a certificate from elsewhere (certbot, for example), and each
of the settings above; its defaults limit a request to 1 MB and cut an
answer that takes over a minute.

What matters for large uploads over HTTP/2:

- With `proxy_request_buffering off`, as above, raise
  `http2_body_preread_size` and `client_body_buffer_size`. They set how
  much of an upload a browser may send before it must wait for leave to
  send more; at nginx's defaults that is 64 KB, and uploads crawl. One
  upload stream can hold up to `client_body_buffer_size` in memory, and
  the web app sends 12 at once: 192 MB per uploading browser at 16m, at
  worst.
- Or leave `proxy_request_buffering` on (nginx's default) and drop those
  two lines: uploads are as fast, but each chunk is written to a
  temporary file on the proxy before Hearth sees it.
- Use `$host` in the `Host` header, not `$http_host`: HTTP/3 requests
  carry no Host header, and Hearth answers 400 to an empty one.

> Warning: Set `X-Forwarded-For` to `$remote_addr`, not
> `$proxy_add_x_forwarded_for`: the second keeps whatever the client
> sent, and a client could then choose the address Hearth records.

### Adding the other services' addresses

Hearth Office, Vaultwarden and LiveKit each need an address of their
own, through the same proxy:

| Service | Example address | Notes |
| --- | --- | --- |
| Hearth Office | `office.example.org` | WebSockets for co-editing; no `Content-Security-Policy` header of your own ([why](office.md#installing-the-engine-container)) |
| Vaultwarden | `vault.example.org` | for Bitwarden's apps; refuse `/admin` from outside |
| LiveKit | `calls.example.org` | WebSockets for signalling; media on its own UDP and TCP ports, not through the proxy |

Their set-up is described in [Office](office.md), [Passwords](passwords.md)
and [Talk and calls](calls.md).

## Updating Hearth

1. Read the release notes for settings that are new or required.
2. Pull the new source and build the image again (same command as
   above).
3. Dump the database first:

   ```sh
   docker compose exec -T hearth-postgres pg_dump -U hearth -Fc hearth > hearth-$(date +%F).dump
   ```

4. Recreate Hearth. If you have a separate jobs service, add
   `hearth-jobs` after `hearth` in the same command.

   ```sh
   docker compose up -d --wait hearth
   ```

   Migrations run at start. Several containers can start at once: one
   migrates while the others wait for it.

5. Check `/readyz` again.

When something is wrong, rebuild from the previous commit and start that
on the database as it is. The dump is for when the release notes ask for
it or data was damaged: see [Going back to the previous
version](upgrades.md#going-back-to-the-previous-version).

A running Hearth stops gracefully: on SIGTERM it reports itself not
ready, ends the event streams (browsers reconnect by themselves) and
gives uploads in flight `SHUTDOWN_SECONDS` (30 by default) to finish.
It then stays until every reader has the end of its response (at most
20 seconds more), so a slow download is never short by its last bytes.
The compose file's `stop_grace_period` (80 seconds) is longer than that
and the stop's own steps together, so a restart never cuts the drain
short.

Both Hearth containers run with a read-only root file system, no Linux
capabilities and `no-new-privileges`. They write only to their mounted
folders and volumes and to `/tmp`, a small tmpfs (256 MB). The large
temporary files (the PDF, text recognition, picture and Typst engines'
work, notes and workbook imports, OneDrive's spool) go to
`SCRATCH_DIR`, a folder in the volume `scratch` on disk, which Hearth
empties of its leftovers at each start. A tmpfs is memory: what is in it
counts towards the container's memory limit and is never swapped, which
is why only small files stay there. A command run with `docker compose
exec` that writes a file must write it under `/tmp` or a mounted folder.

## Installing on Kubernetes

A Helm chart is in `deploy/kubernetes/hearth`, with its own README.
Pods keep nothing of their own: sessions and live events are in Valkey,
metadata in Postgres and files in S3 (`STORAGE=s3`). You provide
Postgres, Valkey, the bucket and any companion you use (Qdrant, the model
proxy, the mail server, the Office engine, ClamAV and the others), each
referenced by its address.

```sh
helm install hearth deploy/kubernetes/hearth -f my-values.yaml
```

- Hearth runs as two Deployments: web answers people (behind the
  Service, the ingress and an autoscaler) and jobs does the background
  work (indexing, text recognition, imports, backups).
- Migrations run in a Job before each install or upgrade; the pods start
  with `MIGRATE_ON_START=false`.
- Postgres's `max_connections` must cover every pod's pool during a
  rolling update: (most web pods + 1 + jobs pods + 1) x
  (`DATABASE_MAX_CONNS` + 5) + 5. With six web pods, one jobs pod and
  `DATABASE_MAX_CONNS` 10 that is 140.
- The sync restore guard: with `syncRestoreGuard.mode: kubernetes` its
  value is a ConfigMap Hearth makes through the API (the chart adds the
  ServiceAccount and Role); keep it out of backups. The default,
  `folder`, needs a volume of your own (`syncLineage.claimName`),
  mounted by every web pod and kept out of backups: ReadWriteMany when
  web pods run on several nodes.
- Plain settings go under `config` (or `web.config` and `jobs.config`
  for one role). Secret ones come from Secrets: variables under
  `secrets.env`, and every `*_FILE` setting under `secrets.files`,
  mounted as files. `examples/full.yaml` in the chart sets them all.
- The ingress is set up for nginx with buffering off and no body limit.
  When you configure meeting accounts with the `nginx` ingress class,
  the chart adds exact callback paths with access and rewrite logging
  off. Protect controller errors, other sign-ins and load balancers
  [separately](#keeping-sign-in-addresses-private). With another
  controller, also configure the callback paths yourself.
- Each pod keeps its temporary files on a volume of its own
  (`SCRATCH_DIR`), made and removed with the pod, so the cluster needs a
  StorageClass that provisions volumes on demand.
- Office's shared themes, the apps' downloads, a shared Typst package
  mirror and the backup of Passwords are not available in a cluster yet;
  the chart's README lists what each means.

> Warning: Do not put pgbouncer in transaction mode in front of Hearth.
> It holds advisory locks and listens for notifications on its own
> connections, which transaction pooling breaks.
