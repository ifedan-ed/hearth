#!/usr/bin/env bash
# Fetch a real Chromium 109 (the oldest Chrome Hearth supports: the last
# for Windows 7 and 8; docs/design.md, "Browsers") into
# .work/chromium-109, for the chrome-109 Playwright project
# (web/playwright.config.ts): the PDF screens on the engine itself, not a
# newer one with built-ins taken away. It is the build Playwright 1.29
# shipped (revision 1041, Chromium 109.0.5414.46), from Playwright's own
# download host; the checksum is checked and a mismatch stops here.
#
#   scripts/fetch-old-chromium.sh
#   E2E_OLD_CHROMIUM=.work/chromium-109/chrome-linux/chrome npx playwright test --project chrome-109
set -euo pipefail
cd "$(dirname "$0")/.."
url=https://playwright.azureedge.net/builds/chromium/1041/chromium-linux.zip
sum=1ec3528cecff35bd20184dc7fd07deb794624023607388b0ea8fda696730805d
dest=.work/chromium-109
if [ -x "$dest/chrome-linux/chrome" ] && "$dest/chrome-linux/chrome" --version | grep -q ' 109\.'; then
  echo "$PWD/$dest/chrome-linux/chrome"
  exit 0
fi
mkdir -p .work
work=$(mktemp -d "$PWD/.work/chromium-XXXXXX")
trap 'rm -rf "$work"' EXIT
curl -fsSL -o "$work/chromium.zip" "$url"
echo "$sum  $work/chromium.zip" | sha256sum -c --quiet
rm -rf "$dest"
mkdir -p "$dest"
unzip -q "$work/chromium.zip" -d "$dest"
"$dest/chrome-linux/chrome" --version >&2
echo "$PWD/$dest/chrome-linux/chrome"
