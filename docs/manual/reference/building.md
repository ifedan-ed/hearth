# Building from source

Hearth builds into one binary with the web app inside it, or into one
container image.

## Requirements

- Go, at the version in `go.mod`.
- Node.js 22 and npm, for the web app.
- Docker with Buildx, for the image and for the engines' build scripts.
- Rust, only to work on the engines outside Docker.

## Running from source

The server needs Postgres, Valkey and a folder for files. The test
script can start throwaway containers for Postgres and Valkey and print
their addresses:

```sh
eval "$(scripts/test.sh --keep)"
(cd web && npm ci && npm run build)
mkdir -p .work && head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n' > .work/master.key
export PUBLIC_URL=http://localhost:8080 LISTEN=127.0.0.1:8080 \
  DATABASE_URL="$TEST_DATABASE_URL" VALKEY_URL="$TEST_VALKEY_URL" \
  MASTER_KEY_FILE=.work/master.key STORAGE=local STORAGE_DIR=.work/files
go run ./cmd/hearth
```

The server migrates the database, then serves on port 8080. To make an
administrator, run in a second shell with the same settings:

```sh
echo '<password>' | go run ./cmd/hearth user create --username admin --admin
```

The [configuration reference](../admin/configuration.md) lists every
setting. `scripts/e2e-server.sh` starts a server the same way for the
browser tests.

`go run ./cmd/hearth openapi` prints the OpenAPI document without any
settings.
