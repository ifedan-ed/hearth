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

- Sync tokens belong to the sync apps; their protocol is described in
  `docs/sync-api.md` in the source.
- The SCIM token is made in Administration > Sign-in
  ([Provisioning accounts with SCIM](signin.md#provisioning-accounts-with-scim)).
  SCIM's operations are in the document under the tag SCIM; their
  bodies follow RFC 7643 and RFC 7644 (`application/scim+json`).
- Office engines use the WOPI token and the engine key; nothing else
  calls those operations.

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
