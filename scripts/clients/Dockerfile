# The real clients the protocol tests run: litmus (the WebDAV test suite)
# and nextcloudcmd (the Nextcloud desktop client's sync engine, without its
# window). Debian's packages, pinned by the base image's digest.
FROM debian:trixie@sha256:9c6e381421d0f48d1b8133e573f33c185ee16cbf505eda9c4a8a4791b25ea8a6
RUN apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends \
      litmus nextcloud-desktop-cmd ca-certificates coreutils findutils >/dev/null && rm -rf /var/lib/apt/lists/*
