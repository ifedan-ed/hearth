# Running the tests

The Go tests run against real Postgres, Valkey, S3 and Qdrant in
throwaway containers. The web app has unit tests and Playwright tests
at desktop and phone width.

## Go tests

```sh
scripts/test.sh
```

The script runs `go vet`, checks that the sqlc output is current, and
runs every Go test with the race detector. Set `TEST_NO_RACE=1` to run
without it.

To run one package against the same services:

```sh
eval "$(scripts/test.sh --keep)"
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
eval "$(E2E_PORT=18930 scripts/test.sh --keep)"
cd web && npm run build
E2E_PORT=18930 npx playwright test
```

Each spec runs at desktop and phone width.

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
