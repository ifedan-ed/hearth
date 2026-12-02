#!/usr/bin/env bash
# The Copilot's evaluation (docs/copilot-v2.md C1; docs/bench/copilot-eval/
# README.md): build the corpus, load it into a throwaway Hearth, ask the
# 130 questions through the Copilot, score them. Everything runs on
# throwaway servers (Postgres, Valkey, MinIO, a Dovecot for the mail, the
# Hearth built from this checkout), removed afterwards.
#
#   scripts/eval-copilot.sh [--arm N] [--reranker R] [--answers] [--slice N] [--check]
#   scripts/eval-copilot.sh --general [--label L]
#
#   --arm N        1 to 5 (default 1: the Copilot as it is today)
#   --reranker R   none (default), or a LiteLLM rerank model (arms 4 and 5)
#   --answers      ask the real model (LiteLLM) instead of calling the tools
#                  through the stand-in; needs EVAL_MODEL and
#                  EVAL_LITELLM_KEY_FILE (EVAL_LITELLM_URL, default
#                  http://127.0.0.1:4000); model calls go through a counting
#                  proxy that records tokens, time and cost
#   --slice N      only a slice of N documents and a third of the questions,
#                  without mail (CI; no Dovecot is started)
#   --hard         the hard cases instead (corpus/hard.go: an answer that is
#                  nowhere, one spread over mail and the calendar, a very
#                  long thread, a question naming no place), their few
#                  messages and events added to the corpus; with --answers.
#                  The results go to results/<date>-hard-<label>.json
#                  (--label, default run).
#   --check        fail when the run scores under
#                  docs/bench/copilot-eval/thresholds.json
#   --general      the general-questions set instead (scripts/copilot-eval/
#                  general): its own few files in one account, the real
#                  model (EVAL_MODEL, EVAL_LITELLM_KEY_FILE), the index's
#                  embeddings from EVAL_EMBED_MODEL; the results go to
#                  docs/bench/copilot-eval/results/<date>-general-<label>.json.
#                  EVAL_MODELS=a,b asks each of those chat models (people
#                  are let choose them); EVAL_WEB_SEARCH names LiteLLM's
#                  search tool for the web.
#                  scripts/eval-copilot-general.sh runs it on live.
#
# Arms 2 to 5 search the content index, whose embeddings come from the
# real LiteLLM's EVAL_EMBED_MODEL (an embedding model's LiteLLM name, then
# required) when EVAL_LITELLM_KEY_FILE is given, else from the stand-in's word-hash
# vectors ("standin-embed": free and repeatable, for CI; they test the
# wiring, not meaning). The index is waited for before the questions.
#
# A full run writes docs/bench/copilot-eval/results/<date>-arm<N>-<R>-<mode>.json
# (a slice writes into its work folder). With TEST_DATABASE_URL and
# TEST_VALKEY_URL already set (CI), those servers are used instead of new
# containers. The test server, the stand-in model and the recording
# proxy listen on free ports the kernel picks (EVAL_PORT names the
# server's instead): fixed ones landed on helpers' test servers.
set -euo pipefail
cd "$(dirname "$0")/.."
export GOTOOLCHAIN=auto

arm=1 reranker=none mode=retrieval slice=0 check=false general=false hard=false label=run
while [ $# -gt 0 ]; do
  case "$1" in
    --general) general=true mode=answers arm=3 slice=-1 ;;
    --label) label=$2; shift ;;
    --arm) arm=$2; shift ;;
    --reranker) reranker=$2; shift ;;
    --answers) mode=answers ;;
    --slice) slice=$2; shift ;;
    --check) check=true ;;
    --hard) hard=true ;;
    *) echo "eval-copilot.sh: unknown option $1" >&2; exit 2 ;;
  esac
  shift
done
# freeport prints a port nobody listens on, as the kernel picks it.
freeport() { python3 -I -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])'; }
port=${EVAL_PORT:-$(freeport)}
if [ "$mode" = answers ]; then
  : "${EVAL_MODEL:?an answers run needs EVAL_MODEL}" "${EVAL_LITELLM_KEY_FILE:?an answers run needs EVAL_LITELLM_KEY_FILE}"
fi

# Another server on a port given by hand would answer the readiness
# check instead.
if (echo >"/dev/tcp/127.0.0.1/$port") 2>/dev/null; then
  echo "eval-copilot.sh: port $port is taken" >&2
  exit 1
fi

id=$$
work=$PWD/.work/eval-$id
mkdir -p "$work"
pids=() containers=()
cleanup() {
  status=$?
  # On a failure, the server's last words.
  [ "$status" != 0 ] && [ -f "$work/server.log" ] && { echo "--- the test server's log, last lines:" >&2; tail -40 "$work/server.log" >&2; }
  for p in "${pids[@]}"; do kill "$p" 2>/dev/null || true; done
  wait 2>/dev/null || true
  [ ${#containers[@]} -gt 0 ] && docker rm -f "${containers[@]}" >/dev/null 2>&1
  rm -rf "$work"
  rmdir "$PWD/.work" 2>/dev/null || true
}
trap cleanup EXIT

go build -o "$work/copilot-eval" ./scripts/copilot-eval
ev="$work/copilot-eval"

# Throwaway Postgres, Valkey and MinIO (no JMAP server: mail is Dovecot's),
# unless they are given (CI's service containers: TEST_DATABASE_URL set).
if [ -z "${TEST_DATABASE_URL:-}" ]; then
  keep=$(NO_MAIL_SERVER=1 scripts/test.sh --keep)
  eval "$(grep '^export' <<<"$keep")"
  read -r -a made <<<"$(sed -n 's/^# remove with: docker rm -f \([^;]*\);.*/\1/p' <<<"$keep")"
  containers+=("${made[@]}")
fi
imap=
if [ "$slice" = 0 ] && ! $general; then
  eval "$(scripts/mailtest/dovecot.sh "hearth-test-evaldc-$id")"
  containers+=("hearth-test-evaldc-$id")
  imap=$DOVECOT_IMAP
fi

export E2E_PORT=$port E2E_ADMIN_PASSWORD=eval-admin-$id-$RANDOM E2E_EXTERNAL=$work/external
embed=
if [ "$arm" -ge 2 ]; then
  if [ -n "${EVAL_LITELLM_KEY_FILE:-}" ]; then
    embed=${EVAL_EMBED_MODEL:?arms 2 to 5 with the real LiteLLM need EVAL_EMBED_MODEL}
    # Retrieval runs chat with the stand-in; its embeddings are passed on.
    export STANDIN_EMBED_UPSTREAM=${EVAL_LITELLM_URL:-http://127.0.0.1:4000} STANDIN_EMBED_KEY_FILE=$EVAL_LITELLM_KEY_FILE STANDIN_EMBED_MODELS=$embed
  else
    embed=standin-embed
  fi
  export E2E_INDEX_EMBED_MODEL=$embed
fi
# Ada's test mailbox is on 127.0.0.1, which only this switch lets Hearth reach.
export MAIL_ALLOW_PRIVATE_SERVERS=true
if [ "$mode" = answers ]; then
  pport=$(freeport)
  "$ev" proxy -listen "127.0.0.1:$pport" -upstream "${EVAL_LITELLM_URL:-http://127.0.0.1:4000}" -key-file "$EVAL_LITELLM_KEY_FILE" -log "$work/proxy.log" &
  pids+=($!)
  export E2E_LITELLM_URL=http://127.0.0.1:$pport E2E_LITELLM_KEY_FILE=$EVAL_LITELLM_KEY_FILE E2E_COPILOT_MODEL=$EVAL_MODEL
else
  export E2E_COPILOT_STANDIN=1 E2E_STANDIN_PORT=$(freeport)
fi
# The throwaway server indexes its corpus whatever the rest of this shared
# server is doing: its backlog would otherwise wait while the machine's
# memory is at 80 % (JOBS_PAUSE_MEMORY_PERCENT), which on a busy day is
# for hours (2026-12-02: arm 6 never finished, 412 index jobs held). The
# whole run already waits for room through loadwait.
export JOBS_PAUSE_MEMORY_PERCENT=100 JOBS_PAUSE_CPU_PERCENT=100
scripts/e2e-server.sh >"$work/server.log" 2>&1 &
pids+=($!)
for _ in $(seq 1 600); do
  curl -fsS "http://localhost:$port/healthz" >/dev/null 2>&1 && break
  sleep 0.5
done
curl -fsS "http://localhost:$port/healthz" >/dev/null || { tail -30 "$work/server.log" >&2; exit 1; }

pw=eval-$id-$RANDOM-password
if $general; then
  mkdir -p docs/bench/copilot-eval/results
  out=docs/bench/copilot-eval/results/$(date +%F)-general-$label.json
  GENERAL_PASSWORD=$pw "$ev" general -url "http://localhost:$port" -admin-password "$E2E_ADMIN_PASSWORD" -login evalperson \
    -label "$label" -wait 60s -models "${EVAL_MODELS:-}" -allow-models "${EVAL_MODELS:-}" -web-search "${EVAL_WEB_SEARCH:-}" -out "$out"
  echo "results: $out"
  exit 0
fi
wait=()
[ "$arm" -ge 2 ] && wait=(-wait-index)
hardflag=()
$hard && hardflag=(-hard)
"$ev" load -url "http://localhost:$port" -admin-password "$E2E_ADMIN_PASSWORD" -password "$pw" -imap "$imap" -slice "$slice" "${wait[@]}" "${hardflag[@]}"

if [ "$slice" = 0 ]; then
  mkdir -p docs/bench/copilot-eval/results
  tag=
  [ "$embed" = standin-embed ] && tag=-standin
  out=docs/bench/copilot-eval/results/$(date +%F)-arm$arm-$reranker-$mode$tag.json
  $hard && out=docs/bench/copilot-eval/results/$(date +%F)-hard-$label.json
else
  out=$work/slice.json
fi
args=(-url "http://localhost:$port" -password "$pw" -arm "$arm" -reranker "$reranker" -embed "$embed" -slice "$slice" -out "$out" "${hardflag[@]}")
[ "$mode" = answers ] && args+=(-model "$EVAL_MODEL" -proxy-log "$work/proxy.log")
"$ev" "$mode" "${args[@]}"
echo "results: $out"
if $check; then
  "$ev" check -thresholds docs/bench/copilot-eval/thresholds.json "$out"
fi
