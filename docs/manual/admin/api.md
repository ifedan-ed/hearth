# The HTTP API

Everything the web app and the Hearth apps do goes through one HTTP API
at `/api/v1`, which scripts and other services can use too. Requests and
answers are JSON unless an operation says otherwise. The OpenAPI 3.1
document lists every operation with its parameters, its answers and the
ways it may be signed.

## Getting the OpenAPI document

The document is served by every Hearth, with no sign-in:

```sh
curl https://hearth.example.org/api/v1/openapi.json -o hearth-openapi.json
```

From the server's command line:

```sh
docker compose exec hearth /hearth openapi > hearth-openapi.json
```

Load it into any OpenAPI tool to browse it or to make a client. Each
operation has:

- `security`: the ways of signing it takes (below). An empty list means
  it needs no credentials.
- `x-access`: Hearth's rule for who may call it, such as `device`
  (signed in by any way, an app password included), `browser` (a
  browser's or an app's session), `member` (not a guest) or `admin-fresh`
  (an administrator whose password was confirmed in the last minutes).
- its answers, with `default` for errors.

The document's version is the API's version, `1`.

## Signing requests

| Way | Scheme in the document | Use it for |
| --- | --- | --- |
| App password | `appPassword` (HTTP Basic) | Scripts and devices |
| App session | `appSession` (Bearer) | Apps that sign in like the Hearth apps |
| Browser session | `session` (cookie) | The web app |
| Sync token | `syncToken` (Bearer) | The sync apps (the sync API) |
| SCIM token | `scimToken` (Bearer) | A directory provisioning accounts |
| plugNmeet signature | `plugnmeetAuthorization` or `plugnmeetHashToken` | Meeting session notifications |
| Webhook address | none: the token is in the address | Posting into a Talk chat |

Hearth has no separate personal access tokens and no OAuth
authorization server: an app password is the personal token.

### App passwords

An app password is made in Settings > App passwords
([App passwords](../user/settings.md#app-passwords)) and sent with the
username as HTTP Basic:

```sh
curl -u alex:<app password> 'https://hearth.example.org/api/v1/files/list?path=/'
```

An app password has one scope, chosen when it is made:

- Files and DAV (`dav`): the API operations that list `appPassword`,
  WebDAV, the sync apps, CalDAV and CardDAV.
- Mail (`mail`): a mail program, and the calendars and contacts of the
  same account. It opens no API operation.

Operations that list only `session` and `appSession` refuse an app
password with 403 `browser_only`: security settings, administration and
most of the web app's screens. Revoking the app password in Settings
stops it at once.

### App sessions

An app that signs in as the Hearth apps do sends `X-Hearth-Client: app`
with each sign-in step and gets a token instead of a cookie:

```sh
curl -X POST -H 'X-Hearth-Client: app' -H 'Content-Type: application/json' \
  -d '{"login": "alex", "password": "<password>"}' \
  https://hearth.example.org/api/v1/auth/signin
```

If the answer lists `pending` ways, the second step goes to the same
address family (`/auth/signin/totp` with `{"code": "123456"}`, a backup
code or a passkey). The answer with `signedIn: true` carries `token`.
Send it on every request:

```sh
curl -H 'Authorization: Bearer <token>' https://hearth.example.org/api/v1/auth/me
```

The session lasts until it is signed out (`POST /auth/signout`) or left
unused for `APP_SESSION_IDLE_DAYS`.

### Browser sessions

A browser's session is the cookie the sign-in steps set. Every request
other than GET, HEAD and OPTIONS also sends `X-CSRF-Token` with the
`csrf` value from the sign-in answer or `GET /auth/me`. Hearth refuses a
changing request whose `Origin` is another site.

### Confirming the password

Operations whose `x-access` ends in `fresh` (security settings, every
change in Administration) need the password confirmed in the last
`CONFIRM_MINUTES`. Without it they answer 403 `confirm_required`;
confirm, then send the request again:

```sh
curl -X POST -H 'Authorization: Bearer <token>' -H 'Content-Type: application/json' \
  -d '{"password": "<password>"}' https://hearth.example.org/api/v1/auth/confirm
```

### Other tokens

- Sync tokens belong to the sync apps; their protocol is the Sync API
  page of the Technical reference.
- The SCIM token is made in Administration > Sign-in
  ([Provisioning accounts with SCIM](signin.md#provisioning-accounts-with-scim)).
  SCIM's operations are in the document under the tag SCIM; their
  bodies follow RFC 7643 and RFC 7644 (`application/scim+json`).
- Office engines use the WOPI token and the engine key; nothing else
  calls those operations.

### Meeting accounts

Only a signed-in member's browser session can manage its own meeting
accounts. These operations reject guest sessions, app passwords and
Bearer tokens. POST and DELETE need the usual CSRF token.

| Request under `/api/v1` | Result |
| --- | --- |
| `GET /meeting-connections` | Available providers, saved accounts, scheduling availability and the configured BigBlueButton and Jitsi Meet server IDs |
| `POST /meeting-connections/{provider}/start` | A consent address to open in the same browser |
| `GET /meeting-connections/{provider}/callback` | The provider's reply, followed by a 303 redirect to Settings > Meetings |
| `DELETE /meeting-connections/{provider}/{id}` | Removes the selected account's saved credentials from Hearth |

Use `google_meet`, `zoom`, `teams` or `webex` as the provider. Use the
connection ID from the list for DELETE. Refresh the list after a callback or if
the connection changed. A return address alone cannot confirm access.
Keep consent URLs, query strings, cookies and response headers out of
logs. See [Registering an application](meetings.md#registering-an-application).

### Scheduling and joining provider meetings

When `scheduling` is true, use an available provider and the matching
`ready` account ID from `connections`. For `bigbluebutton`, use
`bigbluebuttonConnectionId` when `bigbluebutton` is true, and for
`jitsi` use `jitsiConnectionId` when `jitsi` is true.

- Set `talkMeeting` to `new:<provider>:<id>` for a single event on
  the organiser's own calendar. Choose an end after the start.
  Zoom and Webex require a future start and a duration of at most 24
  hours.
  Keep the returned meeting token on later edits. An empty value
  removes the link.
- In booking page rules, set `conferenceProvider` and
  `conferenceConnectionId` together. Omit both when switching to
  another appointment type. Never substitute a different ID for a
  saved selection without the owner's agreement.

Use `GET /api/v1/talk/meet/{token}` for the invitation. A provider
meeting can be `pending`, `ready`, `failed`, `uncertain` or `unavailable`
in `providerState`. For Google Meet, Zoom, Teams, Webex, BigBlueButton and
Jitsi Meet, request admission only on Join with
`POST /api/v1/talk/meet/{token}/conference`. For plugNmeet use
`POST /api/v1/talk/meet/{token}/plugnmeet`. Use the existing member
session or the guest's `X-Talk-Guest` header for that invitation.

Only an admitted visitor receives `url`. Open the HTTPS address
without a referrer or opener. Never include it in the Hearth
invitation, browser storage, logs or error messages. If the meeting is
pending or unavailable, check the invitation again. Do not start a
Talk call in its place.

### plugNmeet notifications

With the [plugNmeet connection](configuration.md#optional-plugnmeet-connection)
set up, use `POST /api/v1/meetings/plugnmeet/hook` for the provider's
webhook. Keep the original JSON bytes, up to 1 MiB. Both
`application/json` and `application/webhook+json` are accepted.

Forward the raw signed token in `Authorization` or `Hash-Token`.
If both are present they must match. Avoid logging either header or the
body. Hearth checks the signature, issuer, expiry and body digest.
A browser session alone cannot send these notifications.

A verified notification receives 204. Only `session_ended` for the
current room and session closes a session. Repeating an event has no
effect. A media room finishing leaves the invitation unchanged.
`recording_proceeded` for a room of this connection that allows
recording queues its `recording_info.record_id` to be saved to the
organiser's Files; any other room's is ignored.

An organiser allows recording with `PUT /api/v1/talk/meet/{token}/recording`
(`{"allow": true}`) and lists the saved recordings with
`GET /api/v1/talk/meet/{token}/recordings`.

## Sending a request again

When the answer to a request that makes something is lost, send it again
with the same `Idempotency-Key` header: 16 random bytes in hex (32
characters), made new for each thing to make. You then get what the first
request made, as it is now, instead of a second one. These take it:

- `POST /notes/sections/{id}/pages`
- `POST /tasks`
- `POST /tasks/quick`

A key counts only for the person who sent it. If what it made was deleted
meanwhile, it is made again.

A Talk message carries its key in the message itself, and one to send later
(`POST /talk/rooms/{id}/scheduled`) as well: seal it again with the same
client id.

## Errors

Every error is `application/problem+json` with the same shape:

```json
{"status": 422, "code": "invalid", "message": "validation failed",
 "errors": [{"location": "body.name", "message": "expected length <= 800"}]}
```

`code` is stable and is what a client acts on; `message` is for people
and may change. `errors` lists the fields at fault, and `details`
carries facts of fixed shape for a few codes. Common codes:

| Status | Code | Meaning |
| --- | --- | --- |
| 401 | `unauthorized` | No credentials, or ones that are not valid |
| 403 | `forbidden` | Signed in, but not allowed |
| 403 | `browser_only` | The operation does not take an app password |
| 403 | `confirm_required` | Confirm the password first |
| 403 | `csrf`, `cross_site` | A cookie request without its CSRF token, or from another site |
| 404 | `not_found` | Not there, or not yours to see |
| 409 | `conflict` and others | The current state does not allow the change |
| 413 | `too_large` | The body is too large |
| 422 | `invalid` and others | A value is not acceptable |
| 426 | `app_update_required` | A Hearth app build older than the server allows |
| 429 | `throttled` and others | Too many requests (below) |
| 500 | `error` | A fault on the server, logged there |

Something you may not see answers 404, as if it did not exist.

## Rate limits

Hearth has no general limit on requests a second. Some operations limit
what can be abused, and answer 429 when the limit is reached, with
`Retry-After` (in seconds) where the wait is known:

- Sign-in, app passwords and tokens: wrong tries wait longer per account
  and per device, and one network may make `SIGNIN_FAILURES_PER_IP` wrong
  tries in `SIGNIN_WINDOW_MINUTES` (code `throttled`).
- Codes and links sent by mail or text (`too_many_requests`,
  `code_too_soon`).
- A Talk bot or webhook posts at most its Messages a minute, 20 unless
  changed (`talk_bot_busy`); slash commands likewise
  (`talk_commands_busy`).
- The Copilot's questions and tools a day, when the administrator sets
  limits (`question_limit`, `tool_limit`).
- Work that runs long is limited to a few at once per person: archives,
  link downloads, form answers and bookings (`archive_busy`,
  `link_busy`, `form_busy`, `too_many`).

Wait for `Retry-After`, or a minute when there is none, before trying
again.

## Pages of results

Lists that can be long come a page at a time. Each operation's
parameters in the document say which way it pages:

- `limit` and `cursor`: the answer's `next` is the `cursor` of the next
  page; no `next` means the last page (search in Files, Notes, Talk,
  Deck and References, and Search).
- `limit` and `before`: newest first, from before the given id or
  sequence number (Talk's messages, the audit log, activity). Talk's
  answer says `more` while older messages remain.
- `limit` and `offset`: a numbered page (Administration's users, rows of
  tables and lists).

`limit` has a default and a maximum, both in the document. Lists that
are always short come whole. An empty list is `[]`, never `null`.

## Live events

`GET /api/v1/events` is a stream of server-sent events for the signed-in
person: notifications, changes to their files, Talk's messages and calls,
and others. Each event is named for what changed and carries JSON; read
the changed thing through its own operation. A `ping` event comes every
25 seconds, so a client can tell a dead connection.

The first event of a stream is `hello`. Events are not kept: one sent
while a client has no stream open is not sent again. Hearth ends the
open streams when it restarts, and when its own connection to Valkey
was lost and is back, because events may have been missed meanwhile. A
client that opens the stream again after any end should read again what
it shows.

A public link's visitor has no session, so while they have the link's
document open in Office their page holds a stream of its own, `GET
/api/v1/public/{token}/office/ended`. It sends `files.ended` when the
link is deleted or no longer allows editing.

## Audiobooks

The operations an app needs to list, play and resume audiobooks are
under the tag Reader. `{id}` is the audiobook's id: the id of its .m4b
file, or of its folder. They take a browser's or an app's session.

| Operation | What it gives |
| --- | --- |
| `GET /reader/library` | The Library. An audiobook has `kind` `audiobook`, `title`, `author`, `percent`, and `audio` with `duration` (seconds), `narrator`, `cover` (true or false) and `version` |
| `POST /reader/{id}/open` | The book: `title`, `author`, `progress`, `bookmarks`, and `audio` with `duration`, `narrator`, `cover`, `version`, `tracks` and `chapters`. Opening a folder of audio files adds it to the Library |
| `GET /reader/{id}/audio/{n}` | Track `n` (from 0) as the audio file it is, with `Range`. Add `?file=` with the track's `file`, and the answer is that file even when the book's files changed since you opened it |
| `GET /reader/{id}/cover` | The cover picture (JPEG, PNG or WebP) |
| `GET /reader/{id}/progress` | The place as last saved from any device, with `updatedAt` |
| `PUT /reader/{id}/progress` | Save the place |
| `POST /reader/{id}/bookmarks` | Keep a time, with a note as `label` |
| `DELETE /reader/{id}/bookmarks/{n}` | Remove a bookmark |
| `DELETE /reader/{id}` | Take the book out of the Library |

Times are seconds from the start of the book, whatever files it is made
of. Each of `tracks` has `start` and `duration` (so the track a moment
falls in is the last one whose `start` is not after it), `file`, `mime`,
`size` and `name`; each of `chapters` has `title`, `start` and the `track` it
starts in. `version` changes when the book's files change: use it as the
cache key of the cover and the tracks.

A track answers one range per request (`206` with `Content-Range`, `416`
past the end) and sends `Accept-Ranges: bytes`, so a player seeks
without fetching the file first:

```sh
curl -H 'Authorization: Bearer <token>' -H 'Range: bytes=1048576-2097151' \
  https://hearth.example.org/api/v1/reader/<id>/audio/0 -o part.bin
```

The place is one per person and book:

```sh
curl -X PUT -H 'Authorization: Bearer <token>' -H 'Content-Type: application/json' \
  -d '{"position": {"t": 1234.5, "speed": 1.25}, "percent": 41.2}' \
  https://hearth.example.org/api/v1/reader/<id>/progress
```

`t` is the moment and `speed` (0.5 to 3, optional) the speed it plays at.
The last save wins. So that a device left paused does not put the book
back, save only while playing, on pause and after a seek, and read the
place before playing on from a pause: when its `updatedAt` is later than
that of your own last save, go to its `t`. A bookmark's `position` is
`{"t": seconds}`.

Refusals when opening: 422 `no_audio` (a folder with no audio files
directly inside it), `bad_audiobook` (not an audio file that can be
read), `protected` (copy-protected by a store), `too_many_tracks` (more
than 1000 audio files in one folder).

## Meetings

A person's meetings of every service, as the Meetings page lists them:
those they organise and those they were invited to.

- `GET /api/v1/meetings/coming`: going on and to come, soonest first.
- `GET /api/v1/meetings/past?q=&after=`: the last year's, newest first, a
  page at a time. Send `next` as `after` for the page after it. `q` finds
  by title.
- `GET /api/v1/meetings/{key}`: one meeting. `files` are the recordings
  the caller may open. `came` and `counted` are for the organiser only.
- `POST /api/v1/meetings` with `title` and `service`: a meeting for right
  now. `service` is `talk`, `plugnmeet`, or `new:<provider>:<id>` as for
  an event's `talkMeeting`. Open the meeting's page with the `link`.
- `DELETE /api/v1/meetings/{key}`: the organiser deletes a past meeting.
- `POST /api/v1/meetings/{key}/remove`: takes a meeting the caller was
  invited to, or an event of their own calendar, off their lists for good.
  Nothing else changes.
- `POST /api/v1/meetings/{key}/recordings/{file}/share`: the organiser
  shares a recording's file, view only, with each person invited.

A `token` in an answer is a meeting with a page in Hearth: join it as
described under [Scheduling and joining provider meetings](#scheduling-and-joining-provider-meetings).
A `url` is somebody's own address and is opened as it is.

## Interview days

An interview day belongs to the member who made it, and only they reach
it ([Interview days](../user/meetings.md)). Every change answers with
the whole day.

- `GET /api/v1/interviews`, `POST /api/v1/interviews`: the caller's days,
  and a new one from `title`, `day` and `zone`.
- `GET`, `PUT`, `DELETE /api/v1/interviews/{id}`: the day; its name and
  times (`starts` in minutes after midnight, `length`, `gap`, `each`,
  `events`); deleting it with everybody in it.
- `POST /api/v1/interviews/{id}/rooms` and `PUT`, `DELETE` on
  `/rooms/{room}`: a room with its interviewers.
- `POST /api/v1/interviews/{id}/applicants` and `PUT`, `DELETE` on
  `/applicants/{person}`: applicants, and whom they never meet.
  `POST /api/v1/interviews/read` reads names and addresses from a CSV, TSV
  or Excel file and keeps nothing.
- `POST /api/v1/interviews/{id}/timetable` works the timetable out;
  `PUT` puts one applicant in one place by hand.
- `POST /api/v1/interviews/{id}/send` mails the links to whoever has not
  had theirs, or to one `person` again.
  `POST /api/v1/interviews/{id}/people/{person}/link` makes a new link;
  the old one opens nothing.
- `POST /api/v1/interviews/{id}/items/{item}/join`: the organiser's link
  into one of the day's calls.
- `GET /api/v1/interviews/{id}/now`: the day as it stands: each `rooms`
  entry with its interview going on or its next, the applicants `between`
  interviews, and the `words` people wrote. A person's `state` is `call`,
  `here`, `away` (their page is closed) or `missing`.
- `POST /api/v1/interviews/{id}/messages` with `text` writes to one
  `person`, to a `room` with its interview going on, or to everybody.
- `POST /api/v1/interviews/{id}/rooms/{room}/end` ends the interview going
  on there. `POST .../rooms/{room}/applicant` brings an `applicant` into
  it; an applicant from another room changes places with the one there.
- `GET /api/v1/interviews/{id}/scores`: for each applicant the averages,
  the interviewers' sheets and what is missing, and in `scoring` how the
  day is scored. While `blind` is on, names and notes are left out.
  `GET /api/v1/interviews/{id}/scores.xlsx` is the same as an Excel file.
- `PATCH /api/v1/interviews/{id}/scores` changes `criteria`, `blind`,
  `filesHidden`, `filesFor` (interviewers who get the applications all the
  same) and `closed`. What is left out stays as it is.
- `PUT /api/v1/interviews/{id}/applicants/{person}/application` with a PDF
  as the body gives an applicant their application; `DELETE` takes it away.
- `GET /api/v1/interview-seasons`, `POST /api/v1/interview-seasons` with
  `title`: the caller's seasons, and a new one. `GET`, `PUT`, `DELETE
  /api/v1/interview-seasons/{id}`: its `days` and its `applicants`; its name;
  deleting it, which leaves its days.
- `POST /api/v1/interview-seasons/{id}/applicants` adds `people` to the list;
  `PUT` and `DELETE` on `/applicants/{applicant}` change or delete one. `day`
  puts them on an interview day (0: on none) and `out` says that they do not
  come; what is left out stays as it is. An applicant's `state` is `added`,
  `invited`, `waiting`, `chosen`, `interviewed` or `out`.
- `PUT /api/v1/interview-seasons/{id}/days/{day}` with `places` opens a day to
  applicants; 0 closes it. `notice` in the season's `PUT` is how many days
  before a day it can last be changed. `POST /invite` mails the links to choose
  a date, to one `applicant` or to all who have neither, and `POST
  /applicants/{applicant}/link` makes a new link.
- `GET /api/v1/interview-seasons/{id}/scores`: the applicants with their average,
  in the organiser's order; `blind` when the names are hidden on one of the
  days, and `key` is then a number. `PUT /scores/order` with `key`, `to` and
  `blind` moves one, `DELETE /scores/blind` shows the names on all days, and
  `GET /scores.xlsx` is the list as an Excel file.
- `GET /api/v1/interview-dates/{token}`: an applicant's own page, without an
  account. `PUT` with `day` chooses a day (`wait`: waits for it when it is
  full), `DELETE /wait` stops waiting, and `DELETE` says that they do not come.
- `GET /api/v1/interviews/{id}` has `changes`: who came and left by their own
  choice since the timetable. `DELETE /api/v1/interviews/{id}/changes` clears it.
- `PUT /api/v1/interviews/{id}/season` with `season` puts a day into a season;
  0 takes it out. `POST /api/v1/interviews` takes `season` too.

A person's own link needs no sign-in. `GET /api/v1/interview/{token}` is
their part of the day. `POST .../items/{item}/call` lets them into a call
of theirs at its time, and answers with LiveKit's address and a token;
`POST .../items/{item}/calls/{call}/leave` hangs up.
An event with `quiet` is one people come into with camera and microphone off.
In an event's call, `GET .../items/{item}/calls/{call}/breakouts` says which
breakout room is theirs and until when, and `POST .../breakouts/join` gives a
token for it. Who is in the other rooms is not said.
`POST /api/v1/interview/{token}/here` says that they have arrived, which
the page's `here` then holds for that day. While an interview is on, its
interviewers, and nobody else, can call `POST .../items/{item}/finish`,
which closes its call and opens their next one, and
`POST .../items/{item}/more`, which adds up to two minutes out of the time
between: `more` in the page's item is how many are left to add.
`POST /api/v1/interview/{token}/messages` writes to the organiser; what the
organiser wrote is the page's `words`.

With an interviewer's link, `GET .../applicants/{applicant}/sheet` is their
score sheet on an applicant they meet. `PUT` saves its `marks` (1 to 5, by
the criterion's id) and `notes`, and `done` sends it. `others` holds the
other interviewers' sheets once it is sent. A sheet that was begun stays
theirs when the applicant is moved to another room; the page lists it under
`sheets`.
`GET .../applicants/{applicant}/application` is the PDF. An applicant's link
gets 404 from all of them.

## Deck cards and boards

Reading needs access to the board, and changes need the right to edit it.

- `PUT /api/v1/deck/cards/{card}/cover` with `{"attachment": <id>}` shows
  a picture attached to the card as its cover; `0` removes the cover.
  Get a small copy of an
  attached picture with
  `GET /api/v1/deck/attachments/{attachment}/preview`. An attachment
  with no picture answers 404 `no_preview`.
- `POST /api/v1/deck/cards/{card}/links` with `{"card": <id>}` links two
  cards, on the same board or on different ones. Both cards show the
  link. `DELETE /api/v1/deck/cards/{card}/links/{other}` removes it.
- `GET /api/v1/deck/cards/{card}/links` lists the linked cards the
  person can open. Cards on boards closed to them are only counted.
- `PUT /api/v1/deck/boards/{board}/notify` with `{"notify": "mine"}`
  sets what the signed-in person is told about a board: `all`, `mine`
  or `none`.

## Bookings

A person sees only the bookings made with them.

- `GET /api/v1/appointments/bookings` lists the coming ones, soonest
  first.
- `GET /api/v1/appointments/bookings/past` lists those that are over or
  cancelled, newest first, 25 at a time. For the next page, send the
  answer's `next` back as `after`. The last page has no `next`.

Deleting a calendar (`DELETE /api/v1/pim/collections/{id}`) cancels the
coming bookings in it, and the coming meetings its owner organizes, and
tells the people invited.
`GET /api/v1/pim/collections/{id}/bookings` says how many that would be
(`bookings` and `meetings`), to ask the person first.

## A diary's days

A diary is a notebook of `kind` `diary` in `GET /api/v1/notes/notebooks`.
Its days are the pages of its first section, each a file named by its
date (`2026-12-23.md`). `{id}` is the section's id.

- `GET /api/v1/notes/sections/{id}/days?months=2026-12,2026-11` lists
  every month with the days that have a page, in `months`, and the pages
  of the months asked for, in `pages`, both newest first. Pages that
  belong to no day are in `others`. Without `months`, `pages` is empty.
- `PUT /api/v1/notes/sections/{id}/days/2026-12-23` answers the `id` of
  that day's page, and makes the page when there is none (`made` is then
  true). However many devices ask, a day has one page. Making one needs
  the right to edit the diary; opening one needs only the right to read
  it.

## Tags in notes

A page's tags are `#tag` in its text and the list `tags:` at the top of
its file.

- `GET /api/v1/notes/tags` lists the tags of the pages the person can see,
  their own and those shared with them, by name, each with its `count` of
  pages. A tag counts the pages of those under it: `garden` counts
  `garden/party`.
- `GET /api/v1/notes/search?q=tag:garden` answers the pages with a tag, the
  ones changed last first. Words after it narrow the search:
  `tag:garden plan`. For the next page, send the answer's `next` back as
  `cursor`.
- `GET /api/v1/notes/pages/{id}` has the page's own list in `tags`. Tags in
  the text are in `doc`.
- `PATCH /api/v1/notes/pages/{id}` with `addTag` or `removeTag` changes
  that list by one tag. The text stays as it is.
- `POST /api/v1/notes/tags/rename` with `from` and `to` renames a tag, and
  those under it, on every page the person may edit, in the text and in
  the lists. The answer says how many pages it `changed`, and how many it
  `skipped` because the person may only read them or they could not be
  saved. A name already in use makes the two one tag. It answers 404 when
  no page has the tag, and 403 when the person may edit none of the pages
  that do.

## Moving and merging sections of notes

Both need the right to edit and delete in the section, and to add pages
where it goes. Both answer the section that holds the pages afterwards.
Links to the pages keep working.

- `POST /api/v1/notes/sections/{id}/move` with `notebookId` moves a section
  to another notebook. Its `id` stays; its name gets a number when the
  notebook has one of that name.
- `POST /api/v1/notes/sections/{id}/merge` with `into`, another section's
  id, puts the pages after that section's own and sends the empty section
  to the trash.

Both answer 422 for a notebook of another owner (`section_elsewhere`) or a
diary (`into_diary`), and 409 for the default folder (`default_folder`).
A merge answers 409 for an end-to-end encrypted folder
(`crypt_boundary`). When one file cannot be moved, a merge answers why (423
when it is locked) and leaves both sections as they were.

## Saving web pages in notes

- `POST /api/v1/notes/web-page` with `sectionId` and `url` fetches a web
  page and saves its main text and pictures as a page of the section. It
  answers the new page's `id`. The address must be on the open internet;
  Hearth follows at most five redirects and reads at most 8 MB. It answers
  422 when the address is no web page (`link_not_page`), answers an error
  (`link_status`), is not on the open internet (`link_private`) or has no
  text (`page_no_text`).
- `POST /api/v1/notes/clip`, which the web clipper uses, takes the page's
  `html` instead, with `selection` when it is what the person selected and
  `shortened` when its end is left out.

Both need the right to add pages to the section, and refuse guests.

## Inviting people on other servers

- `GET /api/v1/server-contacts` lists the people of other servers the
  caller is in touch with, by chat or by invitation: `people` (`id`, `name`,
  `address`, `chat`) and `total`. Optional: `q` (part of a name or
  address), `limit`, `offset`.
- `DELETE /api/v1/server-contacts/{id}` removes one without a chat (204).
- `POST /api/v1/server-invites` makes an invitation: `id`, `link`,
  `expiresAt`. It is good for one person and 30 days.
  `GET /api/v1/server-invites` lists those nobody has accepted, and
  `DELETE /api/v1/server-invites/{id}` takes one back (204).
- `POST /api/v1/server-invites/accept` with `{"invitation": "..."}`, a link
  or code from another server, accepts it and gives the person (`id`,
  `name`, `address`).

Errors: `server_invite` (not an invitation), `server_invite_gone` (used, too
old or taken back), `server_invite_refused` (the other server does not
accept this one), `talk_address_here`, `talk_server_away`,
`talk_servers_off`, `federation_off`.

`GET /api/v1/shares/recipients/elsewhere` finds these people too. They are
given an `address` like any other; it can hold more than one `@`. Start a
chat with `POST /api/v1/talk/far`: it is accepted at once.

## Chatting with people on other servers

`POST /api/v1/talk/far` with `{"address": "ana@cloud.example.org"}` starts
a chat with somebody on another Hearth server, or gives the one there is:
`{"id": 41}`. Errors: `talk_not_there` (that server has no Hearth Talk),
`talk_server_away`, `talk_address_here`, `talk_servers_off`,
`federation_off` (the caller's policy).

With `"encrypted": true` the chat is an Encrypted one; two people can have
one of each kind. `talk_not_encrypted_there` means the other server's Hearth is
too old for it. Nothing can be written before they accept
(`talk_not_answered`). The room has `sealing`, and `signers` have `room` and
`number`: what its messages and keys name instead of this server's numbers. An app
is given these chats, their events and their pushes only when it sends the header `X-Hearth-Talk:
encrypted-servers`.

`GET /api/v1/talk/rooms` has `asking`, the people of other servers who
want to chat: `id`, `address`, `displayName`, `at`.
`POST /api/v1/talk/far/{id}/accept` accepts and gives the chat's `id`;
`POST /api/v1/talk/far/{id}/decline` answers 204. The event `room` says
that the list changed.

A room with somebody on another server has `far: true`. In a direct chat its
`peer` has `address` and `state`: `asked` until they accept, `refused` when
they take no messages, else left out. Polls, pins, bots, the Copilot
and stickers named by a pack's number answer 409 `talk_only_here` there.
Sending a message or an attachment answers 409 `talk_server_away` while the
chat's own server cannot be reached; send the same body again, with the same
client id, and it is stored once.

A group takes people of other servers whom the caller has a direct chat
with, an Encrypted one only before its first message: give their `user` to `POST /api/v1/talk/rooms/{room}/members` as
for anybody. Errors: `talk_standard_only` (the group is Encrypted and
has messages),
`talk_server_away` (nobody was added), `talk_call_going`. Their `username` is
their address with an `@` before it.

A group that was made on another server has `elsewhere: true`. Its name,
picture and members are changed there; here those calls answer 409
`talk_only_here`, but for leaving.

A chat with `far: true` has `calls: true` when there can be calls in it. The
requests are those of any call; the server the chat was started on carries
it, and the answer has that server's address (`url`) and token. Errors:
`talk_no_calls_there` (the other server has no calls), `talk_server_away`,
and for breakout rooms `talk_only_here`.

To send a file of Files in a chat with `far: true`, share it with every
member first. For a `username` that begins with `@`, that is
`POST /api/v1/shares` with `"type": "remote"` and the address as `with`. Put
the shares' ids in the card as `shares`, by address:
`{"ana@cloud.example.org": "71"}`. A card without them answers 409
`talk_only_here`. A card that came from another server has `home` with the
owner's address (`by`); the caller's own copy of the file is the one in
`GET /api/v1/shares/remote` with that `owner` and a `remoteId` from `shares`.

## Mailing a public link

`POST /api/v1/shares/{id}/mail` with `{"to": "ana@example.org"}` mails the
address of a public link the caller made, and answers 204. No other link is
made: what is set on the link holds, and deleting it ends it. The mail says
that a password is needed, never which. Errors: `share_not_yours` (somebody
else made the link), `link_not_found` or `link_used_up` (it no longer
opens), `email_invalid`, `mail_off`, `mail_failed`.

`POST /api/v1/shares` with `"type": "email"` still makes a link of its own
for one address and mails it.

A download through a link with a `downloadLimit`
(`GET /api/v1/public/{token}/content` with `download=true`, and WebDAV) is
always the whole file with 200: `Range` is not followed there.

## Deleting a chat and marking it unread

`DELETE /api/v1/talk/rooms/{room}?for=me` deletes a chat for the caller:
it leaves their list, and nothing up to its last message is given to them
again. The other members keep it. When a new message brings it back, the
room in `GET /api/v1/talk/rooms` has `cleared`: a client drops the
messages it holds up to that number. `for=everyone` deletes a group for
all its members, and only its owner may. Without `for` the answer is 422.
During a call it is 409 `talk_call_going`, and a group under a legal hold
answers 403 `legal_hold`.

`PUT /api/v1/talk/rooms/{room}/unread` marks a chat unread. The room then
has `unreadMark` and an `unread` of at least 1, until it is read
(`PUT .../read`, also with the last number read before) or written in.

## Deleting messages for oneself

`POST /api/v1/talk/rooms/{room}/removed` with `{"seqs": [41, 42]}` removes
messages of a chat for the caller, on all their devices. They can be
anyone's, up to 500 in one call. The other members keep them. A number
removed before, or of a message that is gone, is passed over, so the call
is safe to repeat. The answer, `{"removed": 7}`, is how many of the chat's
messages the caller has removed in all.

From then on no answer gives the caller these messages, or the edits of
and reactions to them: the chat, its threads, the list's last message, its
unread count, pins, media and search. A thread goes with its first message.

A client that keeps messages follows in two ways:

- The event `talk` with `"t": "removed"` has the `room`, the `seqs` just
  removed and `n`, how many are removed in all. For replies in a thread,
  `root` is its first message and `replies` the number of replies left
  (absent: none).
- The room in `GET /api/v1/talk/rooms` has `removed`, the same number
  (absent: none). When it differs from the number the client holds,
  `GET /api/v1/talk/rooms/{room}/removed` gives all of them:
  `{"seqs": [12, 41, 42]}`.

To delete one's own message for everyone, a client sends a message that
says so, sealed as any other.

## Webhooks and bots

A Talk webhook lets a service post into a Standard chat:

```sh
curl -X POST -H 'Content-Type: application/json' \
  -d '{"text": "Build 412 passed"}' \
  https://hearth.example.org/api/v1/talk/hooks/<token>
```

A chat's owner makes the address in Chat details > Bots; an
administrator can make one for any Standard chat in Administration >
Talk > Bots ([A chat that a service posts into](calls.md#a-chat-that-a-service-posts-into)).
An outgoing bot is sent each message of its chats, signed with
HMAC-SHA256, and answers into the chat
([Bots that answer](../user/talk.md#bots-that-answer)).

## Versions and deprecation

The API's version is in its address (`/api/v1`), in the document, and in
the `X-Hearth-API: 1` header of every answer. Within version 1, changes
add to the API: new operations, new optional parameters, new fields in
answers, and new error codes. Clients ignore fields they do not know.

An operation, parameter or field that will be removed or changed in a
way old clients would break on is first marked `deprecated` in the
document and named in the release notes, and stays for at least one
release after that. A change that cannot be made that way waits for
`/api/v2`, served beside `/api/v1` for a time. The Hearth apps check
`GET /api/v1/apps/native` and ask to be updated when the server no
longer serves their build (426 `app_update_required`).
