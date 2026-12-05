# shellcheck shell=bash
# The reference server: a third-party server that speaks the same WebDAV,
# CalDAV, CardDAV, OCS and Open Cloud Mesh protocols as Hearth. It runs only
# in throwaway containers, for the compatibility tests (test-external.sh,
# test-federation.sh, test-dav-clients.sh) and the speed benchmarks
# (bench/reference-server.sh), never against a real server.
#
# Sourced, not run. Everything the third-party image fixes (its name and
# pinned digest, its own setting names, its admin command and its status
# address) lives here and nowhere else, so the scripts above only say what
# they need from it.

# REF_IMAGE is the version the protocol tests and the benchmarks run
# against.
REF_IMAGE=nextcloud:31.0.9-apache@sha256:fdab7bfc1b35255e442ed207bca277a45495fb115f297a97711e0880167f833b

# ref_admin USER PASS DOMAINS sets REF_ARGS to the image's own settings for
# its first admin account and the host names it answers to, to splice into
# `docker run`: "${REF_ARGS[@]}".
ref_admin() {
  REF_ARGS=(-e "NEXTCLOUD_ADMIN_USER=$1" -e "NEXTCLOUD_ADMIN_PASSWORD=$2" -e "NEXTCLOUD_TRUSTED_DOMAINS=$3")
}

# ref_occ CONTAINER ARGS... runs the server's admin command inside it, as
# the web server's user (files it writes must stay readable to the server).
ref_occ() {
  local c=$1
  shift
  docker exec -u www-data "$c" php occ "$@"
}

# ref_status URL prints the server's status document (status.php: its
# install state and version), or fails while it is not answering yet.
ref_status() {
  curl -fsS "$1/status.php" 2>/dev/null
}

# ref_wait URL TRIES PAUSE waits until the server at URL reports itself
# installed (the image installs on its first start), trying TRIES times
# PAUSE seconds apart; it fails if the server never does.
ref_wait() {
  local i
  for ((i = 0; i < $2; i++)); do
    ref_status "$1" | grep -q '"installed":true' && return 0
    sleep "$3"
  done
  ref_status "$1" | grep -q '"installed":true'
}
