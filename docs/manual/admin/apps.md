# Native apps and push notifications

Hearth's phone and desktop apps sign in with the same steps as the web,
two-factor included. The server hands out the app builds, decides which
old builds it still accepts, and sends push notifications.

This page covers:

- the releases folder, which holds the app builds;
- problem reports sent from the apps;
- signing the contacts and calendars profile;
- refusing old builds;
- how long the apps stay signed in;
- push notifications, app links and passkeys.

For installing the apps as a person, see [Phone apps](../user/phone-apps.md)
and [Desktop sync](../user/desktop-sync.md).

> Note: The native apps have no Mail. On a phone or tablet, people read
> mail in the browser, or in the device's own mail app through
> ActiveSync when your mail server offers it.

## Distributing the apps

The Android apps are on Google Play, and people type your server's
address when they first open them. The iPhone and iPad apps are not in the
App Store yet: you send people a link to a build. [Phone
apps](../user/phone-apps.md) has the store links and the steps.

A server can hold its own builds in the releases folder. Hearth hands
them out to:

- an administrator who asks for the list
  (`GET /api/v1/apps/native/releases`);
- a signed-in person who downloads a build
  (`GET /api/v1/apps/native/release-files/<file>`, the file's path as one
  escaped part);
- a registered iPhone or iPad, through an install link a signed-in person
  asks for (`POST /api/v1/apps/native/releases/ios/install-link`). The
  link works for 15 minutes, for that one build, and needs Hearth on
  https.

### Sending someone a link to a build

On the server, run:

```sh
docker compose exec -T hearth /hearth releases link --app hearth --platform ios --days 7
```

It prints an address to send. Whoever opens it needs no account:

- on an iPhone or iPad it opens a page with the app's name, its version,
  Install, and when the link ends. An ad hoc build installs only on a
  device registered with Apple for it;
- on Android it downloads the build.

| Option | Meaning |
| --- | --- |
| `--app` | `hearth` or `talk` |
| `--platform` | `ios` or `android` |
| `--build` | the build number; the newest when left out |
| `--days` | how long the link works, 1 to 7 days; 7 when left out |

The link opens that one build and nothing else. Everyone who has it can
use it until it ends, so send it only to the people it is for. To end it
earlier, take the build out of `index.json`. A link that is over says so.

It needs `PUBLIC_URL` on https and `APP_RELEASES_DIR`. The audit log
says that a link was made (App link created), for which build and until
when. Hearth keeps no copy of the link and leaves it out of its logs.

> Note: If your reverse proxy writes an access log, that log holds the
> addresses people open, these links among them.

### Configuring the releases folder

Hearth only reads the builds; a release script on the host writes them.
Mount the folder read-only and name it:

```yaml
    environment:
      APP_RELEASES_DIR: /data/app-releases
    volumes:
      - ./data/app-releases:/data/app-releases:ro
```

The folder holds:

- `index.json`: `{"schema": 1, "releases": [...]}`, newest first. Each
  release has platform, version, build, commit, date, file, sha256, size,
  signer and bundleId.
- `update-android.json` and `update-ios.json`: the latest builds'
  manifests, each with a `.sig` file beside it holding a base64 Ed25519
  signature over the exact bytes.
- the builds, under `android/` and `ios/`.

Write a new `index.json` beside the old one and rename it into place;
Hearth reads it again when it changes.

> Note: Without `APP_RELEASES_DIR`, there are no builds to hand out.

## Reading problem reports

When something fails in an app, the person can send a problem report
from the app. It holds what they wrote and what the app adds: the kind
of error and its code, never a file's name or content. Nothing is sent
on its own: the app notes failures on the device until the person
chooses Report a problem in its Settings. Without a connection, the app
offers the device's share sheet instead.

Administration > Problem reports lists the reports, newest first, with
who sent each, when, and the app's platform, version, build and device.

- Delete removes a report once it is dealt with.

> Note: Hearth deletes reports after 30 days.

## Signing the contacts and calendars profile

On an iPhone, iPad or Mac, the Hearth app adds the device's own
Contacts, Calendar and Reminders accounts with a configuration profile.
Unsigned, the install screen shows Unsigned. Signed, it shows Verified
with the certificate's name. Both install the same accounts.

A small service of its own, hearth-signer, signs the profile, so Hearth
never holds the signing key. It signs only a profile that adds Contacts
and Calendar accounts for your server and mail accounts on your Hearth
Mail server, over https, and nothing else.

Administration > Profile signing shows what the signer has and lets you
choose what signs:

- Server certificate: your server's own TLS certificate, as your reverse
  proxy got it (Let's Encrypt, for example). This is the default and
  needs no Apple account. It is used only when the certificate is
  publicly trusted for your server's name; a self-signed certificate is
  not used.
- Uploaded certificate: a .p12 or .pfx file with its password, or PEM
  text with the certificate, its chain and its key. Choose file, enter
  the password, then select Upload. The signer keeps it; Hearth keeps no
  copy. Remove forgets it and the server certificate signs again.
- Unsigned: profiles are not signed.

> Note: When the chosen certificate cannot sign, when Unsigned is chosen,
> or when no signer is set up, the profile is served unsigned.

When the signer is set up but refuses the profile or does not answer,
the download fails with "The profile could not be signed", and the
reason is in Hearth's log. The profile is never served unsigned then.
Fix the signer, and the person selects Add again.

### Running the signer

The signer runs as its own container, on a network that only Hearth's
web process shares, and both read the same secret file. These steps use
the folder and the compose file of the [quick
start](quick-start.md#writing-the-compose-file).

1. Build its image from the source of your Hearth release:

   ```sh
   docker build -t hearth-signer -f deploy/signer/Dockerfile \
     https://github.com/ifedan-ed/hearth.git#<tag>
   ```

2. Make the secret, readable by Hearth (65532) and the signer (65533)
   only, and a folder for the certificate:

   ```sh
   cd /srv/hearth
   (umask 077 && set -C && openssl rand -hex 32 > secrets/signer-secret)
   sudo chown 65532:65533 secrets/signer-secret
   sudo chmod 440 secrets/signer-secret
   mkdir -p signer-cert
   ```

   Put the certificate chain and its key in `signer-cert` as
   `fullchain.pem` and `privkey.pem`, owned by 65533.

3. Add the signer to the compose file, with your names:

   ```yaml
     hearth-signer:
       image: hearth-signer
       restart: unless-stopped
       environment:
         SIGNER_DOMAIN: hearth.example.org
         SIGNER_MAIL_HOST: mail.example.org
         SIGNER_SECRET_FILE: /run/secrets/signer-secret
         SIGNER_STATE_DIR: /state
         SIGNER_CERT_FILE: /cert/fullchain.pem
         SIGNER_KEY_FILE: /cert/privkey.pem
       volumes:
         - ./signer-cert:/cert:ro
         - ./secrets/signer-secret:/run/secrets/signer-secret:ro
         - signer-state:/state
       networks: [signing]
       read_only: true
       cap_drop: [ALL]
   ```

   Add `signer-state:` under `volumes` at the foot of the file, and under
   `networks` there:

   ```yaml
     signing:
       internal: true
   ```

4. In the `hearth` service, add `signing` to its networks (`networks:
   [default, signing]` when it has none yet) and mount the secret:

   ```yaml
       volumes:
         - ./secrets/signer-secret:/run/hearth/signer-secret:ro
   ```

5. Add to `x-hearth-environment`, then run `docker compose up -d --wait`:

   ```yaml
     SIGNER_URL: http://hearth-signer:8090
     SIGNER_SECRET_FILE: /run/hearth/signer-secret
   ```

The signer's settings:

| Setting | Meaning |
| --- | --- |
| SIGNER_DOMAIN | Your server's host name (required) |
| SIGNER_MAIL_HOST | Your Hearth Mail server's host name, such as `mail.example.com`. Needed when profiles carry mail; without it, those downloads fail |
| SIGNER_SECRET_FILE | The shared secret, 32 characters or more (required) |
| SIGNER_STATE_DIR | Where the choice and an uploaded certificate are kept (required) |
| SIGNER_LISTEN | Where it listens (default `:8090`) |
| SIGNER_CERT_FILE, SIGNER_KEY_FILE | The certificate chain and the key, as PEM files |
| SIGNER_CADDY_DIR | Caddy's data directory |
| SIGNER_TRAEFIK_ACME | Traefik's acme.json |

Set one of the last three, or none: then only an uploaded certificate
signs. Mount the files read only. The signer reads them again within a
minute of a renewal.

- Caddy keeps certificates in its data directory (`/data` in its
  official image, `/root/.local/share/caddy` when it runs as root,
  `/var/lib/caddy/.local/share/caddy` for the Debian package). Its keys
  are readable by Caddy's user only. Rather than run the signer as that
  user, copy your domain's `.crt` and `.key` from
  `certificates/<issuer>/<domain>/` into a folder the signer's user
  (65533) owns after each renewal, and use SIGNER_CERT_FILE and
  SIGNER_KEY_FILE.
- Traefik keeps them in the acme.json its certificate resolver names
  (often `/letsencrypt/acme.json`): set SIGNER_TRAEFIK_ACME.
- With nginx or Apache and certbot, the files are
  `/etc/letsencrypt/live/<domain>/fullchain.pem` and `privkey.pem`. They
  are links into `/etc/letsencrypt/archive`, so mount `/etc/letsencrypt`
  whole, read only.

## Refusing old builds

When an old build can no longer work with the server, set the oldest
build number each app may have:

```yaml
NATIVE_MIN_BUILD_IOS: "120"
NATIVE_MIN_BUILD_MACOS: "40"
NATIVE_MIN_BUILD_ANDROID: "115"
```

A build below its minimum gets the answer `426 app_update_required` and
shows "Update Hearth". The iPad app counts as iOS. 0, the default,
accepts any build. The addresses the apps update through stay open to an
old build, so it can always update itself.

## How long the apps stay signed in

The apps stay signed in while they are used. An app's sign-in ends only:

- after `APP_SESSION_IDLE_DAYS` without use (180 by default);
- when the person signs out, signs out everywhere or changes their
  password;
- when the device is wiped from Hearth.

Each app shows in the person's Sessions list.

Hearth Talk, the separate chat and calls app, is signed in by the Hearth
app on the same phone: the person signs in once. Talk's sign-in shows in
the Sessions list as its own row, marked as Talk's. Signing the Hearth app
out, or ending its session from the list, also signs Talk out; signing
Talk out leaves the Hearth app signed in. Each hand-off is in the audit
log.

## Sending push notifications

Notifications reach phones as push notifications, sent straight from
Hearth to Apple and to Google. No third-party push service is involved.

### Configuring push for iPhone and iPad (APNs)

From your Apple developer account you need an APNs key (a `.p8` file),
its key ID, your team ID, and the app's bundle ID. Set all four, or
none:

```yaml
PUSH_APNS_KEY_FILE: /run/hearth/apns-key.p8
PUSH_APNS_KEY_ID: ABC123DEFG
PUSH_APNS_TEAM_ID: TEAM123456
PUSH_APNS_TOPIC: org.example.hearth
```

To make Talk's calls ring a closed iPhone, also set Hearth Talk's VoIP
topic (its bundle ID followed by `.voip`):

```yaml
PUSH_APNS_VOIP_TOPIC: org.example.hearth.talk.voip
```

A call push carries the chat, the call and the caller's name, never a
key: the app opens the call's key from the chat itself. The same setting
lets Hearth Talk show new messages (who wrote, never the words).

### Configuring push for Android (Firebase Cloud Messaging)

Set:

```yaml
PUSH_FCM_SERVICE_ACCOUNT_FILE: /run/hearth/fcm-service-account.json
```

The file is a Google service account's JSON key for the Firebase project
the Android apps belong to. Calls reach Hearth Talk on Android as
high-priority data messages through the same key.

> Note: Push works only for app builds made for the same Apple team and
> Firebase project as these keys. To check it, a signed-in app can ask
> for a test notification to its owner's phones
> (`POST /api/v1/push/test`).

## Passkeys in the apps

People sign in to Hearth and Hearth Talk with the passkeys they made on
your server, on any server. You set nothing up beyond a correct
`PUBLIC_URL` with https and a host name (not an IP address).

The passkey is asked for in one of two ways, and the app picks:

| Device | How the passkey is asked for |
| --- | --- |
| Android, when `https://<your host>/.well-known/assetlinks.json` is Hearth's | in the app |
| Any other Android phone, one without Google Play services included | on your server's page, in the browser |
| iPhone, iPad and Mac | on your server's page, in the system's own sheet. Apple allows an app to ask by itself only for addresses built into it |

On the page the person signs in as they always do on your server: a
passkey, a password with two-factor, an emailed code or your
organisation's sign-in. The page then names the app, the device, the
server and the account, and Allow brings them back to the app, signed in.
A browser that was not signed in before is signed out again after Allow or
Cancel. If the page is closed without either, that browser stays signed in,
as after any sign-in. (On iPhone, iPad and Mac the sheet keeps nothing.)

Your security policies hold here as at every sign-in. Someone whose browser
signed in before you required a second step, or your organisation's sign-in,
is told so on the page instead of being let in.

When your organisation's sign-in is on, the apps also show its button,
which opens the same page.

Each app allowed and each sign-in that follows is in the audit log ("App
allowed to sign in", "App signed in through the browser"), and the app
shows in the person's Sessions list with its device.

> Note: An app older than your server, or a server older than the app,
> does not show what the other lacks: on a server from before this page,
> an iPhone app shows no passkey button and signs in with a password or an
> emailed code.

### Checking passkeys

On the server:

```bash
docker compose exec hearth /hearth passkeys check
```

It asks your public address as a phone does and says what each result
means. A line that starts with PROBLEM keeps passkeys from working in the
apps; one that starts with "note" has a way around it.

If the server cannot reach its own public address, ask from any other
computer:

```bash
curl -i https://hearth.example.org/.well-known/assetlinks.json
curl -i https://hearth.example.org:8443/api/v1/apps/native
```

The first must answer 200 with `application/json`, name
`com.maintainer.hearth` and `com.maintainer.hearth.talk`, and not redirect. The
second (with your port, if you use one) must have `"webSignin"` in it.

### Ports, sub-domains and reverse proxies

- A port of your own (`https://hearth.example.org:8443`): passkeys work in
  the browser and on the page the apps open. A passkey belongs to the host
  name, without a port, and Google looks for `assetlinks.json` on port
  443 only. If nothing answers there, Android uses the page.
- A sub-domain (`https://files.home.example.org`): works as any other.
  Passkeys belong to that exact name: one made at `example.org` or at
  another sub-domain does not sign in here.
- A reverse proxy that answers `/.well-known/` itself (for certificates,
  or another app on the host): Android uses the page. To have the passkey
  asked for in the app, send the one address on to Hearth. In nginx:

  ```nginx
  location = /.well-known/assetlinks.json { proxy_pass http://hearth:8080; }
  ```

  In Caddy, before the rule that keeps `/.well-known`:

  ```
  handle /.well-known/assetlinks.json {
    reverse_proxy hearth:8080
  }
  ```

- A server only your own network can reach: Google cannot read the file,
  so Android uses the page. Browsers need a certificate the device trusts.
- An address that changes: passkeys belong to the old name, so people make
  new ones.

## App links

Hearth publishes `/.well-known/apple-app-site-association` and
`/.well-known/assetlinks.json` for the apps. They name both apps, with
the key of the builds you download; Google Play's builds, which carry
another key, use your server's page for passkeys and open Hearth's links in
the browser for now. Hearth links
(public links, Files, Talk, Calendar) open in the app only for the
addresses built into it; on other servers they open in the browser.

> Note: The app identities in these files are fixed in Hearth's code,
> not settings; builds under another identity need a change there.
