#!/usr/bin/env bash
# Build the DSS validator image (hearth-dss-test) that validate.sh runs.
# The build is heavy (Maven, a few hundred MB of downloads the first time), so
# it waits for room on the shared server through loadwait.
set -euo pipefail
cd "$(dirname "$0")"
/usr/local/bin/loadwait docker build -q -t hearth-dss-test .
