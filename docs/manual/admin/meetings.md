# Setting up meeting services

Members can connect their own Google Meet, Zoom, Microsoft Teams or
Webex account in [Settings > Meetings](../user/settings.md#meetings).
For a meeting server of your own, connect [BigBlueButton](#configuring-bigbluebutton),
[Jitsi Meet](#configuring-jitsi-meet) or [plugNmeet](#configuring-plugnmeet).
You choose which services to offer. All seven are off by default.
Check that your installed release includes the service you want.

For scheduling, [turn on Talk](calls.md) for the invitation page and
lobby. Set `TALK=true` and choose `TALK_SEALED_COPY_DEFAULT`. LiveKit
is needed only for calls hosted in Talk. With scheduling off, people
can still manage their accounts in Settings.

Members can select a service for a
[single event](../user/calendar.md#adding-a-video-meeting-to-an-event)
or a [booking page](../user/calendar.md#creating-a-booking-page).
Each booking gets its own Hearth invitation. A page keeps the selected
member account or [BigBlueButton](#configuring-bigbluebutton) server
until the owner chooses another one. A page set to
[plugNmeet](#configuring-plugnmeet) uses the
installation’s current server for each new booking. Existing bookings
keep their original connection. Changing the server can prevent people
from joining or moving those bookings. Finish them first.
With a recorder on that server, a page can also allow recording; see
[Recording plugNmeet meetings](#recording-plugnmeet-meetings).

If the original meeting account or server is unavailable, Calendar and
CalDAV reject a new time for that booking. Turning off Talk can also
disable the connection. Owners can still edit notes or cancel.
Use Reconnect if offered or restore the original server. After
Disconnect, even connecting the same account again creates a new
connection. Cancel the appointment and book again to use it.

## Limiting how long meetings last

There is no limit until you set one.

1. Go to Administration > Meetings.
2. Type the minutes under Longest meeting (minutes). Leave it empty for
   no limit.
3. Select Save.

A group ([Managing groups](users.md#managing-groups)) and a person
([Setting the longest meeting](users.md#setting-the-longest-meeting)) can
have their own. The person's own applies first, then the largest of
their groups', then this one. The organiser's limit holds for everyone
in the meeting.

- Calendar refuses a meeting planned for longer, whichever service holds
  it. An event saved before the limit can still be changed in other ways.
- A booking page offers no meeting longer than its owner's limit. In
  person, phone calls and the owner's own video link have none.
- A Hearth Talk meeting ends when its call has run for the limit. Its
  link still opens, and people can start again. Everyone in the call sees
  the time ten minutes before.
- BigBlueButton ends a meeting itself after the limit. The Hearth link
  opens a new one until the link stops working.
- plugNmeet, Jitsi Meet, Zoom, Google Meet, Teams and Webex are held to
  it only when a meeting is planned. Hearth does not end their meetings.

Calls in chats and interviews have no limit. A change made in a calendar
app over CalDAV is not refused.

## Registering an application

1. Set `PUBLIC_URL` to the HTTPS origin people use to sign in.
2. [Protect the callback at your proxy](install.md#keeping-sign-in-addresses-private)
   before you start a sign-in.
3. Register a confidential web application with each provider you
   choose. Use separate registrations for meetings and mail.
4. Enter the exact callback address for that provider, replacing
   `hearth.example.org` with your host. Keep any nonstandard port.
5. Grant the permissions below and complete any approval the provider
   or the organisation requires for the intended users.

| Provider | Redirect URI |
| --- | --- |
| Google Meet | `https://hearth.example.org/api/v1/meeting-connections/google_meet/callback` |
| Zoom | `https://hearth.example.org/api/v1/meeting-connections/zoom/callback` |
| Microsoft Teams | `https://hearth.example.org/api/v1/meeting-connections/teams/callback` |
| Webex | `https://hearth.example.org/api/v1/meeting-connections/webex/callback` |

Use the addresses as written, without a trailing slash, query string
or fragment. Each person grants access in their own browser. The
server can renew access while the person is away. Allow outbound HTTPS
from Hearth to the chosen provider's identity and meeting APIs.

### Google Meet

Enable the Google Meet REST API. Choose a
[web application client](https://developers.google.com/identity/protocols/oauth2/web-server)
and set up Google's consent screen for your audience. Hearth requests
`openid`, `email` and
`https://www.googleapis.com/auth/meetings.space.created` with offline
access. The [Meet permission](https://developers.google.com/workspace/meet/api/guides/authenticate-authorize)
covers spaces created by this application. It is sensitive. For an
external audience, check Google's
[verification requirements](https://developers.google.com/identity/protocols/oauth2/production-readiness/sensitive-scope-verification)
before making the app available.

### Zoom

Choose a [user-managed OAuth app](https://developers.zoom.us/docs/integrations/create/).
Use its server-side client ID and secret. Add the callback to the
[OAuth allow list](https://developers.zoom.us/docs/build-flow/basic-info/oauth-info/)
and turn on strict matching.

Choose the [granular user scopes](https://developers.zoom.us/docs/integrations/oauth-scopes-granular/)
`user:read:user`, `meeting:write:meeting`, `meeting:update:meeting` and
`meeting:delete:meeting`. These permit reading the signed-in user's
identity and creating, updating and deleting meetings on that user's
behalf. Leave out the admin and master scopes. A Zoom account may need
[Marketplace approval](https://developers.zoom.us/docs/integrations/end-user-auth/).

### Microsoft Teams

Register a Web redirect in Microsoft Entra. Hearth uses the
[organisations endpoint](https://learn.microsoft.com/en-us/entra/identity-platform/howto-convert-app-to-be-multi-tenant)
for work or school accounts. Choose accounts in any organisational
directory. Personal Microsoft accounts are unsupported.

Use delegated Microsoft Graph permissions. `User.Read` identifies the
member and their [organisation](https://learn.microsoft.com/en-us/graph/api/organization-list).
`OnlineMeetings.ReadWrite` permits access to the user's
[online meetings](https://learn.microsoft.com/en-us/graph/api/application-post-onlinemeetings).
Hearth also requests [`offline_access`](https://learn.microsoft.com/en-us/entra/identity-platform/scopes-oidc#the-offline_access-scope).
Leave out application permissions. Check consent policy with each
organisation before inviting its members.

### Webex

Create an [integration](https://developer.webex.com/docs/integrations)
at developer.webex.com and add the callback as its redirect URI. Use its
client ID and secret. Choose the scopes `meeting:schedules_write`,
`meeting:schedules_read` and `spark:people_read`: they permit
scheduling, changing and cancelling the signed-in member's meetings and
reading who they are. Webex issues a refresh token to every integration.
A Webex site's administrator may need to allow integrations for its
members.

Hearth schedules one Webex meeting per occurrence, never a recurring
series, with joining before the host and automatic recording off. Webex
needs a future start and at most 24 hours, as Zoom does. Guests join
through the meeting's page on the host's Webex site, whose lobby the
host controls.

## Administration, Meetings

Administration > Meetings lists every meeting service: Hearth Talk's
calls, BigBlueButton, Jitsi Meet, plugNmeet, Zoom, Google Meet,
Microsoft Teams and Webex. Each card says On or Not set up, and where
its settings come from: Server settings (the environment and secret files below) or
Administration.

- For a server Hearth calls itself (Talk's LiveKit,
  BigBlueButton, Jitsi Meet, plugNmeet), the card shows the server's address and
  a Test connection button. The test makes one signed, read-only
  request (for Jitsi Meet, which has no API to sign for, it loads the
  server's front page) and reports OK with the time it took, or what went wrong: no
  answer in time, could not connect, certificate not trusted, or
  refused (a wrong key or secret, or an answer that is not the
  service's). One service can be tested every few seconds. For
  BigBlueButton servers behind a load balancer the test does more: see
  [Several servers with Scalelite](#several-servers-with-scalelite).
- For Zoom, Google Meet, Teams and Webex, the card shows how many members
  have connected an account through the current app registration, and
  the callback address to register with the provider, with Copy.
- For a service not set up, the card names the server settings that
  turn it on.

### Setting up a service on this page

You can enter a service's settings with Set up instead of in the
server settings. The fields are the same settings, checked by the same
rules. Secrets (API secrets, shared secrets, client secrets) are stored
encrypted with the master key and never shown again: the field shows
Saved, typing a new value replaces it, an empty field keeps it, and
the bin button removes it. Remove forgets the service's saved
settings. Each change is in the [audit log](audit.md) by setting name,
never by value.

When a service is switched off, booking pages stop offering it. A page
that offered nothing else takes no bookings, and its owner sees which
service is missing under Appointments. Meetings already made with it say
on their Hearth page that the service is no longer available. Ask owners
to set those meetings up again before you switch it off.

Saved settings apply when Hearth next starts: the card says Applies
after restart until then. Restart every Hearth process (web and jobs
when they run apart). Settings in the server settings always win: a
service set there shows them read-only and cannot be changed here. Talk's
LiveKit is set in the server settings only.

## Supplying the settings

Use the [meeting account settings](configuration.md#meeting-accounts)
for each service. Keep the secret in a file readable only by the
Hearth service user, UID 65532 in the image. Keep the value out of the
compose file, environment, command line and version control.

### Connecting with Docker Compose

For Zoom, put the client secret in
`secrets/conference-zoom-client-secret`. Set the owner and permissions
in the Compose folder.

```sh
sudo chown 65532:65532 secrets/conference-zoom-client-secret
sudo chmod 400 secrets/conference-zoom-client-secret
```

In the [quick start](quick-start.md#writing-the-compose-file), add the
two settings below to `x-hearth-environment`. Keep `environment: *env`
under `services.hearth`. In the
[longer example](install.md#writing-the-compose-file), put them in
`services.hearth.environment`. Replace the sample ID with your client ID.

```yaml
CONFERENCE_ZOOM_CLIENT_ID: example-zoom-client
CONFERENCE_ZOOM_CLIENT_SECRET_FILE: /run/hearth/conference-zoom-client-secret
```

Append this entry to `services.hearth.volumes`.

```yaml
- type: bind
  source: ./secrets/conference-zoom-client-secret
  target: /run/hearth/conference-zoom-client-secret
  read_only: true
  bind:
    create_host_path: false
```

For Google Meet, Teams and Webex use their own settings and distinct
files.
If you [run web and jobs separately](install.md#running-background-work-apart),
give both roles and any rollout bridge the same settings and mounts.
Keep jobs running to create and update meetings after each save.

Check the configuration without printing the values and start Hearth.

```sh
docker compose config --quiet
docker compose up -d
```

If you replace only a secret file on a running installation, run
`docker compose up -d --no-deps --force-recreate hearth`. Include
`hearth-jobs` if it runs separately.

### Connecting on Kubernetes

In the [chart values](install.md#installing-on-kubernetes), set
`publicURL` to your HTTPS origin. Put the client ID under `config` and
mount the matching Secret through `secrets.files`. Create the Secret
in the Hearth namespace before installing or upgrading the chart.
Leave off `roles` so web, jobs and the migration Job see the same files.
Restart both Deployments after replacing the contents of a Secret.
The [proxy precautions](install.md#keeping-sign-in-addresses-private)
apply at the ingress controller and any load balancer too.

## Checking and removing access

1. Sign in to Hearth as a member and open Settings > Meetings.
2. Select Connect for the chosen service and approve the request
   in the same browser within ten minutes.
3. Check the account and its status in Hearth. Select Refresh for
   the latest saved status.

The list shows the saved status without contacting the provider.
Hearth encrypts the saved tokens using its
[master key](encryption.md). A successful sign-in checks the account's
identity. It does not test the provider's meeting licence or create a
test meeting.

To check scheduling, create a future event without attendees. Choose
the connected account under Video meeting. Save the event and select
Join. The Hearth page checks the meeting's status.
If setup is pending, check that jobs can reach the provider. If Hearth
cannot confirm creation, check the provider account before retrying.
Remove the meeting link from the event afterwards.

When a provider refuses a meeting for good, or Hearth cannot tell
whether it was made, the server log has a warning "conferences: meeting
not created" with the meeting's number, the provider and the reason,
and the organiser gets a notification that opens Meeting accounts.
Retries still due are not reported.

Hearth uses a Google Meet space for the meeting. Calendar keeps the
title and schedule. Zoom, Microsoft Teams and Webex receive the title and
times. Closing the Hearth invitation restricts access through Hearth.
Google can end the active conference while leaving the Meet space and
its address valid.
Check the provider as well, especially if a connection was removed.
The [lobby](../user/talk.md#the-lobby) cannot protect a provider link
someone has already copied.

To turn a provider off, remove its client ID, file setting and mount
together. Recreate the containers or upgrade the chart. Saved
accounts then show Unavailable. People can still disconnect them
after you turn off the last provider.
Changing the client ID or callback also leaves earlier connections
unavailable. Rotating only the secret keeps the same registration.

Reconnect uses the same provider account. To switch accounts, select
Disconnect first. This removes the credentials from Hearth. Revoke
the app at the provider as well to withdraw its permission there.
Existing meetings stay at the provider. A new connection does not
take over meetings tied to an earlier one.

## Configuring BigBlueButton

BigBlueButton uses one address and its shared API secret: a server, or
[several behind Scalelite](#several-servers-with-scalelite). It has no
per-person consent or callback. Set the
[BigBlueButton connection](configuration.md#optional-bigbluebutton-connection)
on every role. Check that the server supports
[SHA-256 API checksums](https://docs.bigbluebutton.org/development/api/).
Use an HTTPS host separate from Hearth. Keep signed API requests and
browser session links out of the meeting server's logs too.

### Preparing the BigBlueButton server

BigBlueButton needs a server of its own: its installer takes the ports 80
and 443. Look at its
[requirements](https://docs.bigbluebutton.org/administration/install/#minimum-server-requirements)
before you order one. Version 4.0 asks for Ubuntu 24.04, 8 processor cores
and 16 GB of memory.

1. Point a host name such as `class.example.org` at the server.
2. Install BigBlueButton by
   [its own guide](https://docs.bigbluebutton.org/administration/install/).
   Hearth takes the place of Greenlight, so leave Greenlight out.
3. If a firewall stands in front, open TCP 80 and 443, TCP and UDP 3478,
   and UDP 16384 to 32768.
4. On that server, check the installation and show its address and secret:

   ```sh
   sudo bbb-conf --check
   sudo bbb-conf --secret
   ```

### Connecting Hearth to BigBlueButton

`BIGBLUEBUTTON_URL` is the address without `/bigbluebutton/`. For
[Compose](#connecting-with-docker-compose), put the secret alone in
`secrets/bigbluebutton-secret`, with the same owner and permissions as the
Zoom file there. Add the settings to the environment:

```yaml
BIGBLUEBUTTON_URL: https://class.example.org
BIGBLUEBUTTON_SECRET_FILE: /run/hearth/bigbluebutton-secret
```

Append this entry to `services.hearth.volumes`:

```yaml
- type: bind
  source: ./secrets/bigbluebutton-secret
  target: /run/hearth/bigbluebutton-secret
  read_only: true
  bind:
    create_host_path: false
```

Run `docker compose up -d`, then choose Test connection on the
BigBlueButton card in Administration > Meetings. You can also enter both
settings [on that page](#setting-up-a-service-on-this-page) instead.

On [Kubernetes](#connecting-on-kubernetes), put `BIGBLUEBUTTON_URL` in
`config` and `BIGBLUEBUTTON_SECRET_FILE` in `secrets.files`.

To remove the connection, take the settings and the file out again and run
`docker compose up -d`. Past meetings stay listed; see
[what happens to the others](#setting-up-a-service-on-this-page).

### Meetings with BigBlueButton

With Talk enabled, choose BigBlueButton when creating a single event
or a booking page. Hearth's lobby is the only wait: whoever is let in
there goes straight into the meeting, and only the organiser moderates.
The address a person's browser then shows works for that person and that
meeting until the meeting ends, or until the organiser removes them and
prevents them from rejoining. Someone given that address could come in under
their name, so share only the Hearth invitation.
Rotating the secret on the same origin keeps its identity. After a
change of origin, ask owners to review their events and explicitly
select the replacement server for future bookings.

### Recording BigBlueButton meetings

BigBlueButton normally makes a web page of a recording. Hearth saves the
one video file that BigBlueButton's `video` format makes of the slides,
cameras and shared screen (1280 by 720).

1. Turn recording on at the server, and add the
   [video format](https://docs.bigbluebutton.org/administration/customize#install-additional-recording-processing-formats)
   (the package `bbb-playback-video`). Leave out the `presentation`
   format unless you need it: each format takes its own time.
2. Let only Hearth fetch recordings. BigBlueButton gives a recording to
   anyone who has its address. In the server's web server, allow
   `/playback/video/` from Hearth's address alone.
3. Set [BIGBLUEBUTTON_RECORDING](configuration.md#bigbluebutton_recording)
   to `true` and restart Hearth.

The server starts on the video when the meeting is over. Hearth's jobs
ask for finished ones every minute, save each to the organiser's Files,
notify them and have the server delete it. BigBlueButton then moves its
copy and the raw material aside; its own daily clean-up removes them
later. Look at that clean-up's
[settings](https://docs.bigbluebutton.org/administration/privacy) to
shorten the time.

### Several servers with Scalelite

A meeting always runs on one BigBlueButton server. When one is too small
for all your meetings, [Scalelite](https://github.com/blindsidenetworks/scalelite)
stands in front of several and puts each new meeting on the one with the
least to do. Hearth talks to Scalelite as to a single server. Two things
differ: people's browsers go on to the server their meeting is on, and
Scalelite keeps the recordings.

Set up Scalelite by its own guide. Then check these points in its
settings (`/etc/default/scalelite`):

- Give every BigBlueButton server a public HTTPS name, and add it to
  Scalelite with that name, as in
  `https://bbb1.class.example.org/bigbluebutton/api`.
- `LOADBALANCER_SECRET` is the shared secret Hearth uses, not the secret
  of any one server. For a secret of Hearth's own, add one to
  `LOADBALANCER_SECRETS`.
- If you set `LOADBALANCER_CHECKSUM_ALGORITHM`, include `SHA256`.
- Leave alone what Hearth decides for its meetings. The lists
  `OVERRIDE_CREATE_PARAMS` and `CREATE_EXCLUDE_PARAMS` must not name
  `guestPolicy`, `allowRequestsWithoutSession`, `record`,
  `allowStartStopRecording`, `autoStartRecording` or `maxParticipants`,
  and the two for join must not name `redirect`, `userID`, `role`,
  `fullName` or `createTime`.
- `MAX_MEETING_DURATION`, if set, ends longer meetings early.

In Hearth:

1. Set `BIGBLUEBUTTON_URL` to Scalelite's address and
   `BIGBLUEBUTTON_SECRET_FILE` to the file with its secret.
2. Set [BIGBLUEBUTTON_JOIN_HOSTS](configuration.md#bigbluebutton_join_hosts)
   to the names of the servers behind it, or to `*.class.example.org` for
   every name below one. Hearth sends people to no other server. In
   Administration > Meetings the field is Servers behind a load balancer.
3. Restart Hearth, then select Test connection.

With a load balancer the test also opens a room, joins it as a person
would and ends it. OK is followed by the server the room was on. Server
not listed names the one missing from your list. The test sees one server
at a time, so compare the list with Scalelite's when you add servers. No
server is free means that Scalelite has none enabled and online.

If you put Scalelite at the address your single server had, meetings and
booking pages already made stay valid. Give the server itself a new name
first, and let running meetings end.

To record:

1. On every BigBlueButton server, turn recording on and add the `video`
   format, as [above](#recording-bigbluebutton-meetings).
2. On every server, install Scalelite's
   [transfer script](https://github.com/blindsidenetworks/scalelite/tree/master/bigbluebutton)
   with `delete_recording: true` in `scalelite.yml`, so no copy stays
   there, and switch off that server's own playback pages as its guide
   says.
3. In Scalelite set `PROTECTED_RECORDINGS_ENABLED=true`. A recording is
   then given out only for a one-time token, which only those with the
   secret can ask for. Without it, anyone who has a recording's address
   can open it: allow `/video/` and `/playback/video/` from Hearth's
   address alone.
4. Keep `video` in `RECORDING_PLAYBACK_FORMATS`, where it is by default,
   and the recordings on Scalelite's own disk. Hearth cannot fetch them
   from S3 and CloudFront.
5. Set `BIGBLUEBUTTON_RECORDING` to `true` and restart Hearth.

Hearth saves each video to the organiser's Files and has Scalelite delete
it, as with a single server.

## Configuring Jitsi Meet

Jitsi Meet uses one server the installation chooses. Like
BigBlueButton it has no per-person account or callback. Set the
[Jitsi connection](configuration.md#optional-jitsi-meet-connection)
on every role. Each Hearth meeting gets its own unguessable room
name, and the name changes whenever the meeting moves or ends.

Use your own server with
[token authentication](https://jitsi.github.io/handbook/docs/devops-guide/devops-guide-docker/#authentication)
(`ENABLE_AUTH=1`, `AUTH_TYPE=jwt`, `JWT_APP_ID` and `JWT_APP_SECRET`
in docker-jitsi-meet). Give Hearth the same app ID and secret. After
admission in the Hearth lobby, each person receives a link with their
own signed token, valid for five minutes, for that one room. Only the
organiser joins as moderator. Without a token, nobody can open a room
on the server.

Without the app ID and secret, Hearth sends people to the room by name
alone. Anyone who learns the name can join while the meeting runs, and
Hearth cannot close a room. Jitsi's own `https://meet.jit.si` is such
a public server: Administration > Meetings marks it Public server.
Use it only to try the feature.

For [Compose](#connecting-with-docker-compose), follow the same steps
as for Zoom with `JITSI_URL`, `JITSI_APP_ID` and
`JITSI_APP_SECRET_FILE`. On [Kubernetes](#connecting-on-kubernetes),
put `JITSI_URL` and `JITSI_APP_ID` in `config` and
`JITSI_APP_SECRET_FILE` in `secrets.files`.

Administration > Meetings shows the server's address. Test connection
loads its front page once and reports only whether it answered.
Changing `JITSI_URL` or `JITSI_APP_ID` makes earlier meetings and
booking pages unavailable, as with a BigBlueButton origin change.
Rotating only the secret keeps them.

## Configuring plugNmeet

You can offer plugNmeet for individual calendar events and bookings.
Check that your installed release includes the plugNmeet connection.
[Turn on Talk](calls.md#turning-talk-on) first. Talk calls and meetings keep
their own media service. People joining a plugNmeet room use the
meeting server's web client. They share their display names and media
with that server.

### Preparing the plugNmeet server

1. Install the [plugNmeet server and web client](https://www.plugnmeet.org/docs/installation)
   or use an existing installation. Give the web client and its API a
   dedicated HTTPS origin, such as `https://meet.example.org`. Use a
   different hostname from Hearth.
2. Check the [media and TURN ports](https://www.plugnmeet.org/docs/firewall)
   from outside your network. Both IPv4 and IPv6 records, if present,
   must point at a working listener. The meeting browser needs secure
   connections to the media and messaging services too.
3. Read the API key and secret from the meeting server's client settings.
   Use the plugNmeet values. The LiveKit key and secret belong to the
   media server only. Keep the two plugNmeet values in separate files
   on the Hearth server.
4. Under `client.webhook_conf` on the meeting server, turn on signed
   notifications and set the URL for your Hearth installation. Keep
   per-meeting callbacks off. Restart the provider after changing its
   configuration.

For a Hearth server at `https://hearth.example.org`, the provider's
settings include the following entries.

```yaml
client:
  webhook_conf:
    enable: true
    url: https://hearth.example.org/api/v1/meetings/plugnmeet/hook
    enable_for_per_meeting: false
analytics_settings:
  enabled: false
```

Check that the sender verifies the destination's certificate and
hostname. If it does not, send notifications through a local proxy
that verifies both and forwards only the
[signed callback](api.md#plugnmeet-notifications) to Hearth. Keep
tokens, meeting links and request bodies out of access and error logs
on both servers. Follow the [proxy examples](install.md#keeping-sign-in-addresses-private)
for your installation.

### plugNmeet with Docker Compose

In your Compose folder, put the key in `secrets/plugnmeet-api-key`
and the secret in `secrets/plugnmeet-api-secret`. The secret must be
at least 32 bytes. Each file contains just its value. Make them
readable only by the container user.

```sh
sudo chown 65532:65532 secrets/plugnmeet-api-key secrets/plugnmeet-api-secret
sudo chmod 400 secrets/plugnmeet-api-key secrets/plugnmeet-api-secret
```

Add the three settings below to `x-hearth-environment` in the
[quick start](quick-start.md#writing-the-compose-file) or to
`services.hearth.environment` in the
[longer example](install.md#writing-the-compose-file). Keep the
other settings, including the two [Talk settings](calls.md#turning-talk-on).

```yaml
PLUGNMEET_URL: https://meet.example.org
PLUGNMEET_API_KEY_FILE: /run/hearth/plugnmeet-api-key
PLUGNMEET_API_SECRET_FILE: /run/hearth/plugnmeet-api-secret
```

Append these two mounts to `services.hearth.volumes`. If you run
background jobs separately, give the jobs container the same settings
and mounts.

```yaml
- type: bind
  source: ./secrets/plugnmeet-api-key
  target: /run/hearth/plugnmeet-api-key
  read_only: true
  bind:
    create_host_path: false
- type: bind
  source: ./secrets/plugnmeet-api-secret
  target: /run/hearth/plugnmeet-api-secret
  read_only: true
  bind:
    create_host_path: false
```

For a private certificate authority, add another read-only mount for
the PEM bundle. Set [PLUGNMEET_CA_FILE](configuration.md#plugnmeet_ca_file)
to the mounted path inside the container.

Check the configuration without printing the values and apply it.

```sh
docker compose config --quiet
docker compose up -d
```

If you replace a file on a running installation without changing
the Compose settings, run
`docker compose up -d --no-deps --force-recreate hearth`.
Include `hearth-jobs` in that command if it runs separately.

### plugNmeet on Kubernetes

Create a Secret called `hearth-meetings` in the Hearth namespace
with the two keys shown below. Add these entries to your existing
[chart values](install.md#installing-on-kubernetes) for all roles.
Leave off `roles` so web, jobs and the migration Job see the files.
Apply the updated values and wait for the web and jobs pods to be ready.

```yaml
config:
  PLUGNMEET_URL: https://meet.example.org
secrets:
  files:
    PLUGNMEET_API_KEY_FILE: {secret: hearth-meetings, key: plugnmeet-api-key}
    PLUGNMEET_API_SECRET_FILE: {secret: hearth-meetings, key: plugnmeet-api-secret}
```

With a private certificate authority, also mount the CA certificates
and set [PLUGNMEET_CA_FILE](configuration.md#plugnmeet_ca_file).
Browsers need to trust the meeting server too.
After replacing the contents of a Secret, restart both Deployments.

### Checking a plugNmeet meeting

1. In Calendar, create an event that does not repeat. Choose
   plugNmeet under Video meeting and save.
2. Open the saved event and select Join. Keep the Hearth page open.
   The meeting opens in a new tab after you select Join there.
3. Open the Hearth invitation in a private browser window. Enter a
   name and join. With the lobby on, select Let in on the organiser's
   Hearth page.
4. Check sound and video both ways. Test once from another network.
5. On the Hearth page, select End meeting and confirm. Check that the
   invitation no longer admits anyone.
6. In Appointments, create a booking page and select plugNmeet under
   How to meet. Make a test booking, change its time, then cancel
   it. Check the event and the invitation after each change.

Share the Hearth invitation. A private address in the meeting tab
expires and can give another person your place in the meeting.
If the new tab is blocked, allow pop-ups for Hearth and select Join
again. If the meeting service is unavailable, check the URL, certificate,
credentials and both services' logs before retrying.

### Recording plugNmeet meetings

Recording is off unless you turn it on. It needs plugNmeet's recorder
beside the meeting server, which joins a room as a hidden browser and
writes an MP4 there:

1. Install [plugnmeet-recorder](https://www.plugnmeet.org/docs/installation/recorder)
   with the same API key, secret and NATS settings as the server, and
   the server's `recording_files` folder as its storage. Give it its own
   shared memory (about 1 GB). Each recording running uses 1 to 2 CPU
   cores while it records and converts; set its `max_limit` to what the
   host can spare (one on a 4-core host).
2. Send the server's webhook to Hearth (above). Hearth reads
   `recording_proceeded` to learn a recording is ready, and also asks
   the server every minute for recordings it may have missed.
3. Set [PLUGNMEET_RECORDING](configuration.md#plugnmeet_recording) to
   `true` and restart Hearth.

Organisers then see Allow recording on a plugNmeet meeting's page and in
a booking type. Off by default; turning it on moves the meeting to a
new room that allows recording. A moderator starts the recording in
the meeting. Within a few minutes of its end, Hearth's jobs download it
with a short-lived download token, save it to the organiser's Files
under Recordings (it counts against their quota; files over 8 GB are
refused; a full quota is said at the first try), notify them, list it
on the meeting and the event, and delete it on the meeting server. A
download that fails is retried with a growing wait for about half a
day, then the organiser is told and the file is left for the server's
own clean-up. Keep one: for example a `tmpfiles.d` rule that removes
recordings older than seven days. The two servers' clocks may differ by
up to 30 seconds; beyond that Hearth refuses the server's notifications.
Use Valkey 9 or Redis 7.4 or later for the meeting server's cache: with
an older one, polls with a time limit fail.

To check the recorder without people, start a disposable room, have a
headless browser join it as moderator, start and stop a recording, and
confirm the file appears, downloads and deletes through the API.

Finish or cancel outstanding meetings before removing the connection
or changing the API key or host. The server keeps the original
connection with each meeting. Removing the
[connection settings](configuration.md#optional-plugnmeet-connection)
turns off new plugNmeet meetings.
