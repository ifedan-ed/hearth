# Quick start

This page gets one Hearth running on one Linux server with Docker
Compose, from the published image. [Installing and updating](install.md)
has every detail, and the [configuration reference](configuration.md)
every setting.

## Checking the requirements

- A Linux server with 2 processor cores and 6 GB of memory (4 GB for
  Hearth, 2 GB for Postgres), and disk for your files plus about 20%.
- Docker Engine 24 or later with the Compose plugin
  ([installing Docker](https://docs.docker.com/engine/install/)).
- A domain name pointing at the server, for example `hearth.example.org`,
  and ports 80 and 443 open.
- Mail for invitations and sign-in codes: any SMTP server (it can wait).

Hearth Office, the virus scan, search by meaning, calls and Passwords are
optional services beside it, and each needs more memory
([Checking the requirements](install.md#checking-the-requirements)).

Hearth is published as a ready image, `ghcr.io/ifedan-ed/hearth`, one tag
per release. The image holds everything, the PDF engine included, so
nothing needs building.

## Preparing the folder

Start in a new folder. If Hearth is already installed, follow
[Upgrading](#upgrading) and keep the existing master key.

```sh
sudo mkdir /srv/hearth && sudo chown "$(id -u):$(id -g)" /srv/hearth
cd /srv/hearth
mkdir -p postgres secrets data/files data/sync-lineage
(umask 077 && set -C && openssl rand -hex 32 > secrets/master.key)
sudo chown -R 65532:65532 data/files data/sync-lineage secrets/master.key
sudo chmod 700 data/sync-lineage
```

> Warning: Keep a copy of `secrets/master.key` away from the server.
> Without it, the secrets Hearth sealed (two-factor secrets, storage
> passwords, encryption keys) cannot be read again.

## Writing the compose file

Download the example files of the newest
[release](https://github.com/ifedan-ed/hearth/releases) into the new
folder, with its version in the first line. These commands stop if a
file already exists.

```sh
release=v1.1.1
(
  set -eC
  base=https://raw.githubusercontent.com/ifedan-ed/hearth/$release/deploy
  curl -fsSL "$base/compose/docker-compose.yml" > docker-compose.yml
  (umask 077 && curl -fsSL "$base/compose/.env.example" > .env)
  curl -fsSL "$base/compose/livekit.yaml" > livekit.yaml
  curl -fsSL "$base/postgres/postgresql.conf" > postgres/postgresql.conf
  chmod 755 postgres
  chmod 644 postgres/postgresql.conf
)
```

In `.env`, set `POSTGRES_PASSWORD` (`openssl rand -hex 24`),
`VALKEY_PASSWORD` (`openssl rand -hex 32`) and `HEARTH_TAG`, the same
release, such as `v1.1.1`.
In `docker-compose.yml`, replace `hearth.example.org` with your
address. The file runs Hearth with a read-only image, no Linux
capabilities, its own Postgres and Valkey, backups through restic, and
optional outgoing mail (the `MAIL_SMTP_*` lines). Calls and phone
dial-in are in the same file, off until their compose profiles are
named ([Talk and calls](calls.md)).

In this file, put Hearth settings under `x-hearth-environment` at
the top. Leave `environment: *env` in the `hearth` service so it
inherits those settings. Add file mounts under that service's
existing `volumes` list.

A setting whose name ends in `_FILE` names a file inside the container.
Keep such files in `secrets`, mount each one read-only, and give it to
the user Hearth runs as, or Hearth stops with `permission denied`:

```sh
sudo chown 65532:65532 secrets/<file>
```

> Note: A wrong setting stops Hearth at start with every mistake listed
> at once.

## Starting Hearth

Start it and check that it answers:

```sh
docker compose config --quiet
docker compose up -d --wait
curl -fsS --retry 60 --retry-connrefused --retry-delay 2 http://127.0.0.1:8080/readyz
```

Migrations run before Hearth serves. `/readyz` answers once Postgres,
Valkey, the file store and the event stream work.

## Making the first administrator

Save a strong password in your password manager. Put just that password
in a new file named `admin-password.txt` with mode `600` in the
deployment folder. Replace the email address with yours.

```sh
docker compose exec -T hearth /hearth user create \
  --username admin --email admin@example.org --admin < admin-password.txt &&
  rm admin-password.txt
```

The password is read from standard input, so it is never in the process
list or your shell history.

## Adding HTTPS

Hearth speaks plain HTTP on 127.0.0.1:8080. Install a proxy on the same
server, for example [Caddy](https://caddyserver.com/docs/install). Follow
[Configuring Caddy](install.md#configuring-caddy) to get a certificate
automatically. Use the complete example so private booking, sharing
and sign-in links stay out of [proxy logs](install.md#keeping-sign-in-addresses-private).

Open `https://hearth.example.org`, sign in, and go to Administration to
invite people and set sign-in and security policies. Traefik and nginx
examples, and what any proxy must do, are in
[Configuring the reverse proxy](install.md#configuring-the-reverse-proxy).

## Setting up backups

Go to Administration > Backups, choose where the backup goes, turn on
Every night (it is off until you do), choose how long backups are kept,
and download the restore kit.
To run a backup now and see its state:

```sh
docker compose exec -T hearth /hearth backup run
docker compose exec -T hearth /hearth backup status
```

> Warning: Never back up or restore `data/sync-lineage`. After restoring
> a database by hand, run `docker compose exec -T hearth /hearth sync
> new-epoch` before anyone uses Hearth.

See [Backups and restore](backups.md). If you run Hearth Mail, its mail is
not in this backup: [back that up too](mail-server.md#backing-up-the-mail).

## Upgrading

Set `HEARTH_TAG` in `.env` to the new release, then:

```sh
cd /srv/hearth
docker compose pull hearth
docker compose exec -T hearth-postgres pg_dump -U hearth -Fc hearth > hearth-$(date +%F).dump
docker compose up -d --wait hearth
curl -fsS --retry 60 --retry-connrefused --retry-delay 2 http://127.0.0.1:8080/readyz
```

Read the release notes first for new or required settings.

If you run Hearth Office or calls, take their new versions too. This
shows what changed in the example compose file since your release. Put
the changed `image:` lines, and any new settings you want, into your
own file, then run `docker compose up -d --wait`:

```sh
old=v1.1.0 new=v1.1.1
file=deploy/compose/docker-compose.yml
diff <(curl -fsSL https://raw.githubusercontent.com/ifedan-ed/hearth/$old/$file) \
  <(curl -fsSL https://raw.githubusercontent.com/ifedan-ed/hearth/$new/$file)
```

> Note: A new Office or call server ends the open documents' connections
> and the calls under way. Update at a quiet time.

To go back, set the previous release in `HEARTH_TAG` and run
`docker compose up -d --wait hearth`. The new Office and call servers can
stay. The dump is for when the release notes ask for it or data was
damaged: see [Going back to the previous
version](upgrades.md#going-back-to-the-previous-version).

## Next steps

- [Office](office.md): Hearth Office for Word, Excel and PowerPoint files.
- [Turn on Talk](calls.md#turning-talk-on) and choose the default for
  sealed key copies. The `calls` profile adds LiveKit and the `dialin`
  profile adds phone access to Talk meetings.
- [Setting up meeting services](meetings.md) for calendar events and
  appointments: Google Meet, Zoom, Microsoft Teams, Webex, BigBlueButton,
  Jitsi Meet and plugNmeet.
- [Hearth Mail](mail-server.md): a mail server of your own, joined to
  Hearth, and its backup.
- [Mailboxes and mail](mailboxes.md): outgoing mail, and mailboxes on
  Hearth Mail or any IMAP and JMAP server.
- Browser notifications: the three `PUSH_WEB_VAPID_*` settings
  ([configuration](configuration.md#push_web_vapid_public_key)).
- More people: a second container with `HEARTH_ROLE: jobs` for
  background work
  ([Running background work apart](install.md#running-background-work-apart)).
