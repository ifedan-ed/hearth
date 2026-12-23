# Hearth's dial-in agent (dialin/, a Go module of its own; docs/plans/
# talk-livekit.md, "Phone dial-in"): it answers phone callers that
# LiveKit's SIP service puts in waiting rooms, asks Hearth about their
# PIN and carries them into the meeting's call. Built from the
# repository's root with this file (`docker build -f
# deploy/dialin/Dockerfile .`; the compose files' hearth-dialin service
# does that); Dockerfile.dockerignore beside
# it sends only dialin/, so a change elsewhere in Hearth never rebuilds it.
FROM golang:1.27.5-trixie@sha256:9e90ede802d84ae4c908cea5ebd9751386bd5c925d94e51c45b38844341e4e50 AS build
WORKDIR /src
COPY dialin/go.mod dialin/go.sum ./
RUN --mount=type=cache,id=hearth-dialin-gomod,target=/go/pkg/mod go mod download
COPY dialin/ ./
RUN --mount=type=cache,id=hearth-dialin-gomod,target=/go/pkg/mod \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /hearth-dialin .

# Static, no shell: the program alone (its prompts are inside it).
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
COPY --from=build /hearth-dialin /hearth-dialin
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 CMD ["/hearth-dialin", "healthcheck"]
ENTRYPOINT ["/hearth-dialin"]
