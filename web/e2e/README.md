# Browser tests

Playwright against a real Hearth built from this checkout
(scripts/e2e-server.sh) on throwaway Postgres and Valkey
(`scripts/test.sh --keep` prints their settings). Build the web app first
(`npm run build`): the server serves it from internal/web/dist.

```sh
eval "$(scripts/test.sh --keep)"     # from the repository's root
cd web && npm run build
E2E_PORT=18930 npx playwright test   # the everyday run
```

## What runs where

| Project | Browser and size | Runs |
| --- | --- | --- |
| desktop | Chromium, 1440x900 | every spec but the mobile audit |
| phone | Chromium (Pixel 7), 390x844 | every spec but the mobile audit |
| iphone-15 | WebKit, iPhone 15 (393x659) | mobile.spec.ts, walkthrough.spec.ts |
| iphone-se | WebKit, iPhone SE (375x667) | mobile.spec.ts, walkthrough.spec.ts |
| iphone-320 | WebKit, first iPhone SE (320x568) | mobile.spec.ts, walkthrough.spec.ts |

The whole audit (`npm run audit:mobile`, E2E_AUDIT=all) adds, for
mobile.spec.ts only: iphone-landscape (WebKit, 667x375), pixel (Chromium,
Pixel 7), pixel-landscape (Chromium, 844x390), ipad (WebKit, iPad Pro 11),
chrome, safari and firefox (desktop, 1440x900). CI runs the everyday set.

With `E2E_WEBKIT=1` two more projects run whichever specs are named on
the command line on Safari's engine: desktop-webkit (1440x900) and
iphone-webkit (iPhone 15). They are for changes to the shell, which every
screen stands in (`E2E_WEBKIT=1 npx playwright test e2e/launcher.spec.ts
e2e/shell.spec.ts --project=desktop-webkit --project=iphone-webkit`).
Most specs were written for Chromium and have not all been made to pass
there: see docs/todo.md, Tests.

Install the browsers once: `npx playwright install chromium webkit
firefox` (CI's Playwright image has them).

## The mobile audit

mobile.spec.ts walks every screen, dialog and menu with sample data and
phone-audit.ts measures each against the phone rules (docs/design.md,
"Phone"); a step it cannot reach is a fault too. Screenshots and the
findings (findings-<project>.jsonl) go to MOBILE_SHOTS, by default
screenshots/mobile/. Frames are measured from inside, never reached
into from the page (phone-audit.spec.ts, on desktop and the iPhone,
needs no server: `E2E_BASE_URL=https://host.test`). Mail needs the test mail server
(scripts/mail-server.sh), the Copilot the stand-in model
(E2E_COPILOT_STANDIN=1); without them those two areas skip.

```sh
E2E_PORT=18930 E2E_COPILOT_STANDIN=1 npm run audit:mobile
```

Against live, read-only apart from the temporary account's own sample
data (no admin, mail or model steps; nothing mailed out):

```sh
E2E_BASE_URL=https://hearth.example.org MOBILE_LIVE_USER=<temporary account> \
MOBILE_LIVE_PASSWORD=<its password> npx playwright test --project=iphone-15 --project=iphone-se mobile.spec
```

## The go-live check

web/golive/golive.spec.ts walks a running Hearth through what a person
uses every day, with two temporary accounts, at desktop size (Chromium)
and on an iPhone (WebKit): Office open, edit, save, reopen; a PDF drawn
on, saved, reopened; Notes text and ink; Talk messages both ways and a
call; Photos upload and view; a share from one to the other, versions
and the trash. web/golive/references.spec.ts (desktop) walks the citing
workflow: a RIS import, a collection, duplicates, the Copilot saving a
paper into the collection, and in Office the Citations tab (browsing,
PubMed with its abstract and Save to, one and several citations, an
edit, APA and Vancouver, the saved bibliography one field over a
paragraph per work with the style's hanging indent; the search box's
options menu and a work's details card). web/golive/references-touch.spec.ts
walks the same panel by touch: on an iPad's screen (desktop project) and
on an iPhone from the phone editor's menu, with text fields at 16px and
buttons 40px tall. web/golive/office-phone.spec.ts is a survey of
the phone editor against the desktop editor (Word, Excel and PowerPoint
on an iPhone in WebKit, Word on a Pixel in Chromium, the desktop
editor's tabs at desktop and iPad size): it prints PHONE| lines and
leaves golive-phone-*.png pictures, and a failing probe is printed, not
failed. It has its own config (web/golive.config.ts), so the
everyday suite never runs it, and it runs on the test machine, never on the
server:

```sh
# two accounts, deleted afterwards (AGENTS.md, live checks)
scripts/golive-dell.sh https://hearth.example.org <file with GOLIVE_A=, GOLIVE_B=, GOLIVE_PASSWORD=>
```

Screenshots go to web/screenshots/{desktop,iphone}/golive-*.png.

To check Rename and file name search, add `GOLIVE_FILES=1` to the
accounts file and append `file-names.spec.ts`. Use a fresh account.
The test looks up a generated file by its name, types over its stem,
checks the new path by ID and removes the file.

To check PDF editing and signing, add `GOLIVE_PDF=1` to the accounts
file and append `pdf.spec.ts` to the command. Use a new account with no
saved signature. The check creates and removes its own PDFs and test
signature. It leaves no browser recordings on either machine.

To check Talk recovery, add `GOLIVE_TALK=1` to the accounts file and
use two disposable ordinary accounts with Talk and calls enabled. Run
with `GOLIVE_CPUS=5` and append
`talk-recovery.spec.ts --project desktop --project phone` to the command.
The caller uses desktop Chromium. The receiver uses desktop Chromium
or an emulated 390 × 844 phone. The check closes just the caller's
signalling socket, reloads the receiver, then hangs up. It checks both
directions of an encrypted call and a changing shared display after each
recovery. Media travels through the configured service. The cameras,
microphones and shared display use generated input. No browser
recordings are kept. Remove both accounts after the run.

For an installation with plugNmeet, add `GOLIVE_MEETING_ORIGIN` to
the accounts file, for example `https://meet.example.org`. Run with
`GOLIVE_CPUS=4` and append `meetings.spec.ts` to the command. The check
opens a real public booking page and uses a separate calendar event
without attendees to exercise admission and shutdown. Chromium checks
incoming audio and video in both directions. WebKit joins as a listener.
This test disables tracing and screenshots to keep private links out of
artifacts. Remove the disposable accounts after the run.

To check a real appointment as well, add `GOLIVE_BOOKING_INBOX` with
a disposable, deliverable mailbox you control. The additional check
books and moves a slot, compares its link and time in Calendar, admits
a visitor, then cancels while both people are in the room. This sends
the usual booking messages to that mailbox. Without this setting the
test stops at the public form and sends no mail.

For a live Spaces check, add `GOLIVE_SPACES=1` to the accounts file and
append `spaces.spec.ts` to the command. Use two disposable accounts
with permission to work in a space and a running Office converter.

The optional meeting and Spaces checks run in desktop Chromium, a
Pixel 7 profile in Chromium and an iPhone profile in WebKit. Select a
single profile with `--project desktop`, `--project phone` or
`--project iphone`. Use a dedicated accounts file. To run both, append
`meetings.spec.ts spaces.spec.ts` to the command. Neither check
saves screenshots or traces. With either option enabled, the runner
discards the results directory on the test machine without copying it.

## Other settings

- E2E_PORT: this run's port; every other test service's port is a free
  one the config or its script picks (below).
- MAIL_TEST_DOVECOT=1 with scripts/mail-server.sh: the IMAP tests.
- The mail server is the Hearth Mail build scripts/mail-image names, on
  this machine already (the README's "The tests' mail server"); the
  services' script stops without it.
  MAIL_TEST_INTERNET=cloudflare lets it reach Cloudflare's API for
  mail-dns.spec's refused publish (a made-up token and name only).
- E2E_LITELLM_KEY_FILE: the real model for Dictate's tests.
- E2E_LANGUAGETOOL_URL: a throwaway LanguageTool for office-ai.spec's
  Spelling and grammar, started by hand on 127.0.0.1 with the image of
  deploy/languagetool, for example `docker run -d --name
  hearth-test-languagetool-$E2E_PORT -p 127.0.0.1::8010 --memory 1536m -e
  Java_Xmx=768m <that image>`, then `export
  E2E_LANGUAGETOOL_URL=http://$(docker port hearth-test-languagetool-$E2E_PORT
  8010/tcp)`.
- E2E_OFFICE_PLUGINS (scripts/office-engines.sh): add-ins mounted over the
  engine image's own, to test add-ins before an image carries them; fill
  the folder with hearth-office's hearth/install-plugins.sh.
- pdf/bin (scripts/build-pdf-engine.sh): the PDF and signing tests.

## A complete local run

The same run, sharded over GitHub's runners and done in about half an
hour, is `scripts/gh-test.sh` (AGENTS.md, "Running tests on GitHub");
scripts/ci/e2e-shard.sh is the steps below in one script.

Without the parts below, the specs that need them skip (each says why).
In this order, from the checkout's root, every heavy step through
loadwait:

```
# 1. Builds (each also feeds the Go suite)
(cd web && /usr/local/bin/loadwait npm ci)
scripts/build-crypt.sh            # end-to-end encryption, before the web build
scripts/build-onenote.sh          # the OneNote reader, embedded in the server
scripts/build-pdf-text.sh         # the in-place PDF text editor, before the web build
scripts/fetch-typst.sh            # Typst: typst.spec, signing records (signing, signing-legal)
scripts/build-pdf-engine.sh       # PDF, signing, apps.spec's PDF entry
scripts/build-image-engine.sh     # pictures.spec, thumbnails
scripts/pdftools/build.sh         # the fidelity harness's quick part (Go suite)
(cd web && /usr/local/bin/loadwait npm run build)

# 2. Services, on your own E2E_PORT (one port for all of them)
export E2E_PORT=18989
MAIL_TEST_DOVECOT=1 MAIL_TEST_QDRANT=1 scripts/test.sh --keep > .work/env-e2e.sh
. .work/env-e2e.sh                # Postgres, Valkey, S3 (Silo), Vaultwarden, Hearth Mail, Dovecot, Qdrant
export E2E_SMTP=$MAIL_TEST_DOVECOT_SMTP      # digest.spec sends a real preview

# 3. Switches: the config picks free ports for these itself
export E2E_COPILOT_STANDIN=1      # the stand-in model: copilot, copilot-speed
export E2E_PDF_TSA=1              # a test timestamp authority: signing at B-LT
export E2E_CLAMD=1                # a stand-in clamd: scanner.spec

# 4. Public sample books for the speed tests (pdf.spec, reader.spec)
mkdir -p .work/samples && cd .work/samples
curl -fLO https://greenteapress.com/thinkpython2/thinkpython2.pdf
curl -fL -o pdfref.pdf https://opensource.adobe.com/dc-acrobat-sdk-docs/pdfstandards/PDF32000_2008.pdf
curl -fLO https://github.com/IDPF/epub3-samples/releases/download/20230704/moby-dick.epub
cd ../.. && export E2E_PDF_SAMPLES=$PWD/.work/samples E2E_READER_SAMPLES=$PWD/.work/samples

# 5. The run
cd web && /usr/local/bin/loadwait npx playwright test
```

Separate runs, because they change the server's settings:

- Spaces document viewing: `scripts/gh-test.sh --specs spaces-library.spec.ts`
  starts the pinned Office engine for this focused run. The ordinary
  suite skips the real DOCX case when no engine is configured.
- Office (office.spec): `E2E_OFFICE_DIR=$PWD/.work/office
  scripts/office-engines.sh up` prints the settings to export (its
  container and ports are this E2E_PORT's own; about 4 GB of memory at
  most), then `npx playwright test office`, then `scripts/office-engines.sh
  down`. Convert to PDF goes through the same engine (pdf.spec's convert
  step, details-pane.spec's PDF section): run `npx playwright test pdf
  details-pane` with it up; without it those steps are skipped. The
  Go test of the real engine (TestConvertToPDFRealEngine) takes the same
  settings as TEST_OFFICE_URL, TEST_OFFICE_JWT_SECRET and
  TEST_OFFICE_RELAY, with no e2e server running on that relay.
- The real model, through LiteLLM only (dictate, read aloud, search by
  meaning in mail-more, the office assistant): `E2E_LITELLM_KEY_FILE`
  names the key file; it replaces the stand-in, so the Copilot's specs
  then skip. Run those specs on their own.
- Photos' scroll test of a 100,000-photo library:
  `E2E_PHOTOS_COUNT=100000 npx playwright test photos-bench`.

What stays skipped in a complete run, by design: tests checked once at
desktop width (or once on the phone), and the stand-in model's tests
when the real model is used.

Clean up: `docker rm -f` the containers .work/env-e2e.sh names on its
"remove with" line.

<!-- Office browser tests of the release, group 4. -->
