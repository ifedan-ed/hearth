# Building from source

Hearth builds into one binary with the web app inside it, or into one
container image.

## Requirements

- Linux, or Linux inside Windows (WSL). The scripts have not been tried
  on a Mac.
- Docker with Buildx, for the engines, the test services and the image.
- Go, at the version in `go.mod`.
- Node.js 22 and npm, for the web app.
- git and Python 3, for the scripts.
- sqlc 1.27.0, only to change the database's queries.
- Rust, only to work on the engines outside Docker.

## Running from source

1. Get the source:

   ```sh
   git clone https://github.com/ifedan-ed/hearth.git
   cd hearth
   ```

2. Build the parts written in Rust that the web app and the server
   contain. They are built in Docker, once; they change seldom:

   ```sh
   for part in crypt pdftext onenote; do scripts/ci/engines.sh build $part; done
   ```

3. Build the web app:

   ```sh
   (cd web && npm ci && npm run build)
   ```

4. Start the services. The script starts throwaway containers for
   Postgres, Valkey and the other test services and prints their
   addresses, which this shell then keeps:

   ```sh
   eval "$(NO_MAIL_SERVER=1 scripts/test.sh --keep)"
   ```

5. Say where Hearth is, and start it:

   ```sh
   mkdir -p .work && head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n' > .work/master.key
   export PUBLIC_URL=http://localhost:8080 LISTEN=127.0.0.1:8080 \
     DATABASE_URL="$TEST_DATABASE_URL" VALKEY_URL="$TEST_VALKEY_URL" \
     MASTER_KEY_FILE=$PWD/.work/master.key STORAGE=local STORAGE_DIR=$PWD/.work/files \
     SYNC_LINEAGE_DIR=$PWD/.work/lineage
   go run ./cmd/hearth
   ```

The server migrates the database, then serves on port 8080. To make an
administrator, stop it with Ctrl+C, or run this in a second shell with
the same settings:

```sh
echo '<password>' | go run ./cmd/hearth user create --username admin --admin
```

The web app is packed into the program: after a change to it, build it
and start the server again.

`NO_MAIL_SERVER=1` leaves out the test mail server, whose image is not
published; the mail tests then skip. The PDF tools, text recognition,
thumbnails and Typst need engines of their own and are off without them.
To have them, build `pdf`, `ocr` and `image` as in step 2 and run
`scripts/fetch-typst.sh`.

The containers stay until they are removed:

```sh
docker rm -f $(docker ps -aq --filter name=hearth-test-)
```

The tests empty the database they are given. Hearth started as above
uses the same one, so what you made in it is gone after a test run; make
the administrator again.

The [configuration reference](../admin/configuration.md) lists every
setting. `scripts/e2e-server.sh` starts a server the same way for the
browser tests.

`go run ./cmd/hearth openapi` prints the OpenAPI document without any
settings.
