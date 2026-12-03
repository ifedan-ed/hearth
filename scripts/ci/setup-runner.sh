#!/usr/bin/env bash
# scripts/ci/setup-runner.sh - ready a GitHub runner (ubuntu-24.04) for
# Hearth's scripts, as the test machine's runner image (the test runner) readies its
# container: the programs the Go tests and the test server call, and a
# loadwait that only runs its command.
#
# Why loadwait: Hearth's scripts start heavy steps through
# /usr/local/bin/loadwait, which waits for room on the shared build
# server. A GitHub runner is one job's own machine, so there is nothing
# to wait for; the scripts stay as they are and run here unchanged.
set -euo pipefail
printf '#!/bin/sh\n# On a CI runner the job has the machine to itself.\nexec "$@"\n' | sudo tee /usr/local/bin/loadwait >/dev/null
sudo chmod 755 /usr/local/bin/loadwait
# pdftotext, pdffonts and pdfinfo (PDF tests), ffmpeg (video poster
# frames), age (the backup tests' keys).
sudo apt-get update -qq
sudo apt-get install -y -qq --no-install-recommends poppler-utils ffmpeg age >/dev/null
