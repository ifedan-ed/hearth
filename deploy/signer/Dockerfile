# Hearth's profile signer (cmd/hearth-signer, internal/signer): the small
# service that holds the key which signs the native apps' contacts and
# calendars profile, so Hearth never does (docs/decisions.md, "Signing
# the contacts and calendars profile"). Built from the repository's root
# with this file (`docker build -f deploy/signer/Dockerfile .`; the
# manual's "Running the signer" does that); Dockerfile.dockerignore beside it sends only the signer's own
# packages and go.mod, so a change elsewhere in Hearth never rebuilds it.
FROM golang:1.27.5-trixie@sha256:9e90ede802d84ae4c908cea5ebd9751386bd5c925d94e51c45b38844341e4e50 AS build
WORKDIR /src
COPY go.mod go.sum ./
COPY cmd/hearth-signer/ cmd/hearth-signer/
COPY internal/signer/ internal/signer/
# Only the modules the signer imports are fetched (no `go mod download`
# of all of Hearth's).
RUN --mount=type=cache,id=hearth-signer-gomod,target=/go/pkg/mod \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /hearth-signer ./cmd/hearth-signer \
 && /hearth-signer bad-argument 2>&1 | grep -q "^usage: hearth-signer"
# The state folder (the admin's mode, an uploaded certificate), owned by
# the signer's own user, 65533 (not Hearth's 65532, so neither reads the
# other's files), so the named volume mounted on it starts owned by it.
RUN install -d -o 65533 -g 65533 -m 0700 /state

# Static, no shell: the program, the system's trusted roots
# (/etc/ssl/certs, which judge the domain's certificate) and nothing else.
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
COPY --from=build /hearth-signer /hearth-signer
COPY --from=build --chown=65533:65533 /state /state
USER 65533:65533
EXPOSE 8090
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 CMD ["/hearth-signer", "healthcheck"]
ENTRYPOINT ["/hearth-signer"]
