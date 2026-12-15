# Backups and restore

Hearth can back itself up. It uses restic, so every backup is encrypted,
deduplicated and compressed, and a plain restic can open the repository
without Hearth. You set it up in Administration > Backups.

Hearth's own backup does nothing until you set a target under Where.
With no target there is no nightly backup and no weekly test, and
nothing is reported as failed.

It is separate from a backup of the whole server, such as a nightly
restic or snapshot of the disk that your host or your own tools make.
That one keeps running whatever this page says, and turning Hearth's
backup off does not touch it. If you already back up the server that
way, you can leave Hearth's backup off and follow
[Backing up by hand](#backing-up-by-hand) instead, or run both: two
independent copies are better than one.

This page covers:

- turning backups on and choosing where they go;
- the schedule and how long backups are kept;
- keeping a copy of the master key and the restore kit;
- checking backups and restoring files or a whole server;
- personal backups, which people set up for themselves.

## Turning backups on

The server's backup needs two settings. The image ships restic, so on a
standard install set:

```yaml
BACKUP_RESTIC: /usr/local/bin/restic
BACKUP_WORK_DIR: /data/backup-work
```

`BACKUP_WORK_DIR` holds restic's cache and a restore's staging area. Put
it on disk, for example a named volume, not in memory.

> Note: Without `BACKUP_RESTIC`, Administration > Backups says "Backups
> are off on this server (BACKUP_RESTIC)."

Other settings you may want:

- `BACKUP_LOCAL_ROOTS`: folders on the server a backup may be written to,
  comma-separated. Empty offers no local folder.
- `BACKUP_VAULTWARDEN_DIR`: the Vaultwarden data folder, mounted
  read-only, so the password vaults are in the backup too
  ([Passwords](passwords.md)).
- `BACKUP_THREADS`: processors restic may use (2 by default, 1 to 16).
- `BACKUP_TEST_DATABASE_URL`: an empty database for the weekly restore
  test. Empty: Hearth makes one beside the main database and drops it
  afterwards, which needs the `CREATEDB` right.
- `JOBS_TIME_ZONE`: the time zone the schedule is read in (UTC by
  default).

See the [configuration reference](configuration.md#backup_restic) for
every value.

![Administration, Backups.](../images/admin-backups.png)

## Choosing where the backup goes

1. Go to Administration > Backups.
2. Under Where, choose a Kind:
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
3. Click Save, then Check. Check makes the repositories if they do not
   exist yet and opens them.

The target's passwords and keys are stored sealed with the master key.

## Setting the schedule and how long backups are kept

Under When, set:

- Every night: the switch and the time the backup starts.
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

Click Restore kit to download `hearth-restore-kit.json`. It says where
the backup is and holds the target's secrets and the repositories'
passwords: everything needed to read the backup, except the age
identity.

Download it once after setting up the target, and again after changing
it. On the command line, `hearth backup kit` prints the same file.

There is no passphrase to choose or remember: Hearth makes the two
repositories' passwords itself when the target is first saved, keeps
them sealed with the master key, and keeps them when the target changes.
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

Keep the restore kit and the age identity in different places. If Master
key copy is empty, the backup holds no copy of the master key: keep the
key file itself somewhere safe, away from the kit, and skip the
`restore-key` step below by putting it where `MASTER_KEY_FILE` points.

A target on the same machine (a folder, or an object store beside
Hearth) protects against mistakes and a damaged database, not against
losing the machine. Keep another copy elsewhere, with Hearth's own
backup or another tool.

## Checking that backups work

The top of the page shows Nightly backups (On, Off, No target, or Off
on this server), Last backup and Last restore test, each with its state,
and the next planned times. While nightly backups are not on, a past
backup's Done is grey rather than green: it is history, not a sign that
the server is backed up. Back up now and Test restore now
start one at once. History lists every run, test and restore.

The weekly restore test takes the newest backup and restores it into
throwaway places:

- the database into a database of its own, with every table's rows and
  checksums compared against what was backed up, and the at-rest keys
  opened;
- up to 200 files, whose contents are checked against the hashes the
  database holds;
- the other parts, read through;
- a twelfth of the repository's data, read and checked, so the whole
  repository is read about every three months.

Administrators get a notification and an email (to the address on their
account, when the server's outgoing mail is set up) when a backup or a
restore test fails. One that a restart of the server stopped (an update,
for example) shows "stopped by a restart of the server" in History and
starts again by itself; nobody is told of it.

## Restoring files for one person

1. Click Restore files.
2. Choose the Backup (the date of the run).
3. Under Files of, choose whose files or which library to restore from.
4. Browse to a folder or file, or stay at All to restore everything.
5. Under Into the files of, choose the person who receives the copy.
6. Click Restore all, or Restore followed by the name you picked.

The files arrive in a new folder named "Restored" with the date and the
source, in that person's files. Nothing already there is overwritten.

> Note: Folders encrypted end to end are not in the restore: only their
> owner's keys can open them.

## Restoring one person's calendars and contacts

1. Click Restore files.
2. Choose the Backup.
3. Under Files of, choose the person.
4. Under Restore, choose Calendars and contacts.
5. Under Into the calendars and contacts of, choose who receives them.
6. Click Restore calendars and contacts.

Each calendar, task list and address book arrives as a new one named
with "(backup" and the backup's date, beside what the person has now.
Nothing already there is overwritten, and nobody is sent an invitation.
Subscriptions and shares are not restored.

## Restoring a whole server

You need the restore kit, your age identity, a new server with Hearth
installed (the same or a newer version), an empty database and an empty
file store. `restore-server` works with local storage (`STORAGE=local`).

The commands below run in a one-off container of the Hearth image, so
the kit and the identity must be inside it: mount the folder that holds
them, for example with `-v $PWD/restore:/restore:ro`, and give the paths
under `/restore`.

1. Install Hearth as in [Installing and updating](install.md), with the
   same settings as the old server, but do not create any users.
2. Make a new, empty `SYNC_LINEAGE_DIR` folder. Never copy the old one
   (on Kubernetes: never restore the guard's ConfigMap).
3. Get the master key back from its copy:

   ```sh
   docker compose run --rm -T hearth backup restore-key \
     --kit kit.json --identity age-identity.txt --out /run/hearth/master.key
   ```

   `--out` must not exist yet. Write it where `MASTER_KEY_FILE` points
   (mount a writable folder for this step), then make it read-only.

4. Restore everything:

   ```sh
   docker compose run --rm -T hearth backup restore-server \
     --kit kit.json --vaultwarden-dir /data/vaultwarden
   ```

   It loads the newest run (or the one named with `--run ID`) into the
   database, the file store, Valkey and the Vaultwarden folder, migrates
   the database, and gives every storage a new sync epoch. `--skip
   valkey` leaves the sessions out; people then sign in again.

5. Start Hearth and check `/readyz`.

> Note: `restore-server` refuses to run when a folder it writes into
> contains `SYNC_LINEAGE_DIR`. That folder must not match the restored
> database: Hearth uses the difference to tell every sync app that the
> server went back in time, and the apps then compare their folders
> instead of deleting files that the restored database does not know
> about.

> Note: A restored copy that is not the server itself (a test, or a
> copy beside the running one) must start with `MAIL_PROVISION_URL` or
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

## Backing up by hand

If you do not use Hearth's backup, back up these yourself, ideally with
the containers' data consistent with each other:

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
| `hearth backup test` | the restore test now |
| `hearth backup status` | the state of backups and tests |
| `hearth backup kit` | the restore kit, as JSON on standard output |
| `hearth backup restore-key --kit F --identity F --out F [--run ID]` | the master key from its encrypted copy |
| `hearth backup audit-anchors --kit F [--run ID]` | the audit log's daily anchors kept with a run, to compare with the database ([Audit log](audit.md)) |
| `hearth backup restore-server --kit F [--run ID] [--vaultwarden-dir D] [--skip PART,...]` | a whole backup into an empty server |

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
