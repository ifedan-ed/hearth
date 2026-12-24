# Running the tests

The Go tests run against real Postgres, Valkey, S3 and Qdrant in
throwaway containers. The web app has unit tests and Playwright tests
at desktop and phone width. Build Hearth once first
([Building from source](building.md)): the web app does not build
without its WebAssembly parts.

The mail tests need Hearth's mail server, whose image is not published.
`NO_MAIL_SERVER=1`, in the commands below, leaves it out, and those tests
skip. Tests of an engine that is not built skip too, and say so.

The whole suite takes hours on one computer. For a change, run the
packages and the browser specs it touches.

## Go tests

```sh
NO_MAIL_SERVER=1 scripts/test.sh
```

The script runs `go vet`, checks that the sqlc output is current (it
needs sqlc 1.27.0), and runs every Go test with the race detector. Set `TEST_NO_RACE=1` to run
without it.

To run one package against the same services:

```sh
eval "$(NO_MAIL_SERVER=1 scripts/test.sh --keep)"
go test ./internal/files/...
```

## Web app

```sh
cd web
npm test          # unit tests
npm run lint      # phone rules, design tokens, the manual check
```

## Browser tests

The browser tests need the services and a built web app:

```sh
eval "$(NO_MAIL_SERVER=1 scripts/test.sh --keep)"
cd web && npm run build
npx playwright install --with-deps chromium webkit firefox
npx playwright test talk --project=desktop --project=phone
```

The word after `test` picks the specs by name; without one, all of them
run. `desktop` and `phone` are Chromium; with `E2E_WEBKIT=1` in front,
`--project=iphone-webkit` runs the named specs in Safari's engine.
The pictures the specs take are in `web/screenshots`.

## In a fork on GitHub

The workflow `tests` runs the whole suite, or the packages and specs you
name, on GitHub's computers. In your fork, allow workflows under Actions,
choose tests, then Run workflow, and pick your branch. A fork's run keeps
no pictures and makes no report; what failed is in each job's log.

## Documentation check

```sh
cd web && npm run docs:check
```

The check fails when a setting in the code is missing from the
[configuration reference](../admin/configuration.md), when a default
differs, when a link or picture between pages is broken, or when a page
breaks the manual's style.

With `--against <ref>` it compares the tree with an earlier commit
instead: it fails when an HTTP API operation was added, removed or
moved without a change to the administration manual or the technical
reference, or a setting changed without a change to the configuration
reference. A change to the sync API's routes needs a change to the
[sync API](sync-api.md) page itself.

```sh
node web/scripts/docs-check.mjs --against origin/main
```

## After changing the API or the queries

```sh
cd web && npm run gen:api   # the web app's API types, from the OpenAPI document
sqlc generate               # internal/db/store, after a change to internal/db/queries
```
