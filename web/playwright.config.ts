// End-to-end tests: every screen at desktop and phone width, against a real
// hearth built from this checkout (scripts/e2e-server.sh) on throwaway
// Postgres and Valkey. Screenshots of every screen go to screenshots/.
import { execFileSync } from 'node:child_process'
import { generateKeyPairSync } from 'node:crypto'
import { defineConfig, devices } from '@playwright/test'

const port = Number(process.env.E2E_PORT ?? 18930)

// freePort asks the kernel for a port nobody listens on. The helpers'
// test servers sit a few ports apart (each its own E2E_PORT), so a port
// picked by hand or derived from E2E_PORT lands on another helper's
// server sooner or later: on 2026-11-25 a stand-in clamd given 18993 by
// hand could not start, and the test server sent its virus checks to
// another helper's Hearth. The config runs once, before the server and
// the workers, which inherit what it sets in process.env.
// A probe closes before the next one starts. The kernel can therefore
// return the same port twice, even on an otherwise idle machine.
const plannedPorts = new Set([port, Number(process.env.E2E_STANDIN_PORT ?? 0)])
function freePort(udp = false): number {
  const js = `
    const udp = process.argv[1] === 'udp'
    const s = udp ? require('node:dgram').createSocket('udp4') : require('node:net').createServer()
    s.once('listening', () => { console.log(s.address().port); s.close() })
    s[udp ? 'bind' : 'listen'](0, '127.0.0.1')
  `
  for (let attempt = 0; attempt < 32; attempt++) {
    const picked = Number(execFileSync(process.execPath, ['-e', js, udp ? 'udp' : 'tcp']).toString().trim())
    if (plannedPorts.has(picked)) continue
    plannedPorts.add(picked)
    return picked
  }
  throw new Error('Could not allocate distinct ports for the browser test services')
}

// chosen sets a setting the config chooses itself. One given by hand is
// refused, so each service has one way to be asked for (its switch). The
// workers load this file again with the runner's settings inherited
// (TEST_WORKER_INDEX is theirs): they keep what the runner chose.
function chosen(name: string, value: () => string) {
  if (process.env.TEST_WORKER_INDEX !== undefined) return
  if (process.env[name]) throw new Error(`${name} is chosen by web/playwright.config.ts; set its switch instead (web/e2e/README.md)`)
  process.env[name] = value()
}
// Only preselect ports needed by both the test workers and the server.
// The stand-in model reports its own open listener to e2e-server.sh.
// E2E_CLAMD=1: the stand-in clamd (scanner.spec.ts) and its control port.
if (process.env.E2E_CLAMD) {
  chosen('E2E_CLAMD_PORT', () => String(freePort()))
  chosen('E2E_CLAMD_CONTROL_PORT', () => String(freePort()))
}
// E2E_PDF_TSA=1: the test timestamp authority (scripts/tsa), which
// scripts/e2e-server.sh starts on E2E_PDF_TSA_PORT (signing.spec.ts then
// signs at B-LT).
if (process.env.E2E_PDF_TSA) {
  chosen('E2E_PDF_TSA_PORT', () => String(freePort()))
  chosen('E2E_PDF_TSA_URL', () => `http://127.0.0.1:${process.env.E2E_PDF_TSA_PORT}`)
}
// E2E_CALLS=1: a real LiveKit for Talk's calls (scripts/e2e-server.sh;
// talk-calls.spec.ts): its signalling, ICE/TCP and UDP ports, and the
// secret of its key pair, which the spec also signs an outsider's token
// with.
if (process.env.E2E_CALLS) {
  for (const k of ['E2E_CALLS_PORT', 'E2E_CALLS_TCP_PORT', 'E2E_CALLS_UDP_PORT']) chosen(k, () => String(freePort(k === 'E2E_CALLS_UDP_PORT')))
  chosen('E2E_CALLS_SECRET', () => 'e2e-calls-' + Math.random().toString(36).slice(2) + Math.random().toString(36).slice(2) + Math.random().toString(36).slice(2))
}
// E2E_RECORDER=1 (recorder.config.ts): with it, LiveKit's recorder too; the
// port its own templates are served on.
if (process.env.E2E_RECORDER) chosen('E2E_RECORDER_PORT', () => String(freePort()))
// Browser notifications (web-push.spec.ts): the stand-in push service's
// port, which the server allows as PUSH_WEB_TEST_SERVICE, and a VAPID key
// pair made for this run (scripts/e2e-server.sh gives both to the server).
chosen('E2E_WEBPUSH_PORT', () => String(freePort()))
if (process.env.TEST_WORKER_INDEX === undefined && !process.env.E2E_WEBPUSH_VAPID) {
  const jwk = generateKeyPairSync('ec', { namedCurve: 'P-256' }).privateKey.export({ format: 'jwk' })
  const pub = Buffer.concat([Buffer.from([4]), Buffer.from(jwk.x!, 'base64url'), Buffer.from(jwk.y!, 'base64url')]).toString('base64url')
  process.env.E2E_WEBPUSH_VAPID = `${pub} ${jwk.d}`
}
// The throwaway mail server (MAIL_TEST_DOVECOT=1, started by
// scripts/test.sh --keep) also takes Hearth's own mail: sign-in codes,
// reset links, invitations (e2e/mailbox.ts reads them back). E2E_SMTP
// given by hand names another server.
if (process.env.MAIL_TEST_DOVECOT_SMTP) process.env.E2E_SMTP ??= process.env.MAIL_TEST_DOVECOT_SMTP
process.env.E2E_ADMIN_PASSWORD ??= 'e2e-admin-' + Math.random().toString(36).slice(2)
// The folder a backup may go to in the backups test (inside the run's
// own test results, removed with them).
process.env.E2E_BACKUP_ROOT ??= new URL('test-results/backups', import.meta.url).pathname
// The server folder admins may mount in the external storage test.
process.env.E2E_EXTERNAL ??= new URL('test-results/external', import.meta.url).pathname

// What the older engines' projects run: the short walk, or with
// E2E_OLD_ENGINE=1 the PDF and reader specs whole.
const oldEngineSpecs = process.env.E2E_OLD_ENGINE ? /[\\/](old-engine|pdf|reader|pdf-edit)\.spec\.ts$/ : /old-engine\.spec\.ts$/

// --project kerberos-real asked for (the project below); kept in the
// environment for the workers, which load this file without arguments.
if (process.argv.some((a) => a.endsWith('kerberos-real'))) process.env.E2E_KERBEROS_REAL = '1'
const kerberosReal = process.env.E2E_KERBEROS_REAL === '1'
// The same for the PDF workspace's measurements on long files
// (pdf-measure.spec.ts: --project pdf-measure, --project pdf-measure-phone).
if (process.argv.some((a) => /(^|=)pdf-measure(-phone)?$/.test(a))) process.env.E2E_PDF_MEASURE = '1'
const pdfMeasure = process.env.E2E_PDF_MEASURE === '1'
// And for large calls (calls-measure.spec.ts: --project calls-measure).
if (process.argv.some((a) => /(^|=)calls-measure$/.test(a))) process.env.E2E_CALLS_MEASURE = '1'
const callsMeasure = process.env.E2E_CALLS_MEASURE === '1'
// And for how fast a call answers each press (calls-speed.spec.ts:
// --project calls-speed, --project calls-speed-phone). The pages reach
// LiveKit's signalling through the spec's own relay, which can delay it.
if (process.argv.some((a) => /(^|=)calls-slow$/.test(a))) process.env.E2E_CALLS_SLOW = '1'
if (process.argv.some((a) => /(^|=)calls-speed(-phone)?$/.test(a))) process.env.E2E_CALLS_SPEED = '1'
const callsSpeed = process.env.E2E_CALLS_SPEED === '1'
if (callsSpeed) chosen('E2E_CALLS_RELAY_PORT', () => String(freePort(false)))
// And for how fast its chats do (chats-speed.spec.ts: --project
// chats-speed, --project chats-speed-phone).
if (process.argv.some((a) => /(^|=)chats-speed(-phone)?$/.test(a))) process.env.E2E_CHATS_SPEED = '1'
const chatsSpeed = process.env.E2E_CHATS_SPEED === '1'
// And for how every app opens (apps-measure.spec.ts: --project apps-measure,
// --project apps-measure-phone).
if (process.argv.some((a) => /(^|=)apps-measure(-phone)?$/.test(a))) process.env.E2E_APPS_MEASURE = '1'
const appsMeasure = process.env.E2E_APPS_MEASURE === '1'
// And for calls between three whole servers (servers-calls.spec.ts:
// --project servers).
if (process.argv.some((a) => /(^|=)servers$/.test(a))) process.env.E2E_SERVERS = '1'
const servers = process.env.E2E_SERVERS === '1'

export default defineConfig({
  testDir: 'e2e',
  timeout: 60_000,
  expect: { timeout: 10_000 },
  // One server, one database: the tests make their own accounts, but run
  // one at a time so timings and the event stream are not shared.
  fullyParallel: false,
  workers: 1,
  retries: 0,
  reporter: [['list']],
  outputDir: 'test-results',
  use: {
    // E2E_BASE_URL: a running Hearth (the live check of the mobile audit,
    // with MOBILE_LIVE_USER); no test server is started then.
    baseURL: process.env.E2E_BASE_URL ?? `http://localhost:${port}`,
    trace: 'retain-on-failure',
    screenshot: 'only-on-failure',
  },
  // desktop and phone (Chromium) run every spec but the mobile audit.
  // The iPhones (WebKit, as iOS Safari) run the mobile audit
  // (e2e/mobile.spec.ts, docs/design.md "Phone") and the walkthrough's
  // regression checks: iPhone 15, the 375 px iPhone SE, and the 320 px
  // first iPhone SE as the narrowest phone still in use.
  projects: [
    { name: 'desktop', testIgnore: /(mobile|old-engine|calls-measure|(calls|chats)-speed|calls-slow|apps-measure)\.spec\.ts/, use: { ...devices['Desktop Chrome'], viewport: { width: 1440, height: 900 } } },
    { name: 'phone', testIgnore: /(mobile|old-engine|calls-measure|(calls|chats)-speed|calls-slow|apps-measure)\.spec\.ts/, use: { ...devices['Pixel 7'], viewport: { width: 390, height: 844 } } },
    // Photos, PDF detection and form fields, the Copilot's chat, Typst
    // documents, selecting by touch and the Connect a device page (the
    // one press that gives a device the person's files) on an iPhone
    // (WebKit, as iOS Safari): viewing must be flawless on phones
    // (AGENTS.md, Phones).
    { name: 'iphone', testMatch: /(back-everywhere(-apps)?|pdf-print|no-office|meetings(-look)?|files-open|admin-apps|saved-pages|comments-markdown|files-remembered|apps-remembered|admin-meetings|pdf-ticks|-scroll|phone-profile(-handoff)?|-mail|forms(-extras|-build)?|files-return|files-path|search(-look|-speed|-groups|-states|-found|-epub)?|docs-site|help|photos(-bench|-app)?|pdf-detect|talk-delete(-for-me)?|talk-servers|talk-encrypted-servers|talk-servers-calls|office-pictures|server-invites|pdf-form-layer|pdf-panels|copilot(-chat|-speed|-pictures|-stream|-presentation|-report|-infographic|-drop|-pages|-memory|-queue|-workbook|-maildrafts|-retitle|-side)?|typst(-live)?|guest-pdf|pdf-save-copy|signing(-legal|-phone|-scripts|-mails|-add|-placeholders|-field|-places|-drafts|-namedate|-ways)?|pdf-scripts|selection|design-system|phone-audit|office-phone|office-app|office-repair|office-versions|archives|details-pane|backups|backups-mail|personal-backups|mail-mailboxes|mail-person-card|reader(-aloud|-more|-library|-chrome|-lookup|-zoom|-jump|-search|-ab|-audiobook)?|app-inset|appointments(-layout)?|interviews(-scores)?|booking-flow|bookings|pdf-book|pdf-tools|pdf-ocr|sync-devices|app-signin|signin(-designs|-self|-code)?|home(-zone|-file-menu)?|sharing(-servers)?|guests|organisations|sso(-saml)?|kerberos|mail-org|mail-admin|mail-flow|mail-care|e2ee-(links|open)|mail-compose(-shots)?|mail-files|mail-keeps|mail-mailto|mail-reply-quote|pdf-edit|pdf-ios-edit|keyboard-pan|pdf-forms|tables(-live|-edits)?|spaces-wiki|spaces-edit|spaces-comments|spaces-library|spaces-text|spaces-reopen|spaces-layout|spaces-open|office-spaces|deck-documents|deck-more|plugnmeet-(appointments|calendar|recording)|meeting-connections|conference-(calendar|appointments|join|flow)|calendar(-moves)?|meeting-(loading|left)|talk(-files|-previews|-markdown|-threads|-plus|-look|-steady|-standard|-bots|-meetings|-pins|-mute|-admin-rooms|-hide|-stickers|-dialin|-group-call|-ready|-list-menu|-send-file)?|link-upload|folder-upload|admin-system|admin-quotas|references(-folders)?|notes-ink|notes-diary|notes-tags|notes-sections|notes-clipper|tasks|textfile|deploy-pages|notes-paste|notes-tables|files-views|immich-photos|notes-default|notes-links|pdf-contents|pdf-links|pdf-views|picker-new-folder|picture-tools|no-access|spaces-template|send-open-file)\.spec\.ts/, use: { ...devices['iPhone 15'] } },
    // Editing PDF text in place, also in WebKit (Safari's engine) at both
    // widths: text input, selection and input methods differ there. The
    // sign-in designs on a desktop Safari too: every design, every state.
    // The reader's canvas cap on an iPad's 2x screen (reader-speed.spec).
    // Office's add-in panels closing, with the microphone let go, in
    // Safari's engine and Firefox too (office-addins-close.spec). Deleting
    // a Talk message on a desktop Safari as well (talk-delete.spec).
    // A plain text file edited and saved in Safari's engine on a computer
    // too (textfile.spec; the iPhone lane above has it at phone width).
    // The editor's right-click Paste on the first try (office-paste.spec),
    // in Safari's engine and Firefox too: each has its own rule for a
    // clipboard read.
    { name: 'ipad-webkit', testMatch: /(reader-speed|drop|notes-ink)\.spec\.ts/, use: { ...devices['iPad Pro 11'] } },
    // (E2E_WEBKIT's desktop-webkit below takes its place, as a project of
    // the same name: both ran each of these specs twice.)
    ...(process.env.E2E_WEBKIT ? [] : [
      { name: 'desktop-webkit', testMatch: /(files-return|files-links|pdf-print|pdf-textedit(-draw)?|pdf-book|signin-designs|signin-self|signin-code|kerberos|office-addins-close|office-address-change|signing-mails|mail-designs|textfile|e2ee-(links|open)|talk-delete|talk-files|talk-previews|office-paste|office-typing|picker-new-folder|tables-edits)\.spec\.ts/, use: { ...devices['Desktop Safari'], viewport: { width: 1440, height: 900 } } },
    ]),
    // The PDF Edit mode's clicks in Firefox too (Maintainer edits there):
    // pointer and focus events come in another order than in Chromium.
    // And the search's states (search-states.spec.ts): the page that
    // went blank on 2026-12-06 was Firefox's.
    // And a draft found by a search (mail-draft-search.spec.ts): met in
    // Firefox on 2026-12-10. (The iphone project above has it by its
    // name's end, "search".) And names as links (files-links.spec.ts):
    // Ctrl-click and the middle button are each engine's own.
    { name: 'desktop-firefox', testMatch: /(notes-clipper|files-links|talk-files|talk-previews|e2ee-(links|open)|pdf-edit|pdf-print|pdf-textedit|pdf-forms|pdf-form-layer|pdf-ticks|signing-field|office-addins-close|office-address-change|office-paste|office-typing|search|search-states|search-groups|search-found|mail-draft-search|web-push|talk-ready|talk-blur|tables-edits)\.spec\.ts/, use: { ...devices['Desktop Firefox'], viewport: { width: 1440, height: 900 } } },
    // Kerberos sign-in in the real browsers (kerberos-real.spec.ts): a
    // real MIT KDC in Docker and Chromium's and Firefox's own Negotiate.
    // Defined only when asked for by name (--project kerberos-real), as on
    // the test machine, so no whole run starts it; every other project skips the
    // spec and says why. The workers load this file again without the
    // arguments, so the choice is passed on in the environment.
    ...(kerberosReal ? [
      { name: 'kerberos-real', testMatch: /kerberos-real\.spec\.ts/, use: { ...devices['Desktop Chrome'], viewport: { width: 1440, height: 900 } } },
    ] : []),
    // The PDF workspace measured on long files, when asked for by name
    // (pdf-measure.spec.ts; minutes long, so in no whole run): at desktop
    // size and at a phone's, where the spec slows the main thread.
    ...(pdfMeasure ? [
      { name: 'pdf-measure', testMatch: /pdf-measure\.spec\.ts/, use: { ...devices['Desktop Chrome'], viewport: { width: 1440, height: 900 } } },
      { name: 'pdf-measure-phone', testMatch: /pdf-measure\.spec\.ts/, use: { ...devices['Pixel 7'], viewport: { width: 390, height: 844 } } },
    ] : []),
    // What a large call and a day of interviews cost, when asked for by name
    // (calls-measure.spec.ts; ten minutes of a whole machine).
    ...(appsMeasure ? [
      { name: 'apps-measure', testMatch: /apps-measure\.spec\.ts/, use: { ...devices['Desktop Chrome'], viewport: { width: 1440, height: 900 } } },
      { name: 'apps-measure-phone', testMatch: /apps-measure\.spec\.ts/, use: { ...devices['Pixel 7'], viewport: { width: 390, height: 844 } } },
    ] : []),
    ...(servers ? [
      { name: 'servers', testMatch: /servers-calls\.spec\.ts/, testIgnore: /talk-servers-calls/, use: { ...devices['Desktop Chrome'], viewport: { width: 1440, height: 900 } } },
    ] : []),
    ...(callsSpeed ? [
      { name: 'calls-speed', testMatch: /calls-speed\.spec\.ts/, use: { ...devices['Desktop Chrome'], viewport: { width: 1440, height: 900 } } },
      { name: 'calls-speed-phone', testMatch: /calls-speed\.spec\.ts/, use: { ...devices['Pixel 7'], viewport: { width: 390, height: 844 } } },
    ] : []),
    ...(chatsSpeed ? [
      { name: 'chats-speed', testMatch: /chats-speed\.spec\.ts/, use: { ...devices['Desktop Chrome'], viewport: { width: 1440, height: 900 } } },
      { name: 'chats-speed-phone', testMatch: /chats-speed\.spec\.ts/, use: { ...devices['Pixel 7'], viewport: { width: 390, height: 844 } } },
    ] : []),
    ...(process.argv.some((a) => /(^|=)calls-slow$/.test(a)) || process.env.E2E_CALLS_SLOW ? [
      { name: 'calls-slow', testMatch: /calls-slow\.spec\.ts/, use: { ...devices['Desktop Chrome'], viewport: { width: 1440, height: 900 } } },
    ] : []),
    ...(callsMeasure ? [
      { name: 'calls-measure', testMatch: /calls-measure\.spec\.ts/, use: { ...devices['Desktop Chrome'], viewport: { width: 1440, height: 900 } } },
    ] : []),
    { name: 'phone-webkit', testMatch: /pdf-textedit\.spec\.ts/, use: { ...devices['iPhone 15'], viewport: { width: 390, height: 844 } } },
    { name: 'iphone-15', testMatch: /(mobile|walkthrough)\.spec\.ts/, use: { ...devices['iPhone 15'] } },
    { name: 'iphone-se', testMatch: /(mobile|walkthrough)\.spec\.ts/, use: { ...devices['iPhone SE (3rd gen)'] } },
    { name: 'iphone-320', testMatch: /(mobile|walkthrough)\.spec\.ts/, use: { ...devices['iPhone SE'] } },
    // Older engines (e2e/old-engine.ts; docs/design.md, "Browsers"): the
    // built-ins newer than Hearth's targets taken away, so the PDF screens
    // draw only through Hearth's fills (web/src/lib/compat), at desktop
    // and phone width and on an iPhone. Every run: the short walk through
    // the reader and the PDF workspace. E2E_OLD_ENGINE=1: also the PDF
    // workspace's, the reader's and the PDF editor's whole specs.
    ...['old-desktop', 'old-phone', 'old-iphone'].map((name) => ({
      name,
      testMatch: oldEngineSpecs,
      use: name === 'old-desktop' ? { ...devices['Desktop Chrome'], viewport: { width: 1440, height: 900 } }
        : name === 'old-phone' ? { ...devices['Pixel 7'], viewport: { width: 390, height: 844 } }
        : { ...devices['iPhone 15'] },
    })),
    // The same on a real Chromium 109 (E2E_OLD_CHROMIUM, the binary
    // scripts/fetch-old-chromium.sh fetches): nothing taken away, the
    // engine itself, at desktop and phone width.
    ...(process.env.E2E_OLD_CHROMIUM ? [
      { name: 'chrome-109', testMatch: oldEngineSpecs, use: { ...devices['Desktop Chrome'], viewport: { width: 1440, height: 900 }, launchOptions: { executablePath: process.env.E2E_OLD_CHROMIUM } } },
      { name: 'chrome-109-phone', testMatch: oldEngineSpecs, use: { ...devices['Pixel 7'], viewport: { width: 390, height: 844 }, launchOptions: { executablePath: process.env.E2E_OLD_CHROMIUM } } },
    ] : []),
    // The audit's other platforms, in the whole audit only (E2E_AUDIT=all,
    // npm run audit:mobile): phones on their side (short windows), a
    // tablet (touch at desktop widths), Android's Chrome, and the desktop
    // engines (Chrome, Safari, Firefox: dvh, backdrop-filter, focus rings).
    ...(process.env.E2E_AUDIT === 'all' ? [
      { name: 'iphone-landscape', testMatch: /mobile\.spec\.ts/, use: { ...devices['iPhone SE (3rd gen) landscape'] } },
      { name: 'pixel', testMatch: /mobile\.spec\.ts/, use: { ...devices['Pixel 7'] } },
      // Chrome's engine at the everyday phone size the other specs use (390x844).
      { name: 'phone-390', testMatch: /mobile\.spec\.ts/, use: { ...devices['Pixel 7'], viewport: { width: 390, height: 844 } } },
      { name: 'pixel-landscape', testMatch: /mobile\.spec\.ts/, use: { ...devices['Pixel 7'], viewport: { width: 844, height: 390 } } },
      { name: 'ipad', testMatch: /mobile\.spec\.ts/, use: { ...devices['iPad Pro 11'] } },
      { name: 'chrome', testMatch: /mobile\.spec\.ts/, use: { ...devices['Desktop Chrome'], viewport: { width: 1440, height: 900 } } },
      { name: 'safari', testMatch: /mobile\.spec\.ts/, use: { ...devices['Desktop Safari'], viewport: { width: 1440, height: 900 } } },
      { name: 'firefox', testMatch: /mobile\.spec\.ts/, use: { ...devices['Desktop Firefox'], viewport: { width: 1440, height: 900 } } },
    ] : []),
    // Any spec on Safari's engine at both widths (E2E_WEBKIT=1, with the
    // specs named on the command line): for changes to the shell, which
    // every screen stands in. Not old-engine.spec: it plays an older
    // engine only in the old-* projects (as desktop and phone leave it).
    ...(process.env.E2E_WEBKIT ? [
      { name: 'desktop-webkit', testIgnore: /(mobile|old-engine|apps-measure)\.spec\.ts/, use: { ...devices['Desktop Safari'], viewport: { width: 1440, height: 900 } } },
      { name: 'iphone-webkit', testIgnore: /(mobile|old-engine|apps-measure)\.spec\.ts/, use: { ...devices['iPhone 15'] } },
    ] : []),
  ],
  webServer: process.env.E2E_BASE_URL ? undefined : {
    command: '../scripts/e2e-server.sh',
    url: `http://localhost:${port}/healthz`,
    reuseExistingServer: false,
    timeout: 180_000,
    // Stop the server as a deploy does (SIGTERM, not Playwright's default
    // SIGKILL), so it signs out of the test mail servers instead of
    // leaving their sessions half-open.
    gracefulShutdown: { signal: 'SIGTERM', timeout: 20_000 },
    stdout: 'pipe',
    env: { E2E_PORT: String(port), E2E_ADMIN_PASSWORD: process.env.E2E_ADMIN_PASSWORD, E2E_EXTERNAL: process.env.E2E_EXTERNAL },
  },
})
