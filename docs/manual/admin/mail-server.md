# Hearth Mail

Hearth Mail is the suite's own mail server. It runs beside Hearth and
holds the mail; Hearth holds the people, and answers the mail server
whenever someone signs in to a mailbox.

This page covers:

- making the private channel between the two;
- installing the mail server and joining it to Hearth;
- backing up the mail, which is not in Hearth's own backup;
- restoring the two.

You do not need Hearth Mail to read mail in Hearth: Mail opens mailboxes
on other servers too ([Mailboxes and mail](mailboxes.md)).

## Making the private channel

The mail server asks Hearth about every sign-in over a Docker network that
only the two are on.

1. In Hearth's deployment folder, make the key the two share:

   ```sh
   cd /srv/hearth
   (umask 077 && openssl rand -hex 32 > secrets/mail-service-key)
   sudo chown 65532:65532 secrets/mail-service-key
   ```

2. In `docker-compose.yml`, add the two settings to
   `x-hearth-environment`:

   ```yaml
     INTERNAL_LISTEN: 172.31.187.2:8081
     MAIL_SERVICE_KEY_FILE: /run/hearth/mail-service-key
   ```

3. In the `hearth` service, mount the key and give Hearth its fixed
   address on the network. Networks the service was on already stay in
   the list, each with `{}`:

   ```yaml
       volumes:
         - ./secrets/mail-service-key:/run/hearth/mail-service-key:ro
       networks:
         default: {}
         mail-channel:
           ipv4_address: 172.31.187.2
   ```

4. At the foot of the file, add the network beside `default`. The range
   keeps every other container off Hearth's address:

   ```yaml
     mail-channel:
       internal: true
       ipam:
         config:
           - subnet: 172.31.187.0/24
             ip_range: 172.31.187.128/25
   ```

5. Start Hearth with them:

   ```sh
   docker compose up -d --wait
   docker compose logs hearth | grep "mail channel started"
   ```

If you run a jobs container, mount the key there too. It needs no
address on this network.

> Warning: Never publish port 8081, and leave it out of the reverse proxy.

## Installing the mail server

Follow [Hearth Mail with Docker
Compose](https://github.com/ifedan-ed/hearth-mail/blob/main/deploy/compose/README.md),
which takes you from the image to a running server with its certificate.
There is no published image yet: you build it once, which takes about
half an hour on 8 cores.

The steps below use the folder `/srv/hearth-mail`, as that page does.

## Joining the two

1. Give Hearth the administrator's API key the mail server's setup
   answered with:

   ```sh
   cd /srv/hearth
   sudo install -m 600 -o 65532 -g 65532 /srv/hearth-mail/secrets/admin-api-key secrets/mail-provision-key
   ```

2. Add to `x-hearth-environment`, with your mail server's address:

   ```yaml
     MAIL_PROVISION_URL: https://mail.example.org
     MAIL_PROVISION_TOKEN_FILE: /run/hearth/mail-provision-key
   ```

3. Mount the key in the `hearth` service, and in the jobs container if you
   run one:

   ```yaml
         - ./secrets/mail-provision-key:/run/hearth/mail-provision-key:ro
   ```

4. Run `docker compose up -d --wait`. Administration > Mailboxes then
   reads "Hearth Mail connected".
5. Choose who gets a mailbox ([Switching on mailboxes for
   members](mailboxes.md#switching-on-mailboxes-for-members)), and
   publish the DNS records the Domains tab lists.

## Backing up the mail

> Warning: Hearth's own backup does not hold mail. Without the steps
> below, a lost server is lost mail.

Everything is in the mail server's PostgreSQL: messages, folders,
accounts, settings, certificates and the queue. The script `backup.sh` in
its folder saves a dump of it, taken while the server goes on working,
together with the folder's settings and keys. It uses
[restic](https://restic.net), so the copies are encrypted before they
leave the server and hold only what changed since the last one.

### Choosing where the copies go

1. Install restic, version 0.17 or later:

   ```sh
   sudo apt install restic
   ```

2. Choose a place that is not on this server, such as an S3 bucket or
   another computer you reach with SSH. Write it into
   `/srv/hearth-mail/backup.env`, with a long password of its own
   (`openssl rand -hex 32`):

   ```sh
   RESTIC_REPOSITORY=s3:https://s3.example.org/hearth-mail
   RESTIC_PASSWORD=<password>
   AWS_ACCESS_KEY_ID=<access key>
   AWS_SECRET_ACCESS_KEY=<secret key>
   ```

   For another computer, `RESTIC_REPOSITORY` is
   `sftp:<user>@<host>:/backups/hearth-mail` and the last two lines go.

3. Close the file to others, make the repository, and save for the first
   time:

   ```sh
   cd /srv/hearth-mail
   sudo chmod 600 backup.env
   sudo bash -c 'set -a; . ./backup.env; restic init'
   sudo ./backup.sh
   ```

   It ends with "Hearth Mail saved" and the time.

4. Keep a copy of `backup.env` away from the server, with Hearth's
   restore kit, and the mail server's image file (`docker save`) with
   them.

> Warning: Without the password in `backup.env` nobody can open the
> copies, and it is not in them.

### Saving every night

Hearth's own backup starts at 02:30 unless you chose another time. Save
the mail shortly before it. This makes a timer for 02:00:

```sh
sudo tee /etc/systemd/system/hearth-mail-backup.service > /dev/null <<'EOF'
[Unit]
Description=Back up Hearth Mail
Wants=network-online.target
After=network-online.target docker.service

[Service]
Type=oneshot
Environment=HOME=/root
ExecStart=/srv/hearth-mail/backup.sh
Nice=10
IOSchedulingClass=idle
EOF
sudo tee /etc/systemd/system/hearth-mail-backup.timer > /dev/null <<'EOF'
[Unit]
Description=Back up Hearth Mail every night

[Timer]
OnCalendar=*-*-* 02:00
Persistent=true

[Install]
WantedBy=timers.target
EOF
sudo systemctl daemon-reload
sudo systemctl enable --now hearth-mail-backup.timer
```

It keeps 7 daily, 4 weekly and 12 monthly copies. To change that, set
`KEEP_DAILY`, `KEEP_WEEKLY` and `KEEP_MONTHLY` in `backup.env`.

To see how the last night went and which copies there are:

```sh
systemctl status hearth-mail-backup
sudo bash -c 'cd /srv/hearth-mail && set -a && . ./backup.env && restic snapshots'
```

Hearth does not watch this backup and cannot tell you when it fails: look
now and then.

## Restoring the mail

On an empty server, restore in this order: Hearth's data, the mail, then
start Hearth.

1. Follow [Restoring a whole server](backups.md#restoring-a-whole-server)
   up to the step that starts Hearth. The network the two share exists
   from then on.
2. Get the image back: `gunzip -c hearth-mail-image.tar.gz | docker load`.
3. Install restic, make the folder with your kept `backup.env` in it, and
   take the settings out of the newest copy:

   ```sh
   sudo mkdir /srv/hearth-mail
   sudo cp backup.env /srv/hearth-mail/
   sudo -i
   cd /srv/hearth-mail
   set -a; . ./backup.env; set +a
   restic snapshots
   restic restore latest --tag settings --target /srv/hearth-mail
   ```

4. Start only its PostgreSQL, and load the newest dump:

   ```sh
   mkdir -p data && chown 2000:2000 data
   docker compose up -d --wait postgres
   restic dump latest --tag database hearth_mail.dump |
     docker compose exec -T postgres pg_restore -U hearth_mail -d hearth_mail --no-owner --exit-on-error
   ```

   For an earlier night, put that snapshot's ID from the list in place
   of `latest` and leave `--tag database` out.

5. Start the mail server and have it read every message once:

   ```sh
   docker compose up -d --wait
   docker compose exec -T server hearth-mail --config /etc/hearth-mail/config.json --store-check full
   ```

   The last line should end with "Nothing wrong."

6. Start Hearth. Then select Check now in Administration > Mailboxes,
   Members. People's mail programs go on with the app passwords they
   have.
7. Turn the nightly timer on again ([Saving every
   night](#saving-every-night)).

To put back only the mail, on a server where Hearth still runs, stop the
mail server and empty its database first, then go on from step 4:

```sh
cd /srv/hearth-mail
docker compose down
docker volume rm hearth-mail_pg
```

> Warning: `docker volume rm` deletes all mail on the server. Check first
> that `restic snapshots` lists the copy you want.

### When the two copies are from different moments

The two are saved some time apart, and nothing has to line up:

- Mail that arrived after the mail was saved is lost, whatever Hearth's
  copy holds.
- Someone who joined between the two has an account and no mailbox. Check
  now makes the mailbox again, empty.
- An app password made after Hearth was saved no longer works. Its owner
  makes a new one.
- When the mail's copy is the newer one, a mailbox can be there whose
  person is not. It is listed with No Hearth account, and you assign it
  once the person is back ([Giving a person several
  mailboxes](mailboxes.md#giving-a-person-several-mailboxes)).
