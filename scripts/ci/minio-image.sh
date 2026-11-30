#!/usr/bin/env bash
# scripts/ci/minio-image.sh build|load FILE - the S3 test server's image for
# the GitHub runners: built from MinIO's source at the release scripts/test.sh
# names, under that same name, so scripts/test.sh runs unchanged.
#
# Why: MinIO's community edition is archived. Its images left Docker Hub
# and quay.io, and dl.min.io answers 410 Gone for its release binaries
# (seen 2026-11-30 on the first GitHub run), so a machine that never pulled
# the image can no longer get it. Its source and release tags are still on
# GitHub (AGPL-3.0), so the same release is built from them here.
#
#   build FILE   build the image and save it to FILE (a docker save tar)
#   load FILE    load it into this runner's Docker
set -euo pipefail
cd "$(dirname "$0")/../.."
action=${1:?build or load} file=${2:?file}
# The one place the release is named: scripts/test.sh's docker run.
image=$(grep -o 'minio/minio:RELEASE\.[0-9TZ-]*' scripts/test.sh | head -1)
[ -n "$image" ] || { echo "minio-image: no minio/minio:RELEASE... in scripts/test.sh" >&2; exit 1; }
release=${image#minio/minio:}
case "$action" in
build)
  # Never over a pulled image of the same name (a server that still has
  # MinIO's own): this is for runners that have none.
  if docker image inspect "$image" >/dev/null 2>&1; then
    echo "minio-image: $image is already here; not replacing it" >&2; exit 1
  fi
  # The release's own Go (its go.mod's toolchain line), a static binary
  # with its version stamped as the release build stamps it, on Alpine
  # with the image's entrypoint: `docker run IMAGE server /data`.
  docker build -q -t "$image" --build-arg RELEASE="$release" - <<'DOCKERFILE' >/dev/null
FROM golang:1.24-alpine AS build
ARG RELEASE
RUN apk add --no-cache git
RUN git clone -q --depth 1 --branch "$RELEASE" https://github.com/minio/minio /src
WORKDIR /src
RUN CGO_ENABLED=0 GOTOOLCHAIN=auto go build -trimpath -tags kqueue \
      -ldflags "$(go run buildscripts/gen-ldflags.go "$(git log -1 --format=%cI)")" -o /minio . \
 && /minio --version
FROM alpine:3.22
COPY --from=build /minio /usr/bin/minio
COPY --from=build /src/LICENSE /licenses/LICENSE
EXPOSE 9000
ENTRYPOINT ["/usr/bin/minio"]
DOCKERFILE
  docker run --rm "$image" --version
  docker save -o "$file" "$image" ;;
load) docker load -q -i "$file" ;;
*) echo "minio-image: no action $action" >&2; exit 2 ;;
esac
