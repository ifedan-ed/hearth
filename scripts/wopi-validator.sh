#!/usr/bin/env bash
# Microsoft's WOPI validator (wopi-validator-core, as ownCloud's CI image
# packs it) against a test Hearth: it plays an office engine and walks
# every WOPI operation on one empty document. Never against live.
#
#   scripts/wopi-validator.sh BASE_URL USER PASSWORD [testgroup]
#
# BASE_URL is a test Hearth on this machine (scripts/e2e-server.sh). The
# validator sends no proof, which Hearth refuses from an engine whose
# discovery has keys, as Hearth Office's has; so for the run the test
# Hearth's Office points at a stand-in engine, a discovery document
# without a proof key served on 127.0.0.1, and the settings are put back
# afterwards. USER is an admin there; the document /wopi-validator.docx
# is made empty, opened for editing and renamed, and the validator is
# handed its token.
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
base=${1:?BASE_URL} user=${2:?USER} pass=${3:?PASSWORD} group=${4:-}
# Scratch on disk in the checkout, never /tmp (kept in memory here; AGENTS.md).
scratch=$(cd "$(dirname "$0")/.." && pwd)/.work/scratch
mkdir -p "$scratch"
jar=$(mktemp "$scratch/wopi.XXXXXX")
standin=$(mktemp -d "$scratch/wopi-engine.XXXXXX")
saved=$scratch/$(basename "$standin").settings.json
srv= h=()
cleanup() {
  if [ -s "$saved" ]; then
    if curl -sf "${h[@]}" -H 'Content-Type: application/json' -X PUT --data-binary "@$saved" "$base/api/v1/admin/office" >/dev/null; then
      rm -f "$saved"
    else
      echo "the Office settings were not put back; they are kept in $saved" >&2
    fi
  else
    rm -f "$saved"
  fi
  [ -n "$srv" ] && kill "$srv" 2>/dev/null || true
  rm -rf "$jar" "$standin"
}
trap cleanup EXIT
csrf=$(curl -sf -c "$jar" -H "Origin: $base" -H 'Content-Type: application/json' \
  -d "{\"login\":\"$user\",\"password\":\"$pass\"}" "$base/api/v1/auth/signin" | jq -r .csrf)
h=(-b "$jar" -H "Origin: $base" -H "X-CSRF-Token: $csrf")
# The stand-in engine: its discovery only (the validator plays the engine).
eport=$(python3 -I -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])')
mkdir -p "$standin/hosting"
cat >"$standin/hosting/discovery" <<XML
<?xml version="1.0" encoding="utf-8"?>
<wopi-discovery><net-zone name="external-http"><app name="Word">
<action name="edit" ext="docx" urlsrc="http://127.0.0.1:$eport/edit?"/>
<action name="view" ext="docx" urlsrc="http://127.0.0.1:$eport/view?"/>
</app></net-zone></wopi-discovery>
XML
python3 -I -m http.server --bind 127.0.0.1 --directory "$standin" "$eport" >/dev/null 2>&1 &
srv=$!
for _ in $(seq 50); do curl -sf "http://127.0.0.1:$eport/hosting/discovery" >/dev/null && break; sleep 0.1; done
curl -sf "${h[@]}" "$base/api/v1/admin/office" | jq .settings >"$saved"
jq --arg e "http://127.0.0.1:$eport" --arg w "$base" '.enabled = true | .hearthOffice = {url: $e, internalUrl: $e} | .wopiUrl = $w | .wopiAllow = []' "$saved" |
  curl -sf "${h[@]}" -H 'Content-Type: application/json' -X PUT --data-binary @- "$base/api/v1/admin/office" >/dev/null
id=$(curl -sf "${h[@]}" -X PUT --data-binary '' "$base/api/v1/files/content?path=%2Fwopi-validator.docx" | jq -r .id)
open=$(curl -sf "${h[@]}" -H 'Content-Type: application/json' -d "{\"fileId\":$id,\"mode\":\"edit\"}" "$base/api/v1/office/open")
token=$(jq -r .fields.access_token <<<"$open")
ttl=$(jq -r .fields.access_token_ttl <<<"$open")
# The validator runs its tests on a file named *.wopitest only. Office opens
# no such kind, so the document is opened as a .docx and then renamed: the
# token is for the file, whatever its name. It replaces the last run's.
curl -sf "${h[@]}" -H 'Content-Type: application/json' -d '{"from":"/wopi-validator.docx","to":"/wopi-validator.wopitest","overwrite":true}' \
  "$base/api/v1/files/move" >/dev/null
args=(-w "$base/api/v1/wopi/files/$id" -t "$token" -l "$ttl" -s)
[ -n "$group" ] && args+=(-g "$group")
docker run --rm --network host owncloudci/wopi-validator "${args[@]}"
