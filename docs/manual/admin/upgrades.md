# Upgrades and migrations

Hearth is upgraded by taking a new image and recreating its
containers. The database is migrated when the new version starts. With
the published image, [Upgrading](quick-start.md#upgrading) in the quick
start has the commands; where this page says to build or rebuild an
image, set `HEARTH_TAG` to the release instead and run `docker compose
pull hearth`.

This page covers:

- versions, and going back by rebuilding a commit;
- database migrations;
- upgrading and going back;
- migrating Notes' file format.

## Keeping track of versions

Each Hearth build carries the commit it was built from, given as the
`REVISION` build argument. The weekly summary lists the version every
running container reports, so you can see at a glance that the web and
jobs containers match.

Every published release stays available under its tag. If you build
Hearth yourself, build from a known commit. No previous image is kept
then: to go back, rebuild from the commit you were on.

```sh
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

People who had Hearth open carry on in the page they have, which is
served the files of the release it came from
([Deploys and open pages](configuration.md#deploys-and-open-pages)),
and get the new web app the next time they move to another screen, or
when they reload the page. Phone apps keep working unless you raise their minimum build
([Native apps](apps.md)).

### Upgrading without downtime

Replacing the web container in place leaves the address unanswered for
as long as the old one takes to stop and the new one to start, up to a
minute. `deploy/rollover.sh` replaces it with no request refused, on a
server with a proxy in front that can be told which of two addresses
takes the requests (Nginx, with one `include`d file holding the
upstream's `server` line):

1. A second web container, the bridge, starts on the new release and is
   waited for until `/readyz` answers. It applies the release's
   migrations, which only ever add, so the old release goes on working
   on the new schema.
2. The proxy is told to send new requests to the bridge and reloaded.
   Requests in flight finish where they are.
3. The first container is replaced. The old one, on SIGTERM, ends its
   event streams, which browsers and the apps open again at once (now
   on the bridge), finishes the requests in flight for up to
   `SHUTDOWN_SECONDS` (30), and stops. The new one starts and is waited
   for.
4. The proxy sends new requests to the first container again.
5. The bridge stops the same way and is removed.

The jobs container (`hearth-jobs`) is replaced afterwards, the plain
way: it gives back what it was running, and the new one takes it up.
Going back to the previous release is the same five steps with an
image rebuilt from that release's commit.

When a step fails the script stops where requests are still answered:

- The bridge does not become ready, or the proxy cannot be told of it
  (exit 1): it is removed, and nothing else has changed. The first container never stopped answering and
  needs no restart; rebuild `hearth:local` from the commit it runs before
  it next restarts.
- The first container does not come back, or the proxy cannot be told of
  it (exit 2): the bridge, on the new release, keeps answering and is
  left running. Go back by running
  the script with the previous release and `ROLLOVER_BRIDGE_SERVES=1`:
  it leaves that bridge in place, brings the first container back,
  moves the requests to it and only then stops the bridge.

The example Compose file has no bridge; add one before the first such
upgrade. It is a copy of the `hearth` service with a name of its own
(`hearth-bridge`), the profile `bridge` so that it does not start by
itself, `restart: "no"`, another port (`127.0.0.1:8187:8080`) and a
`SCRATCH_DIR` of its own that the container may write to. If you set
`INTERNAL_LISTEN`, leave it empty for the bridge.

The script takes the deployment's own commands from its environment
(how to start and stop the bridge, how to replace the first container,
how to reload the proxy; its head lists them), so it fits Docker
Compose with Nginx as well as another pair. Pages that were open keep
working throughout because both containers serve every release's files
from `WEB_ASSETS_DIR` (see Configuration, "Deploys and open pages").

To see for yourself that nothing is refused, run a person's work
against the server across the upgrade, with an account made for it:
`HEARTH_PASSWORD=... go run ./scripts/rolloverload https://hearth.example.org
login` reads and writes without a pause, keeps an event stream open and
uploads a slow file every twenty seconds, prints each request that
failed with its time, and ends (Ctrl-C) with the counts.

What a rollover does not cover:

- A request still running `SHUTDOWN_SECONDS` after its container was
  told to stop is cut. An upload from the web app or a sync app carries
  on from where it was; a single long download starts again.
- The mail server's channel to Hearth has one address, the first
  container's. While that container is replaced (step 3) the mail
  server's questions go unanswered and it asks again, as during any
  restart.
- The office engine, the virus scanner and the other services are not
  part of it; they restart only when they themselves are upgraded.

On Kubernetes the chart's rolling update does the same with pods and
needs no script.

### Changes that need a look after upgrading

- `aiSettings` in the `NODE_CONFIG` of `hearth-office`, which the Office
  page told you to add up to version 1.1.1, is no longer used and should
  not stay. Take it out when you update, then run
  `docker compose up -d hearth-office`. `OFFICE_ENGINE_KEY` in `.env` can
  go too.
- Calls: after version 1.1.1 the key for a call's sound and picture is made
  in another way, so that the web app and the phone apps hear and see each
  other. Update when no call is going on, and ask people to reload open
  browser tabs before their next call. Until then, an old page and a new
  one do not hear or see each other. Talk meetings by link are not
  affected.
- Mail in phone profiles is on by default. The upgrade turns it on unless
  the audit log shows an admin once saved it on and later off; check
  Administration > Mailboxes afterwards
  ([Mail in phone profiles](mailboxes.md#mail-in-phone-profiles)).

## Going back to the previous version

Hearth does not migrate a database down. Because migrations keep the
previous version working, you can usually go back by starting the
previous version, rebuilt from its commit, on the database as it is, without
restoring anything. Restore the dump only when the version you are
leaving said it breaks the previous one, or when the upgrade itself
damaged data.

Only Hearth has to go back. Leave the Office engine and the call server
at their new versions: version 1.1.1 opens and saves documents and holds
calls with them.

To go back with the dump:

1. Stop the Hearth containers.
2. Put the dump you made before the upgrade into an empty database. The
   first line only reads the dump; when it cannot, nothing is changed:

   ```sh
   docker compose exec -T hearth-postgres pg_restore --list < hearth-<date>.dump > /dev/null &&
     docker compose exec -T hearth-postgres dropdb -U hearth --force hearth &&
     docker compose exec -T hearth-postgres createdb -U hearth hearth &&
     docker compose exec -T hearth-postgres pg_restore -U hearth -d hearth --exit-on-error < hearth-<date>.dump
   ```

   Do not restore over the newer database: what the newer version added
   stays in it, and the next upgrade then stops.

3. Rebuild the image from the previous version's commit and start it.
4. Start a new sync epoch, so the sync apps compare their folders with
   the restored database:

   ```sh
   docker compose exec -T hearth /hearth sync new-epoch
   ```

5. Compare the files with the restored records at once. Until that is
   done, a file changed after the dump can open cut off or not at all;
   the file itself is whole:

   ```sh
   docker compose exec -T hearth-postgres psql -U hearth -d hearth \
     -c "UPDATE jobs SET run_at = now() WHERE kind = 'files.scan' AND state = 'pending'"
   ```

> Warning: Anything people changed after the dump (new files' records,
> messages, events) is lost from the database. Files written to the
> store in the meantime stay on disk and are found again by step 5.

If you start a version from before app passwords for mail (migration
00171) on the upgraded database without restoring the dump, hold the
Mail app passwords first. That version knows no scopes and would let a
Mail password open the person's files. Holding keeps every password but
swaps each Mail one's stored hash for a random value, so the older
version refuses it:

```sh
curl -fsSL https://raw.githubusercontent.com/ifedan-ed/hearth/<tag>/deploy/rollback/mail-app-passwords-hold.sql |
  docker compose exec -T hearth-postgres psql -U hearth -d hearth
```

Mail passwords kept from the mail server (migration 00199) need no
hold: a version from before 00199 never finds them and refuses them, and
they work again once a newer version runs.

`<tag>` is the version you are leaving (the older one does not have the
file). Once a version with mail app passwords runs again, put them back,
each with its own hash:

```sh
curl -fsSL https://raw.githubusercontent.com/ifedan-ed/hearth/<tag>/deploy/rollback/mail-app-passwords-release.sql |
  docker compose exec -T hearth-postgres psql -U hearth -d hearth
```

Both say how many passwords they held or put back, and both are safe to
run twice. A Mail password deleted in the meantime stays deleted. A
backup Hearth takes while passwords are held keeps them held, with their
real hashes, so restoring it loses none. The hold needs a database that
a version with migration 00196 has run on; without it, it stops and
changes nothing.

> Note: A restored copy that is not the server itself (a test, or a
> copy beside the running one) must start with `MAIL_PROVISION_URL` or
> `MAIL_PROVISION_TOKEN_FILE` unset, or with both switches of
> Administration > Mailboxes, Members off: Hearth Mail takes it for the
> same Hearth and it would change that server's mailboxes.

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
