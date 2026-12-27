# Architecture

Hearth is one Go program, `hearth`, that serves the web app, the HTTP
API, WebDAV, CalDAV and CardDAV. A few services run beside it, each
doing one job: Postgres, Valkey, the office engine and the virus
scanner.

![Browsers, the Hearth apps, sync and DAV clients and scripts reach one Go program. Its entry points are the web app's pages, the HTTP API at /api/v1 built on Huma, and WebDAV with CalDAV and CardDAV. Every API operation passes one access check before it reaches a module. Modules keep their data in Postgres, use Valkey for sessions and live events, keep files on disk or in S3, and run the PDF and office engines as helpers.](../images/architecture.svg)

## Entry points

| Entry point | Paths | Used by |
| --- | --- | --- |
| The web app | `/`, `/assets/` | Browsers. The first screen's data comes with the page. |
| HTTP API | `/api/v1/` | The web app, the Hearth apps, scripts. See [HTTP API](http-api.md). |
| WebDAV and OCS | `/remote.php/dav/files/`, `/status.php`, `/ocs/` | Desktop and phone sync apps, file managers, rclone. See [WebDAV, CalDAV and CardDAV](dav.md). |
| CalDAV and CardDAV | `/remote.php/dav/calendars/`, `/remote.php/dav/addressbooks/` | Phones, Thunderbird, DAVx5. |
| Sync API | `/api/v1/sync/` | Hearth's own sync engine. See [Sync API](sync-api.md). |
| Live events | `/api/v1/events` | One server-sent event stream per browser tab: file changes, shares, notifications, mail counts. |

## Modules

Each part of Hearth (Files, Mail, Calendar, Talk and the others) is a
module. On the server a module is a Go package under `internal/` with
its rules, its SQL queries and one file of API routes. In the web app
it is one registration that adds its screen, navigation, settings and
search. A module does not reach into another module's tables. See
[Adding a module](modules.md).

## Requests

Every API operation is registered with an access rule. One middleware
checks the rule before the handler runs, so handlers never check
permissions by hand. The same rule produces the operation's `x-access`
and `security` entries in the OpenAPI document, so the document and the
check cannot disagree.

## Data

| Store | Holds |
| --- | --- |
| Postgres | Accounts, file metadata, shares, versions, trash, the apps' data, jobs, the sync change feed. Queries are written in SQL and compiled to Go with sqlc; migrations run with goose at start. |
| Valkey | Sessions, locks, rate limits, live events (publish and subscribe). |
| File storage | The files themselves: ordinary files on disk under one root, or S3. Versions and trash are kept in the same store. |

Changes made to the disk outside Hearth are picked up by a periodic
scan (`FILES_SCAN_MINUTES`).

## Helpers

- The PDF engine (`hearth-pdf`, Rust) runs as a separate process for
  editing, OCR and signing. The browser draws pages with pdf.js. Save
  as a copy (`POST /pdf/{id}/copy`) makes a new file of the version on
  screen, and the changes are then saved into that file as usual.
- The office engine edits documents through WOPI and converts office
  files to PDF.
  A picture somebody puts in from their Files is read by Hearth's page
  (`GET /office/pictures/{id}`) and handed to the engine as bytes.
- The encryption core (Rust) runs as WebAssembly in the browser for
  end-to-end encrypted folders and Talk.
- ClamAV scans uploads when the virus scan is turned on.

Rust is used only where Go has no good library, and never linked into
the Go program: it runs as a separate process or as WebAssembly.

## Stack

| Layer | Choice |
| --- | --- |
| Server | Go, the HTTP API on Huma, Postgres through pgx and sqlc, Valkey through valkey-go |
| Web app | React, TypeScript and Vite, served by the Go program |
| Engines | Rust: the PDF engine, the encryption core, the OneNote reader |
| Tests | Go's testing package against real Postgres, Valkey and S3; Playwright for the web app |
