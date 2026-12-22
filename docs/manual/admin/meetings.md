# Setting up meeting accounts

Members can connect their own Google Meet, Zoom or Microsoft Teams
account in [Settings > Meetings](../user/settings.md#meetings). You
choose which services to offer. All three are off by default.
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
[plugNmeet](configuration.md#optional-plugnmeet-connection) uses the
installation’s current server for each new booking. Existing bookings
keep their original connection. Changing the server can prevent people
from joining or moving those bookings. Finish them first.
With a recorder on that server, a page can also allow recording; see
[Recording plugNmeet meetings](calls.md#recording-plugnmeet-meetings).

If the original meeting account or server is unavailable, Calendar and
CalDAV reject a new time for that booking. Turning off Talk can also
disable the connection. Owners can still edit notes or cancel.
Use Reconnect if offered or restore the original server. After
Disconnect, even connecting the same account again creates a new
connection. Cancel the appointment and book again to use it.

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

For Google Meet and Teams use their own settings and distinct files.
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
title and schedule. Zoom and Microsoft Teams receive the title and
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

BigBlueButton uses one server and its shared API secret. It has no
per-person consent or callback. Set the
[BigBlueButton connection](configuration.md#optional-bigbluebutton-connection)
on every role. Check that the server supports
[SHA-256 API checksums](https://docs.bigbluebutton.org/development/api/).
Use an HTTPS host separate from Hearth. Keep signed API requests and
browser session links out of the meeting server's logs too.

For [Compose](#connecting-with-docker-compose), follow the same steps
as for Zoom with `BIGBLUEBUTTON_URL` and `BIGBLUEBUTTON_SECRET_FILE`.
Use a separate file such as `secrets/bigbluebutton-secret` and set
the file setting to its mounted path. On
[Kubernetes](#connecting-on-kubernetes), put `BIGBLUEBUTTON_URL` in
`config` and `BIGBLUEBUTTON_SECRET_FILE` in `secrets.files`.

With Talk enabled, choose BigBlueButton when creating a single event
or a booking page. The meeting opens through the Hearth lobby.
Rotating the secret on the same origin keeps its identity. After a
change of origin, ask owners to review their events and explicitly
select the replacement server for future bookings.
