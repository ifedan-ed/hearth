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
# Only the disposable hosted VM needs this. Both these packages and
# Playwright's later install-deps come from Ubuntu. A broken unrelated
# vendor index would otherwise abort the job before the first test.
if [[ ${RUNNER_ENVIRONMENT:-} == github-hosted && -s /etc/apt/sources.list.d/ubuntu.sources ]]; then
  printf '%s\n' 'Dir::Etc::sourcelist "/etc/apt/sources.list.d/ubuntu.sources";' \
    'Dir::Etc::sourceparts "-";' | sudo tee /etc/apt/apt.conf.d/99-hearth-ubuntu >/dev/null
fi
# The test services' images come through Google's mirror of Docker Hub,
# which Docker falls back from by itself: Hub turns away runners' shared
# addresses now and then ("unauthorized", a bot check; two shards on
# 2026-12-24 ended before their first test).
if [[ ${RUNNER_ENVIRONMENT:-} == github-hosted ]]; then
  conf=$(sudo cat /etc/docker/daemon.json 2>/dev/null || echo '{}')
  jq '. + {"registry-mirrors": ["https://mirror.gcr.io"]}' <<<"$conf" | sudo tee /etc/docker/daemon.json >/dev/null
  sudo systemctl restart docker
fi
# pdftotext, pdffonts and pdfinfo (PDF tests), ffmpeg (video poster
# frames), age (the backup tests' keys).
sudo apt-get update -qq
sudo apt-get install -y -qq --no-install-recommends poppler-utils ffmpeg age >/dev/null
