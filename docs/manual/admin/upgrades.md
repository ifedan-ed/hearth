# Upgrades, migrations and imports

Hearth is upgraded by building a new image and recreating its
containers. The database is migrated when the new version starts.

This page covers:

- versions and keeping the previous image;
- database migrations;
- upgrading and going back;
- migrating Notes' file format;
- moving accounts from Nextcloud and photos from Immich.

## Keeping track of versions

Each Hearth build carries the commit it was built from, given as the
`REVISION` build argument. The weekly summary lists the version every
running container reports, so you can see at a glance that the web and
jobs containers match.

Build from a known commit, and keep the previous image tagged until the
new one has run for a day:

```sh
docker tag hearth:local hearth:previous
docker build --build-context pdfcraft-git=../hearth-pdfcraft/.git \
  --build-arg REVISION=$(git rev-parse --short HEAD) -t hearth:local .
```

## Running database migrations

Hearth's database changes are numbered migrations inside the binary.
They run when the server starts (`MIGRATE_ON_START`, true by default),
inside a Postgres advisory lock, so several containers starting at once
are safe: one migrates, the others wait.

Where a separate step must migrate first, as the Kubernetes chart does
with its Job, set `MIGRATE_ON_START=false` on the servers. To migrate,
run:

```sh
hearth migrate
```

`hearth migrate` needs only Postgres.

Every migration keeps the previous version working on the new schema:
something is only taken away (a column, a table) in a later version than
the one that stopped using it. So the previous version's servers can
keep serving while the new one migrates and starts, as in a rolling
upgrade on Kubernetes. A version whose release notes say it breaks the
previous one is the exception: stop the previous version's servers
before you start it.

> Warning: Migrations only go forward. Never rename or delete a
> migration file in a build of your own: a renamed migration runs again,
> and a new file that takes an old number is skipped.

## Preparing an upgrade

1. Read what changed since your build, in particular new settings.
2. Dump the database:

   ```sh
   docker compose exec -T hearth-postgres pg_dump -U hearth -Fc hearth > hearth-$(date +%F).dump
   ```

3. Check that the last backup succeeded, if you use Hearth's own
   ([Backups and restore](backups.md)).

> Note: A setting that becomes required stops Hearth at start until you
> add it, with a message naming it.

## Upgrading Hearth

1. Build the new image.
2. Recreate the Hearth containers:

   ```sh
   docker compose up -d hearth hearth-jobs
   ```

3. Wait for `/readyz`, then sign in and open a few screens.
4. If the new version names a new image for Hearth Office, ClamAV,
   LiveKit or Vaultwarden (in its `deploy/` folder), update those
   services as well.

People who had Hearth open get the new web app when they reload the
page. Phone apps keep working unless you raise their minimum build
([Native apps](apps.md)).

## Going back to the previous version

Hearth does not migrate a database down. Because migrations keep the
previous version working, you can usually go back by starting the
previous image (`hearth:previous`) on the database as it is, without
restoring anything. Restore the dump only when the version you are
leaving said it breaks the previous one, or when the upgrade itself
damaged data. To go back with the dump:

1. Stop the Hearth containers.
2. Restore the dump you made before the upgrade:

   ```sh
   docker compose exec -T hearth-postgres pg_restore -U hearth -d hearth --clean --if-exists < hearth-<date>.dump
   ```

3. Start the previous image (`hearth:previous`).
4. Start a new sync epoch, so the sync apps compare their folders with
   the restored database:

   ```sh
   docker compose exec -T hearth /hearth sync new-epoch
   ```

> Warning: Anything people changed after the dump (new files' records,
> messages, events) is lost from the database. Files written to the
> store in the meantime stay on disk and are found again by the next
> scan.

If you start a version from before app passwords for mail (migration
00171) on the upgraded database without restoring the dump, hold the
Mail app passwords first. That version knows no scopes and would let a
Mail password open the person's files. Holding keeps every password but
swaps each Mail one's stored hash for a random value, so the older
version refuses it:

```sh
docker compose exec -T hearth-postgres psql -U hearth -d hearth < rollback/mail-app-passwords-hold.sql
```

> Note: A restored copy that is not the server itself (a test, or a
> copy beside the running one) must start with `MAIL_PROVISION_URL` or
> `MAIL_PROVISION_TOKEN_FILE` unset, or with both switches of
> Administration > Mailboxes, Members off: Hearth Mail takes it for the
> same Hearth and it would change that server's mailboxes.
Run it from the `deploy` folder of the version you are leaving (the
older one does not have the file). Once a version with mail app
passwords runs again, put them back, each with its own hash:

```sh
docker compose exec -T hearth-postgres psql -U hearth -d hearth < rollback/mail-app-passwords-release.sql
```

Both say how many passwords they held or put back, and both are safe to
run twice. A Mail password deleted in the meantime stays deleted. A
backup Hearth takes while passwords are held keeps them held, with their
real hashes, so restoring it loses none. The hold needs a database that
a version with migration 00196 has run on; without it, it stops and
changes nothing.

## Migrating Notes' file format

When a new version changes how Notes stores notebooks, bring a person's
notebooks up to date. To see what would change, run:

```sh
docker compose exec -T hearth /hearth notes migrate --user <username>
```

Without `--apply` it only reports. With `--apply` it writes the changes;
every file it writes keeps its old content as a named version. Running
it again changes nothing, and finishes a run that was stopped.
`--report FILE` writes the report as JSON.

To undo a migration, run:

```sh
docker compose exec -T hearth /hearth notes migrate --user <username> --undo [--run ID]
```

`hearth notes reindex --user <username>` (or `--all`) builds Notes'
index again from the files alone, and is safe at any time.

## Moving from Nextcloud

`hearth import nextcloud` copies one Nextcloud account into one Hearth
account. Nextcloud is only read, never changed.

1. In Nextcloud, under Settings > Security, make an app password for the
   account.
2. Make the Hearth account (by invitation or `hearth user create`).
3. See what there is to copy:

   ```sh
   docker compose exec -T hearth /hearth import nextcloud \
     --url https://cloud.example.org --nc-user alice \
     --password-file /dev/stdin --user alice < app-password.txt
   ```

   With none of `--calendars`, `--contacts`, `--notes` or `--files`, it
   lists each calendar and address book with its number of items, the
   notes, and the top-level folders with their sizes.

4. Copy, with `--copy` and what you want:

   ```sh
   docker compose exec -T hearth /hearth import nextcloud \
     --url https://cloud.example.org --nc-user alice \
     --password-file /dev/stdin --user alice --copy \
     --calendars --contacts --notes --files /Documents --files /Photos \
     < app-password.txt
   ```

What is copied:

- Calendars and task lists keep every event and task exactly, with
  recurrences, reminders and attendees. No invitations or mail are sent,
  and no reminder rings for what is past.
- Address books keep every card, with photos and groups.
- Notes go into a notebook "Nextcloud Notes", each category a section.
- Files keep their times, favourites, tags and earlier versions. Every
  copied file is checked against what was read.

> Note: Not copied: what others shared with the account, the birthdays
> calendar, end-to-end encrypted folders, mail, Talk, Passwords, Deck,
> and the account's own shares.

`--dry-run` reports and writes nothing; `--report FILE` writes the report
as JSON; `--max-bytes N` stops before N bytes. Quota and free disk space
are checked first.

Running it again copies only what changed in Nextcloud since. It never
overwrites or deletes anything it did not make: something already in
place, or a copy changed in Hearth since, is left alone and reported.

People's phones and desktop sync apps from Nextcloud can then be pointed
at Hearth, which speaks the same WebDAV, CalDAV and CardDAV.

## Moving photos from Immich

`hearth import immich` copies one Immich account's photos and videos into
one Hearth account's Photos. Immich is only read.

1. In Immich, under Account settings > API keys, make a key with only
   these permissions: `asset.read`, `asset.download`,
   `asset.statistics`, `user.read`, `stack.read`, `partner.read`, and
   `album.read` (for albums) and `person.read` and `face.read` (for
   people).
2. See what there is:

   ```sh
   docker compose exec -T hearth /hearth import immich \
     --url https://photos.example.org --key-file /dev/stdin --user alice < immich-key.txt
   ```

3. Copy, with `--copy`, and `--albums` and `--people` if wanted.

> Note: A key that may change anything is refused.

Originals are copied byte for byte into `/Photos/<year>/<year-month>/`,
with dates, places, descriptions, ratings, favourites, archive, stacks,
Live Photos and RAW files with their JPEG. A photo the account already
has is not copied again. Immich's trash, locked folder, other accounts'
photos and external libraries are not copied. The importer is tested
with Immich 3 and refuses another major version.

### Repeating the Immich import every night

To repeat the import every night in the night window, run:

```sh
docker compose exec -T hearth /hearth import immich nightly \
  --url https://photos.example.org --key-file /dev/stdin --user alice --albums --people < immich-key.txt
```

To list the nightly imports, run:

```sh
docker compose exec -T hearth /hearth import immich nightly --list
```

To stop one, run:

```sh
docker compose exec -T hearth /hearth import immich nightly --user alice --off
```
