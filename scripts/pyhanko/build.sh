#!/usr/bin/env bash
# Build the pyHanko verifier image the signing tests use (hearth-pyhanko-test).
set -euo pipefail
cd "$(dirname "$0")"
docker build -q -t hearth-pyhanko-test .
