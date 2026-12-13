#!/usr/bin/env bash
# Prove phone dial-in to Talk's meetings (docs/plans/talk-livekit.md,
# "Phone dial-in"): the dial-in agent's own tests (dialin/, a Go module of
# its own), then the whole chain with real parts, each a container on the
# host's network: Hearth's LiveKit and its SIP service at the versions
# deployed (deploy/livekit, deploy/sip), their Redis, the agent built from
# deploy/dialin/Dockerfile, and a phone built from LiveKit's SIP
# repository's own test caller (dialin/testdata/sipcall). The phone dials,
# keys the PIN, is let in, and a tone goes each way
# (internal/httpapi TestTalkDialInChain). No provider and no real number:
# the phone calls the SIP service directly.
#
#   scripts/test-dialin.sh     on a test machine: `the test runner go-test WORKTREE --dialin`
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
cd "$(dirname "$0")/.."
export GOTOOLCHAIN=auto

echo "test-dialin: the agent's own tests"
(cd dialin && go vet ./... && go test -count=1 -race ./...)

echo "test-dialin: images"
from() { sed -n 's/^FROM //p' "$1" | head -1; }
export TEST_DIALIN_LIVEKIT_IMAGE TEST_DIALIN_SIP_IMAGE TEST_DIALIN_AGENT_IMAGE=hearth-dialin-proof:agent TEST_DIALIN_CALLER_IMAGE=hearth-dialin-proof:caller
TEST_DIALIN_LIVEKIT_IMAGE=$(from deploy/livekit/Dockerfile)
TEST_DIALIN_SIP_IMAGE=$(from deploy/sip/Dockerfile)
export TEST_DIALIN_VALKEY_IMAGE=valkey/valkey:9.1.2-alpine
docker pull -q "$TEST_DIALIN_LIVEKIT_IMAGE" >/dev/null
docker pull -q "$TEST_DIALIN_SIP_IMAGE" >/dev/null
docker pull -q "$TEST_DIALIN_VALKEY_IMAGE" >/dev/null
DOCKER_BUILDKIT=1 docker build -q -t "$TEST_DIALIN_AGENT_IMAGE" -f deploy/dialin/Dockerfile . >/dev/null
DOCKER_BUILDKIT=1 docker build -q -t "$TEST_DIALIN_CALLER_IMAGE" dialin/testdata/sipcall >/dev/null

echo "test-dialin: the chain"
mkdir -p .work
plan=$(mktemp "$PWD/.work/dialin-plan.XXXXXX")
trap 'rm -f "$plan"' EXIT
echo "./internal/httpapi ^TestTalkDialIn" > "$plan"
NO_MAIL_SERVER=1 TEST_PLAN="$plan" scripts/test.sh -v "$@"
