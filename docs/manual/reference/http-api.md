# HTTP API

Everything the web app and the Hearth apps do goes through one HTTP API
at `/api/v1`. Requests and responses are JSON unless an operation says
otherwise. This page describes how the API is defined and signed; the
[API guide](../admin/api.md) in the administration manual has examples,
errors, rate limits and paging.

## How the API is described

The API is written in Go with Huma. Each operation is a typed handler:
its input and output are Go types, and Huma produces the OpenAPI 3.1
document from them. The document is never written by hand, so it always
matches the server.

The document is served by every Hearth, without signing in:

```sh
curl https://hearth.example.org/api/v1/openapi.json -o hearth-openapi.json
```

From the server's command line, without settings:

```sh
docker compose exec hearth /hearth openapi > hearth-openapi.json
```

This site publishes the document of the current release as [API
operations](api-operations.md), and as [openapi.json](../openapi.json)
to download. Load it into any OpenAPI tool to browse it or to generate
a client.

## Operations

Each operation in the document has:

- `operationId`: a stable name, such as `files-list`.
- `tags`: the area it belongs to, such as Files or Talk.
- `security`: the ways a request may be signed. An empty list means the
  operation needs no credentials.
- `x-access`: who may call it, such as `device` (signed in by any way,
  an app password included), `browser` (a browser or app session),
  `member` (not a guest) or `admin-fresh` (an administrator who
  confirmed the password in the last minutes).
- its responses, with `default` for errors. Errors are
  `application/problem+json`.

## Authentication

| Way | Scheme in the document | Use it for |
| --- | --- | --- |
| App password | `appPassword` (HTTP Basic) | Scripts and devices |
| App session | `appSession` (Bearer) | Apps that sign in like the Hearth apps |
| Browser session | `session` (cookie) | The web app |
| Sync token | `syncToken` (Bearer) | The sync API |
| SCIM token | `scimToken` (Bearer) | A directory that provisions accounts |

An app password is made in Settings > App passwords and sent with the
username as HTTP Basic:

```sh
curl -u alex:<app password> 'https://hearth.example.org/api/v1/files/list?path=/'
```

An app password opens only the operations whose `security` lists
`appPassword`. Security settings and administration need a session.

An app session is a token instead of a cookie: send
`X-Hearth-Client: app` with each sign-in step, then send the token as
`Authorization: Bearer <token>`. A browser session is a cookie; every
request other than GET, HEAD and OPTIONS also sends the `X-CSRF-Token`
header. The [API guide](../admin/api.md#signing-requests) has every
step.

## Versions

The API's version is `1`, in the path and in the `X-Hearth-API`
response header. See [Versions and
deprecation](../admin/api.md#versions-and-deprecation).
