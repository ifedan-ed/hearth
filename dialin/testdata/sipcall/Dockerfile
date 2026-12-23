# The phone caller of the dial-in proof (main.go beside this file;
# scripts/test-dialin.sh builds it on the test machine, never here):
# LiveKit's SIP repository at the tag Hearth deploys (deploy/sip), whose
# test caller and test participant main.go uses, built as that
# repository's own Dockerfile builds the service.
FROM golang:1.27.5-trixie@sha256:9e90ede802d84ae4c908cea5ebd9751386bd5c925d94e51c45b38844341e4e50 AS build
RUN apt-get update && apt-get install -y --no-install-recommends pkg-config libopus-dev libopusfile-dev libsoxr-dev git ca-certificates \
 && rm -rf /var/lib/apt/lists/*
WORKDIR /src
RUN git clone --depth 1 --branch v1.27.0 https://github.com/livekit/sip . && git log -1 --format='livekit/sip %H'
COPY main.go test/hearthcall/main.go
RUN --mount=type=cache,id=hearth-sipcall-gomod,target=/go/pkg/mod \
    CGO_ENABLED=1 go build -o /sipcall ./test/hearthcall

FROM debian:trixie-slim
RUN apt-get update && apt-get install -y --no-install-recommends libopus0 libopusfile0 libsoxr0 ca-certificates \
 && rm -rf /var/lib/apt/lists/*
COPY --from=build /sipcall /sipcall
ENTRYPOINT ["/sipcall"]
