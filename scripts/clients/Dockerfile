# The real clients the protocol tests run: litmus (the WebDAV test suite)
# and the desktop sync app's command-line engine (its sync without its
# window). Debian's packages, pinned by the base image's digest.
#
# The engine's Debian package and command carry its maker's name; the
# scripts call it as sync-engine (below), so that name is written here
# alone. Its own settings variables (OWNCLOUD_CHUNK_SIZE and the like) and
# the log it leaves in a synced folder keep the names it reads and writes.
FROM debian:trixie@sha256:9c6e381421d0f48d1b8133e573f33c185ee16cbf505eda9c4a8a4791b25ea8a6
RUN apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends \
      litmus nextcloud-desktop-cmd ca-certificates coreutils findutils >/dev/null && rm -rf /var/lib/apt/lists/* \
 && printf '#!/bin/sh\nexec nextcloudcmd "$@"\n' > /usr/local/bin/sync-engine && chmod 755 /usr/local/bin/sync-engine
