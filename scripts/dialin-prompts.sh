#!/usr/bin/env bash
# Make the dial-in agent's prompts again (dialin/prompts/*.ogg; docs/plans/
# talk-livekit.md, "Prompts"): each sentence below spoken by a speech
# model through the model proxy (every model call goes through LiteLLM),
# then made Opus, mono, 48 kHz, 24 kb/s in 20 ms frames by ffmpeg, which
# is what the agent sends as it is. Run only when the wording changes;
# listen to each file before committing.
#
#   LITELLM_URL=http://127.0.0.1:4000 LITELLM_KEY_FILE=... DIALIN_TTS_MODEL=... DIALIN_TTS_VOICE=... scripts/dialin-prompts.sh
set -euo pipefail
cd "$(dirname "$0")/.."
: "${LITELLM_URL:?the model proxy}" "${LITELLM_KEY_FILE:?its key file}" "${DIALIN_TTS_MODEL:?a speech model on the proxy}" "${DIALIN_TTS_VOICE:?its voice}"
mkdir -p .work/prompts
say() {
  local name=$1 text=$2 raw=.work/prompts/$1.raw
  curl -fsS -o "$raw" -H "Authorization: Bearer $(cat "$LITELLM_KEY_FILE")" -H 'Content-Type: application/json' \
    "$LITELLM_URL/v1/audio/speech" \
    -d "$(python3 -c 'import json,sys; print(json.dumps({"model":sys.argv[1],"voice":sys.argv[2],"input":sys.argv[3],"response_format":"opus"}))' "$DIALIN_TTS_MODEL" "$DIALIN_TTS_VOICE" "$text")"
  ffmpeg -nostdin -loglevel error -y -i "$raw" -map_metadata -1 -c:a libopus -b:a 24k -application voip -frame_duration 20 -ac 1 -ar 48000 "dialin/prompts/$name.ogg"
}
say welcome "Welcome to Hearth. Please enter the meeting PIN, then press the hash key."
say wrong "That PIN is not right. Please enter it again, then press hash."
say waiting "Thank you. Please wait. Someone in the meeting will let you in."
say still-waiting "You are still waiting to be let in."
say blocked "There have been too many wrong PINs from this phone. Please try again later. Goodbye."
say refused "You were not let into this meeting. Goodbye."
say ended "This meeting has ended. Goodbye."
say no-pin "No PIN was entered. Goodbye."
say trouble "Sorry, something went wrong. Please call again. Goodbye."
rm -rf .work/prompts
