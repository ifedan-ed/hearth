# Backups and restore

Hearth can back itself up. It uses restic, so every backup is encrypted,
deduplicated and compressed, and a plain restic can open the repository
without Hearth. You set it up in Administration > Backups.

> Warning: Mail is on the mail server, in a database of its own. If you
> run Hearth Mail, give Hearth the address of that database, and this page
> backs up the mail too: [Backing up the
> mail](mail-server.md#backing-up-the-mail).

Hearth's own backup does nothing until you add a place under Where.
With no place there is no nightly backup and no weekly test, and
nothing is reported as failed.

It is separate from a backup of the whole server, such as a nightly
restic or snapshot of the disk that your host or your own tools make.
That one keeps running whatever this page says, and turning Hearth's
backup off does not touch it. If you already back up the server that
way, you can leave Hearth's backup off and follow
[Backing up by hand](#backing-up-by-hand) instead, or run both: two
independent copies are better than one.

This page covers:

- turning backups on and choosing the places they go to;
- the schedule and how long backups are kept;
- keeping a copy of the master key and the restore kit;
- checking backups and restoring files or a whole server;
- looking back at an earlier day, in a copy that changes and sends
  nothing;
- personal backups, which people set up for themselves.

## Turning backups on

The server's backup needs two settings. The image ships restic, so on a
standard install set:

```yaml
BACKUP_RESTIC: /usr/local/bin/restic
BACKUP_WORK_DIR: /data/backup-work
```

`BACKUP_WORK_DIR` holds restic's cache, a restore's staging area and, while
a backup goes to several places, a compressed copy of the database. Put it
on disk, for example a named volume, not in memory.

> Note: Without `BACKUP_RESTIC`, Administration > Backups says "Backups
> are off on this server (BACKUP_RESTIC)."

Other settings you may want:

- `BACKUP_LOCAL_ROOTS`: folders on the server a backup may be written to,
  comma-separated. Empty offers no local folder. They are folders inside
  the container: mount each (`./data/backups:/data/backups` for
  `/data/backups`), and give it to Hearth's user (`sudo chown 65532:65532
  data/backups`).
- `BACKUP_VAULTWARDEN_DIR`: the Vaultwarden data folder, mounted
  read-only, so the password vaults are in the backup too
  ([Passwords](passwords.md)).
- `BACKUP_MAIL_DATABASE_URL_FILE`: Hearth Mail's database, so the mail is
  backed up too ([Backing up the mail](mail-server.md#backing-up-the-mail)).
- `BACKUP_THREADS`: processors restic may use (2 by default, 1 to 16).
- `BACKUP_TEST_DATABASE_URL`: a database of its own for the weekly restore
  test, which empties it afterwards. One that holds tables is refused and
  left as it is. Without the setting Hearth makes one beside the main
  database and drops it afterwards, which needs the `CREATEDB` right.
- `JOBS_TIME_ZONE`: the time zone the schedule is read in (UTC by
  default).

See the [configuration reference](configuration.md#backup_restic) for
every value.

![Administration, Backups.](../images/admin-backups.png)

## Choosing where the backup goes

A backup can go to one place or to several, such as a disk in the office
and a store on the internet.

1. Go to Administration > Backups.
2. Under Where, click Add a place.
3. Give it a name and choose a Kind:
   - Folder on this server: a folder inside one of `BACKUP_LOCAL_ROOTS`.
   - S3-compatible (MinIO and others): endpoint, bucket, access key and
     secret key, with an optional region and folder in the bucket.
   - Backblaze B2: region (such as `us-east-005`), bucket, key ID and
     application key.
   - Scaleway Object Storage: region (such as `fr-par`), bucket, access
     key and secret key.
   - SFTP: host, username, a password or a private key, and the host key
     fingerprint (SHA256). Hearth refuses a server whose key does not
     match.
4. Click Save, then Check beside the place. Check makes the repositories
   if they do not exist yet and opens them.

![Adding a place in Administration, Backups.](../images/admin-backups-place.png)

The passwords and keys of a place are stored sealed with the master key.

Every backup goes to each place in turn. The database is read once, however
many places there are. Each place holds whole backups of its own, with its
own passwords, and needs none of the others. When one place cannot be
reached, the others still get the backup, and Hearth tries that place once
more a quarter of an hour later.

The list shows each place's last backup: when it was, how much it held and
how much of that was new. Edit changes a place. Remove takes it off the
list; the backups stored there stay, and a restore kit downloaded before
still opens them. To add the same storage again, give it a new folder.

## Setting the schedule and how long backups are kept

Under When, set what holds for every place:

- Every night: the switch and the time the backup starts. It is off
  until you turn it on, also after you added a place.
- Keep: how many daily, weekly, monthly and yearly backups to keep (7,
  4, 12 and 3 by default). The newest backup of each day, week, month
  and year is kept; older ones are forgotten, and their space is freed
  once a week.
- Weekly restore test: the switch, the day and the hour.
- Upload limit (KiB/s, 0 none): a ceiling on the backup's upload speed.

Click Save. The line under the form shows the time zone the times are
read in.

Backups, restore tests and restores run as background jobs, one at a
time across all Hearth containers, at the lowest processor and disk
priority.

## Backing up the mail too

With Hearth Mail's database set up for it ([Backing up the
mail](mail-server.md#backing-up-the-mail)), the page has a card Hearth
Mail:

- Back up the mail: on until you turn it off.
- When: With Hearth's backup, at the time under When above, or At its own
  time. At its own time it also runs while Every night is off.
- Back up the mail now.

The mail goes to the same places and is kept for as many days, weeks,
months and years, but it is a backup of its own with its own lines in
History. When the mail server is down, only the mail's backup fails, and
administrators are told as for any other. The weekly restore test reads
the newest one through from beginning to end.

![The Hearth Mail card in Administration, Backups.](../images/admin-backups-mail.png)

## What each backup contains

The section In each backup lists every part with what it holds and what
is left out. Each module declares its own part, so a new module's data
is backed up without any change on your side.

- The database: every table, from one consistent snapshot, with each
  table's row count and checksum.
- The file store: files, versions, trash, libraries and Office fonts.
  Thumbnails and unfinished uploads are left out; Hearth makes them
  again.
- Valkey: the sign-in sessions, so people stay signed in after a
  restore.
- Vaultwarden's folder, when `BACKUP_VAULTWARDEN_DIR` is set, copied
  consistently while it runs.

> Note: The master key is never in the backup. See [Keeping a copy of
> the master key](#keeping-a-copy-of-the-master-key).

## Keeping a copy of the master key

Files encrypted at rest cannot be read without the master key, and a
backup that held the key next to the data would protect nothing. Hearth
can keep a copy of the key encrypted to an
[age](https://age-encryption.org) key that only you hold.

1. On a computer you trust, make an age key pair:

   ```sh
   age-keygen -o age-identity.txt
   ```

   The file holds the private identity. The line starting `age1` is the
   public key.

2. Paste the public key into Master key copy: age public key and click
   Save.
3. Keep `age-identity.txt` offline, away from the server and away from
   the restore kit.

The copy goes into a second repository beside the first, with its own
password. Even someone who has the backup and its restore kit cannot
open files encrypted at rest without your age identity.

## Downloading the restore kit

Click Restore kit to download `hearth-restore-kit.json`. It lists every
place the backup is at and holds their secrets and the repositories'
passwords: everything needed to read the backup, except the age
identity.

Download it once after adding your places, and again after adding or
changing one. On the command line, this saves the same file:

```sh
docker compose exec -T hearth /hearth backup kit > hearth-restore-kit.json
```

Up to version 1.1.0 this command also puts log lines at the top of the
file, and a restore refuses it. Delete everything above the first line
that is only `{`, or download the kit in Administration.

There is no passphrase to choose or remember: Hearth makes the passwords
of a place's two repositories itself when the place is added, keeps them
sealed with the master key, and keeps them when the place is edited.
The restore kit is the only copy outside the server. Without it, the
backup cannot be opened once the server is gone.

> Warning: Anyone with the restore kit can read the backup. Keep it
> offline, for example printed or on a USB stick in a safe.

## What to keep for a restore

| What | Where it comes from | What it opens |
| --- | --- | --- |
| The restore kit | Restore kit, or `hearth backup kit` | The backup itself: the database, files, sessions and vaults |
| The age identity | `age-keygen`, on your own computer | The copy of the master key in the backup |
| The master key, if no age key is set | `MASTER_KEY_FILE` on the server | Files encrypted at rest, and everything Hearth seals (passwords of external storage, mail, sign-in methods) |
| The `.env` file and the other secrets | The deploy folder | The server's settings |

The deploy folder is not in the backup either. Save it after each change,
encrypted to your age key and without the master key and the data:

```sh
sudo tar -C /srv/hearth -cz --exclude=./data --exclude=./secrets/master.key . |
  age -r <your age public key> > hearth-settings.tar.gz.age
```

Keep the restore kit and the age identity in different places. If Master
key copy is empty, the backup holds no copy of the master key: keep the
key file itself somewhere safe, away from the kit, and skip the
`restore-key` step below by putting it where `MASTER_KEY_FILE` points.

A place on the same machine (a folder, or an object store beside Hearth)
protects against mistakes and a damaged database, not against losing the
machine. Add a second place elsewhere.

## Checking that backups work

The top of the page shows Nightly backups (On, Off, No place, or Off
on this server), Last backup and Last restore test, each with its state,
and the next planned times. While nightly backups are not on, a past
backup's Done is grey rather than green: it is history, not a sign that
the server is backed up. Back up now and Test restore now
start one at once. History lists every run, test and restore.

The weekly restore test takes the newest backup at one place, a different
one each week, and restores it into a throwaway copy:

- the database into a database of its own, with every table's rows and
  checksums compared against what was backed up, and the at-rest keys
  opened;
- up to 200 files, whose contents are checked against the hashes the
  database holds;
- the other parts, read through;
- a twelfth of the repository's data, read and checked, so with one place
  the whole repository is read about every three months, with two about
  every six.

Administrators get a notification and an email (to the address on their
account, when the server's outgoing mail is set up) when a backup or a
restore test fails. It names the places the backup did not reach; so do
History and `hearth backup status`. One that a restart of the server stopped (an update,
for example) shows "stopped by a restart of the server" in History and
starts again by itself; nobody is told of it.

## Restoring files for one person

1. Click Restore files.
2. With several places, choose the Place to restore from.
3. Choose the Backup (the date of the run).
4. Under Files of, choose whose files or which library to restore from.
5. Browse to a folder or file, or stay at All to restore everything.
6. Under Into the files of, choose the person who receives the copy.
7. Click Restore all, or Restore followed by the name you picked.

The files arrive in a new folder named "Restored" with the date and the
source, in that person's files. Nothing already there is overwritten.
The notice at the end says how many could not be restored, when there
are any; the restore's row in History names them, up to twenty.

> Note: Folders encrypted end to end are not in the restore: only their
> owner's keys can open them.

## Restoring one person's calendars and contacts

1. Click Restore files.
2. With several places, choose the Place to restore from.
3. Choose the Backup.
4. Under Files of, choose the person.
5. Under Restore, choose Calendars and contacts.
6. Under Into the calendars and contacts of, choose who receives them.
7. Click Restore calendars and contacts.

Each calendar, task list and address book arrives as a new one named
with "(backup" and the backup's date, beside what the person has now.
Nothing already there is overwritten, and nobody is sent an invitation.
Subscriptions and shares are not restored.

## Restoring a whole server

You need the restore kit, your age identity, a new server with Hearth
installed (the same or a newer version), an empty database and an empty
file store. `restore-server` works with local storage (`STORAGE=local`).

One place is enough. When the kit lists several, add `--place` and the
name of the one to restore from to `restore-key` and `restore-server`, for
example `--place Office`. Without it they stop and list the names.

1. Install Docker and the proxy as on the old server. Put the deploy
   folder back, and with it the settings:

   ```sh
   sudo mkdir /srv/hearth && cd /srv/hearth
   age -d -i age-identity.txt hearth-settings.tar.gz.age | sudo tar -xz -C /srv/hearth
   ```

   Without a saved folder, follow the [quick start](quick-start.md) up to
   Starting Hearth, with the same settings as the old server and without
   making a master key. Do not start Hearth yet, and do not create any
   users.

2. Make new, empty data folders. Never copy the old `sync-lineage` (on
   Kubernetes: never restore the guard's ConfigMap):

   ```sh
   sudo mkdir -p data/files data/sync-lineage data/vaultwarden
   sudo chown 65532:65532 data/files data/sync-lineage data/vaultwarden
   sudo chmod 700 data/sync-lineage
   ```

   Leave out `data/vaultwarden` if you do not run Passwords. Make the
   other folders your compose file mounts as you did the first time
   (`data/office`, for example).

3. Put the restore kit in a folder `restore` as `kit.json`, with your age
   identity as `age-identity.txt`, for Hearth's user to read:

   ```sh
   sudo chown -R 65532:65532 restore
   sudo chmod 700 restore
   ```

4. Get the master key back from its copy, and put it where the compose
   file mounts it from. This runs without the compose file on purpose:
   Docker makes a folder of any mounted file that is not there yet.

   ```sh
   tag=$(sudo grep -oP '^HEARTH_TAG=\K.*' .env)
   docker run --rm -v "$PWD/restore:/restore" ghcr.io/ifedan-ed/hearth:$tag \
     backup restore-key --kit /restore/kit.json --identity /restore/age-identity.txt \
     --out /restore/master.key --restic /usr/local/bin/restic --work-dir /restore/work
   sudo mv restore/master.key secrets/master.key
   ```

   If the backup is a folder on this server, put it back first and mount
   it at the path the kit names, for example with
   `-v "$PWD/data/backups:/data/backups"`.

5. Restore everything:

   ```sh
   docker compose run --rm -T -v "$PWD/restore:/restore:ro" -v "$PWD/data/vaultwarden:/vault" \
     hearth backup restore-server --kit /restore/kit.json --vaultwarden-dir /vault
   ```

   Leave out the second `-v` and `--vaultwarden-dir` if you do not run
   Passwords.

   It loads the newest run (or the one named with `--run ID`) into the
   database, the file store, Valkey and the Vaultwarden folder, migrates
   the database, and gives every storage a new sync epoch. `--skip
   valkey` leaves the sessions out; people then sign in again.

6. If you run Hearth Mail, restore it now, before Hearth starts
   ([Restoring the mail](mail-server.md#restoring-the-mail)).

7. Start Hearth and check `/readyz`:

   ```sh
   docker compose up -d --wait
   curl -fsS http://127.0.0.1:8080/readyz
   ```

8. Remove the kit and the identity from the server: `sudo rm -r restore`.

> Note: If step 5 stops half way, it cannot simply run again ("the
> database is not empty"). Run `docker compose down`, delete
> `data/postgres`, `data/valkey`, and what is in `data/files` and
> `data/vaultwarden`, and start again at step 2.

> Note: `restore-server` refuses to run when a folder it writes into
> contains `SYNC_LINEAGE_DIR`. That folder must not match the restored
> database: Hearth uses the difference to tell every sync app that the
> server went back in time, and the apps then compare their folders
> instead of deleting files that the restored database does not know
> about.

> Note: To see how things were on an earlier day, do not use these steps:
> make a copy with `--look-back` ([Looking back at an earlier
> day](#looking-back-at-an-earlier-day)).

> Warning: A server restored as above is a working server. Started as a
> test, or beside the running one, it sends the reminders and mail that
> were due, and it must start with `MAIL_PROVISION_URL` or
> `MAIL_PROVISION_TOKEN_FILE` unset, or with both switches of
> Administration > Mailboxes, Members off: Hearth Mail takes it for the
> same Hearth and it would change that server's mailboxes.

> Note: On Kubernetes with `SYNC_RESTORE_GUARD=kubernetes`, commands that
> open the whole app (`restore-server`, `hearth sync new-epoch`, `hearth
> user create`) need the
> release's service account, as the server does: run them in a server
> pod (`kubectl exec deploy/<release>-web -- /hearth ...`) or, for
> `restore-server` with the server scaled to zero, in a one-off pod with
> `serviceAccountName` set to the release's. `restore-key` needs neither.
> Never restore the guard's ConfigMap.

> Note: Encrypted chats with people on other servers: if a group's key
> changed after the backup was made, for example because somebody left,
> start a new group. A chat of two people goes on by itself about a minute
> after the start, if the other server can be reached. Messages sent there
> before that may not open, and what the backup lacks stays on the other
> server only.

## Looking back at an earlier day

For an audit, a dispute or a legal request you can see Hearth as it was
on the night of a backup. You restore the backup with `--look-back` into
an empty database and folder of its own, on another computer or beside
the running server. The result is a copy to read:

- nobody can change anything in it, administrators included;
- it sends nothing: no mail, reminders, notifications or invitations, and
  it reaches no mail server, meeting service, outside storage or model;
- nothing in it is cleaned up, whatever the retention rules say;
- apps, sync, calendar programs and public links cannot connect to it.

This is held in the copy's own database. A copy made this way cannot be
started as an ordinary server, whatever its settings are.

A line at the top of every page says which night it is: "Copy of 12
December 2026, 03:30. Nothing can be changed here."

![A copy to look back at, with the line at the top.](../images/look-back.png)

### What you see in the copy

Only administrators can sign in, in a browser. They see what an
administrator sees on the running server: their own files, calendars,
contacts and notes, and Administration with the people, groups, policies,
legal holds and the audit log of that night. A copy gives nobody a way
into other people's private files or messages.

These are not in the copy:

- mail: it has a backup of its own ([Backing up the
  mail](mail-server.md#backing-up-the-mail));
- Talk: its chats open only on people's own devices;
- Office documents in the editor (download them to open them), the
  Copilot and search by meaning;
- saved passwords;
- files on outside storage.

Content encrypted end to end stays locked without its owner's key.

The copy keeps a record of its own: who signed in to it and what they
opened, under Administration > Audit log. It covers everyone who signs
in, also when no policy audits reads.

### Making the copy

You need the restore kit, the master key or your age identity, and Docker
on a computer that can reach the backup. Use the Hearth version you run
now, or a newer one.

1. Make a folder with an empty place for the copy's data:

   ```sh
   sudo mkdir /srv/hearth-look-back && sudo chown "$(id -u):$(id -g)" /srv/hearth-look-back
   cd /srv/hearth-look-back
   mkdir -p restore data/files data/lineage data/work data/scratch
   ```

2. Copy the restore kit into `restore` as `kit.json`, and the server's
   master key as `master.key`. Then let Hearth's user, and nobody else,
   read them:

   ```sh
   sudo chown -R 65532:65532 restore data
   sudo chmod 700 restore data
   ```

3. Create `docker-compose.yml` with the lines below. Put the version of
   your Hearth in place of `<tag>`. If the backup is a folder on this
   computer, also add that folder under `volumes`, at the same path the
   server uses for it.

   ```yaml
   name: hearth-look-back
   services:
     hearth:
       image: ghcr.io/ifedan-ed/hearth:<tag>
       environment:
         PUBLIC_URL: http://localhost:8090
         LISTEN: ":8080"
         DATABASE_URL: postgres://hearth:look-back@postgres:5432/hearth?sslmode=disable
         VALKEY_URL: redis://valkey:6379/0
         MASTER_KEY_FILE: /restore/master.key
         STORAGE: local
         STORAGE_DIR: /data/files
         SYNC_LINEAGE_DIR: /data/lineage
         SCRATCH_DIR: /data/scratch
         BACKUP_RESTIC: /usr/local/bin/restic
         BACKUP_WORK_DIR: /data/work
         PDF_ENGINE: /usr/local/bin/hearth-pdf
         PDF_FONTS_DIR: /usr/local/share/typst/fonts
         IMAGE_ENGINE: /usr/local/bin/hearth-image
       volumes:
         - ./data:/data
         - ./restore:/restore
       ports:
         - 127.0.0.1:8090:8080
       depends_on:
         postgres:
           condition: service_healthy
         valkey:
           condition: service_started
     postgres:
       image: postgres:18-alpine
       environment:
         POSTGRES_USER: hearth
         POSTGRES_DB: hearth
         POSTGRES_PASSWORD: look-back
       volumes:
         - database:/var/lib/postgresql
       healthcheck:
         test: ["CMD-SHELL", "pg_isready -U hearth -d hearth"]
         interval: 5s
         retries: 20
     valkey:
       image: valkey/valkey:9-alpine
   volumes:
     database:
   ```

   The database and Valkey are reachable only inside this set of
   containers. Never point `DATABASE_URL` or `VALKEY_URL` at the running
   server's.

4. If the backup holds the master key's copy and you have no `master.key`
   file, put your age identity in `restore` as `age-identity.txt` and run:

   ```sh
   docker compose run --rm -T hearth backup restore-key \
     --kit /restore/kit.json --identity /restore/age-identity.txt \
     --out /restore/master.key
   ```

5. Restore the night you want, by its date (year, month and day, without
   dashes):

   ```sh
   docker compose run --rm -T hearth backup restore-server \
     --kit /restore/kit.json --run 20261212 --look-back
   ```

   When the kit lists several places, add `--place` and a name to both
   commands. A date is the day the backup started, in UTC. If there is none for
   that day, the message lists the backups there are. Leave `--run` out
   for the newest.

6. Start the copy:

   ```sh
   docker compose up -d
   ```

7. Open `http://localhost:8090` and sign in as an administrator, with the
   password and the second step you had on that day. When the copy is on
   another computer, connect to it first, and open the same address on
   yours:

   ```sh
   ssh -L 8090:127.0.0.1:8090 <server>
   ```

> Note: If the restore stops half way, empty the database before you try
> again: `docker compose down -v`, and delete what is in `data/files`.

> Note: The copy starts only with the Hearth version that restored it.
> For a newer version, make the copy again.

### Signing in without a password

Sign-in through an identity provider, passkeys (at another address than
the server's) and mailed codes do not work in a copy. For an
administrator who has no password, make one that works once, within ten
minutes:

```sh
docker compose exec -T hearth /hearth backup look-back-password --username <name>
```

Sign in with it as with a password. An authenticator app is still asked
for; someone who only had a passkey uses one of their backup codes.

### Removing the copy

The copy holds everything the server held that night. Keep it only as long
as you need it, then remove it with its database, the kit and the key:

```sh
cd /srv/hearth-look-back
docker compose down -v
sudo rm -rf /srv/hearth-look-back
```

## Backing up by hand

If you do not use Hearth's backup, back up these yourself, ideally with
the containers' data consistent with each other:

- the mail, if you run Hearth Mail ([Backing up the
  mail](mail-server.md#backing-up-the-mail));
- a dump of the database: `pg_dump -Fc` of the Hearth database;
- the file store (`STORAGE_DIR`, or the S3 bucket);
- the Valkey data folder, if you want sessions kept;
- Vaultwarden's data folder, if you run Passwords;
- the `.env` file and the secrets, with the master key kept apart from
  the rest.

Leave out `SYNC_LINEAGE_DIR`.

> Warning: After restoring a database by hand, run `hearth sync
> new-epoch` before Hearth serves anyone. Otherwise the sync apps trust
> what they knew and may delete files.

To start a new sync epoch, run:

```sh
docker compose exec -T hearth /hearth sync new-epoch
```

Every sync app then lists its folders again rather than trusting what
it knew.

## Using the backup commands

| Command | What it does |
| --- | --- |
| `hearth backup run` | a backup now |
| `hearth backup mail` | a backup of the mail now |
| `hearth backup test` | the restore test now, at the place whose turn it is |
| `hearth backup status` | the state of backups and tests, and of each place |
| `hearth backup kit` | the restore kit, as JSON on standard output |
| `hearth backup restore-key --kit F --identity F --out F [--run ID]` | the master key from its encrypted copy; `--run` takes a date here too |
| `hearth backup audit-anchors --kit F [--run ID]` | the audit log's daily anchors kept with a run, to compare with the database ([Audit log](audit.md)); `--run` takes a date here too |
| `hearth backup restore-server --kit F [--run ID] [--vaultwarden-dir D] [--skip PART,...]` | a whole backup into an empty server; `--run` takes a run's ID or the date it starts with, such as `20261212` |
| `hearth backup restore-server --kit F [--run ID] --look-back` | a copy to look back at, which changes and sends nothing |
| `hearth backup restore-mail --database-url-file F [--kit F] [--run ID]` | the mail into Hearth Mail's empty database ([Restoring the mail](mail-server.md#restoring-the-mail)) |
| `hearth backup look-back-password --username NAME` | in such a copy: a password that signs an administrator in once |

Every command that restores also takes `--place NAME`, needed when there
are several places.

## Setting limits for personal backups

In Settings > Backups, each person can copy their own files, or chosen
folders, to storage of their own: S3 and compatible services, WebDAV,
another Hearth or compatible server, SFTP, Google Drive or OneDrive.

- The copies are plain files laid out as in Hearth. Nothing is restored
  through Hearth; the person browses their own target.
- A person may encrypt the copies to their own age public key. Hearth
  holds nothing that can open them.
- Only the person's own files are copied, never shares, libraries or
  external storage. Folders encrypted end to end are left out.
- Runs copy only what changed since the last run.

You set two limits for everyone under Personal backups in
Administration > Backups: Hours (the window personal backups run in,
01:00-07:00 by default) and Bandwidth (KiB/s, 4096 by default), which is
also the most the server reads for them in all.

However many people use personal backups, one runs at a time on the
whole server, across every Hearth container. The others wait their turn
in the order they became due, and the nightly runs wait while the server
is busy (80 % memory or 90 % processor). A run that has gone on for ten
minutes while others wait stops and goes on from where it was when its
turn comes again, so one person's large first copy never holds up the
others. Back up now in a person's settings runs outside the hours and
goes ahead of the nightly runs. A person is notified after three failed
runs in a row.
