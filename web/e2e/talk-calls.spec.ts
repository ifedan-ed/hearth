// Talk's calls through a real LiveKit (E2E_CALLS=1: scripts/e2e-server.sh
// runs the deploy's own LiveKit binary), with the browsers' fake camera
// and microphone, at desktop and phone size: two people in one video
// call, their sound and pictures reaching each other (decoded frames and
// sound levels, read from the page's own video and audio elements), the
// call encrypted end to end (the lock; and an outsider admitted to the
// LiveKit room with a token of their own but without the call's key gets
// the media and cannot decode one frame), the ring, Answer, the people in
// the call shown in the chat, mute and camera off seen by the other,
// leaving (which in a direct chat ends it for both), the call's line in
// the chat. A call between Chromium and Firefox. And every way a call
// ends. Screenshots c0-c6, ce0-ce3.
import { createHmac } from 'node:crypto'
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { chromium, devices, expect, firefox, test, type Browser, type Page } from '@playwright/test'
import { isPhone, makeUser, password, shot, signIn, signedIn, unique } from './helpers'

test.skip(!process.env.E2E_CALLS_PORT, 'E2E_CALLS=1 runs the calls (a real LiveKit)')

// The browsers' stand-in devices: a moving test picture and a beep.
// The outsider's page is answered by a route (no address of its own), which
// Chromium's local network checks would count as public and keep from
// LiveKit on 127.0.0.1: off for these browsers.
const chromeArgs = ['--use-fake-ui-for-media-stream', '--use-fake-device-for-media-stream', '--autoplay-policy=no-user-gesture-required',
  '--disable-features=LocalNetworkAccessChecks,BlockInsecurePrivateNetworkRequests,PrivateNetworkAccessSendPreflights']
// Firefox leaves loopback addresses out of ICE unless told: the test LiveKit
// offers only 127.0.0.1, so without this the Firefox call failed ("ICE
// failed") on a GitHub runner, which has no other address LiveKit names.
const firefoxPrefs = {
  'media.navigator.streams.fake': true, 'media.navigator.permission.disabled': true, 'media.autoplay.default': 0,
  'media.peerconnection.ice.loopback': true,
}

let chrome: Browser
test.beforeAll(async () => {
  chrome = await chromium.launch({ args: chromeArgs })
})
test.afterAll(async () => {
  await chrome?.close()
})

// person is someone signed in, in a context of a browser this spec
// launched (the stand-in devices), at the project's size. The runner
// gives every context the project's options (its user agent too), so a
// Firefox context is given Firefox's own.
async function person(browser: Browser, baseURL: string, login: string, use: Record<string, unknown>) {
  const { defaultBrowserType: _, ...opts } = use as { defaultBrowserType?: string }
  const ctx = await browser.newContext({ ...opts, baseURL })
  const page = await ctx.newPage()
  page.on('pageerror', (e) => console.log(`[${login}] ${e.stack ?? e.message}`))
  page.on('console', (m) => m.type() === 'error' && console.log(`[${login}] ${m.text()}`))
  await signIn(page, login, password)
  await signedIn(page)
  return { ctx, page }
}

// inApp moves within the app as its links do (a page load would end the
// call).
async function inApp(page: Page, path: string) {
  await page.evaluate((p) => {
    history.pushState(null, '', p)
    dispatchEvent(new PopStateEvent('popstate'))
  }, path)
}

async function openTalk(page: Page) {
  await page.goto('/talk')
  await expect(page.getByRole('list', { name: 'Chats' }).or(page.getByText('No chats yet'))).toBeVisible()
}

async function startWith(page: Page, login: string, name: string) {
  await page.getByRole('button', { name: 'New', exact: true }).first().click()
  await page.getByRole('menuitem', { name: 'New chat' }).click()
  const dlg = page.getByRole('dialog', { name: 'New chat' })
  await dlg.getByLabel('Find people').fill(login)
  await dlg.getByRole('option').filter({ hasText: name }).getByRole('button').click()
  await dlg.getByRole('button', { name: 'Start' }).click()
  await expect(page.getByRole('heading', { name, level: 1 })).toBeVisible()
}

// framesOf counts the frames a tile's video draws in a second and gives
// its size: decoded pictures, not just bytes arriving.
async function framesOf(page: Page, identity: string) {
  return page.evaluate(async (id) => {
    const v = document.querySelector<HTMLVideoElement>(`.call-tile[data-identity="${id}"]:not([data-screen]) video`)
    if (!v) return { frames: 0, width: 0 }
    let frames = 0
    const count = () => {
      frames++
      v.requestVideoFrameCallback(count)
    }
    v.requestVideoFrameCallback(count)
    await new Promise((r) => setTimeout(r, 1000))
    return { frames, width: v.videoWidth }
  }, identity)
}

// soundLevel is the loudest moment of the other people's sound over half
// a second (the fake microphone beeps).
async function soundLevel(page: Page) {
  return page.evaluate(async () => {
    const els = [...document.querySelectorAll<HTMLAudioElement>('audio[data-call-audio]')]
    const el = els.find((e) => (e.srcObject as MediaStream | null)?.getAudioTracks().length)
    if (!el) return 0
    const ctx = new AudioContext()
    await ctx.resume()
    const an = ctx.createAnalyser()
    ctx.createMediaStreamSource(el.srcObject as MediaStream).connect(an)
    const buf = new Float32Array(an.fftSize)
    let peak = 0
    for (let i = 0; i < 25; i++) {
      an.getFloatTimeDomainData(buf)
      for (const x of buf) peak = Math.max(peak, Math.abs(x))
      await new Promise((r) => setTimeout(r, 20))
    }
    await ctx.close()
    return peak
  })
}

// token signs a LiveKit token with the test server's key pair: an
// outsider let into the call's LiveKit room, as a server that leaked its
// room would let them in. They never get the call's key.
function token(room: string, identity: string) {
  const b64 = (o: unknown) => Buffer.from(JSON.stringify(o)).toString('base64url')
  const now = Math.floor(Date.now() / 1000)
  const body = `${b64({ alg: 'HS256', typ: 'JWT' })}.${b64({ iss: 'e2e-calls', sub: identity, nbf: now - 10, exp: now + 600, video: { room, roomJoin: true, canSubscribe: true, canPublish: false } })}`
  return `${body}.${createHmac('sha256', process.env.E2E_CALLS_SECRET!).update(body).digest('base64url')}`
}

// outsider joins the call's LiveKit room with LiveKit's own client and a
// key of their own (not the call's): the media reaches them, and no frame
// decodes. Served from a page of its own (localhost, so WebCrypto is
// there; port 9 answers nothing: the page comes from the route), so
// nothing of Hearth's runs.
async function outsider(room: string) {
  const req = createRequire(import.meta.url)
  const umd = readFileSync(req.resolve('livekit-client').replace(/livekit-client\.esm\.mjs$/, 'livekit-client.umd.js'))
  const worker = readFileSync(req.resolve('livekit-client').replace(/livekit-client\.esm\.mjs$/, 'livekit-client.e2ee.worker.js'))
  const ctx = await chrome.newContext()
  const page = await ctx.newPage()
  await page.route('http://localhost:9/**', (r) => {
    const u = new URL(r.request().url())
    if (u.pathname === '/lk.js') return r.fulfill({ body: umd, contentType: 'text/javascript' })
    if (u.pathname === '/e2ee.js') return r.fulfill({ body: worker, contentType: 'text/javascript' })
    return r.fulfill({ body: '<!doctype html><title>outsider</title><script src="/lk.js"></script>', contentType: 'text/html' })
  })
  await page.goto('http://localhost:9/')
  const got = await page.evaluate(async ({ url, tok }) => {
    const LK = (window as unknown as { LivekitClient: typeof import('livekit-client') }).LivekitClient
    const keys = new LK.ExternalE2EEKeyProvider()
    await keys.setKey(crypto.getRandomValues(new Uint8Array(32)).buffer)
    const room = new LK.Room({ encryption: { keyProvider: keys, worker: new Worker('/e2ee.js') } })
    let errors = 0
    room.on(LK.RoomEvent.EncryptionError, () => errors++)
    await room.setE2EEEnabled(true)
    await room.connect(url, tok)
    const v = document.createElement('video')
    v.muted = true
    document.body.append(v)
    let frames = 0
    let bytes = 0
    const until = Date.now() + 8000
    while (Date.now() < until) {
      for (const p of room.remoteParticipants.values()) {
        const t = p.getTrackPublication(LK.Track.Source.Camera)?.track
        if (t && !v.srcObject) {
          t.attach(v)
          v.requestVideoFrameCallback(function count() {
            frames++
            v.requestVideoFrameCallback(count)
          })
        }
        const stats = (await t?.getRTCStatsReport())?.values() ?? []
        for (const s of stats) if (s.type === 'inbound-rtp') bytes = Math.max(bytes, s.bytesReceived ?? 0)
      }
      await new Promise((r) => setTimeout(r, 250))
    }
    await room.disconnect()
    return { frames, bytes, errors, width: v.videoWidth }
  }, { url: `ws://127.0.0.1:${process.env.E2E_CALLS_PORT}`, tok: token(room, 'outsider') })
  await ctx.close()
  return got
}

test('calls: a video call, encrypted end to end, both ways', async ({ baseURL }, info) => {
  test.setTimeout(240_000)
  const a = unique(info, 'ca')
  const b = unique(info, 'cb')
  const adaName = `Ada ${a}`
  const benName = `Ben ${b}`
  const ada0 = await makeUser(baseURL!, a, { displayName: adaName })
  const ben0 = await makeUser(baseURL!, b, { displayName: benName })
  const use = { ...info.project.use, permissions: ['camera', 'microphone'] }
  const ben = await person(chrome, baseURL!, b, use)
  await openTalk(ben.page)
  const ada = await person(chrome, baseURL!, a, use)
  await openTalk(ada.page)
  await startWith(ada.page, b, benName)

  // Ada calls with video; Ben, on another screen of Hearth, hears it ring.
  await ben.page.goto('/files')
  await ada.page.getByRole('button', { name: 'Video call' }).click()
  const ring = ben.page.getByRole('alertdialog', { name: `Video call from ${adaName}` })
  await expect(ring).toBeVisible({ timeout: 20_000 })
  // Over Files the ring stands under Files' own top row (New and the rest).
  await clearOfBars(ben.page, ring, ben.page.locator('.files-head'))
  await shot(ben.page, info, 'c0-ringing')
  await expect(ada.page.getByRole('dialog', { name: `Call: ${benName}` }).getByRole('status')).toHaveText('Calling')
  await ring.getByRole('button', { name: 'Answer' }).click()

  // In the call: each decodes the other's pictures and hears the other.
  const adaCall = ada.page.getByRole('dialog', { name: `Call: ${benName}` })
  const benCall = ben.page.getByRole('dialog', { name: `Call: ${adaName}` })
  await expect(adaCall.getByLabel('Encrypted end to end')).toBeVisible({ timeout: 20_000 })
  await expect(benCall.getByLabel('Encrypted end to end')).toBeVisible({ timeout: 20_000 })
  await expect.poll(async () => (await framesOf(ben.page, String(ada0.id))).frames, { timeout: 20_000 }).toBeGreaterThan(5)
  await expect.poll(async () => (await framesOf(ada.page, String(ben0.id))).frames, { timeout: 20_000 }).toBeGreaterThan(5)
  expect((await framesOf(ben.page, String(ada0.id))).width).toBeGreaterThan(0)
  await expect.poll(() => soundLevel(ben.page), { timeout: 15_000 }).toBeGreaterThan(0.01)
  await expect.poll(() => soundLevel(ada.page), { timeout: 15_000 }).toBeGreaterThan(0.01)
  await shot(ada.page, info, 'c1-call')
  await shot(ben.page, info, 'c2-call-answered')

  // An outsider in the LiveKit room without the call's key: the frames
  // arrive and none decodes.
  const callId = await ada.page.evaluate(async () => {
    const r = await fetch('/api/v1/talk/rooms', { credentials: 'same-origin' })
    const l = await r.json() as { rooms: Array<{ call?: { id: number } }> }
    return l.rooms.find((x) => x.call)?.call?.id ?? 0
  })
  expect(callId).toBeGreaterThan(0)
  const out = await outsider(`hearth-call-${callId}`)
  console.log(`outsider: ${JSON.stringify(out)}`)
  expect(out.bytes).toBeGreaterThan(10_000)
  expect(out.frames).toBe(0)
  expect(out.width).toBe(0)

  // Ada mutes and turns her camera off: Ben sees both on her tile.
  await adaCall.getByRole('button', { name: 'Mute' }).click()
  await adaCall.getByRole('button', { name: 'Turn camera off' }).click()
  const adaTile = ben.page.locator(`.call-tile[data-identity="${ada0.id}"]:not([data-screen])`)
  await expect(adaTile.getByLabel('Muted')).toBeVisible()
  await expect(adaTile.locator('video')).toHaveCount(0)
  await adaCall.getByRole('button', { name: 'Raise hand' }).click()
  await expect(adaTile.getByLabel('Hand raised')).toBeVisible()
  await shot(ben.page, info, 'c3-muted-hand')

  // Ben makes the call small and goes back to the chat: it says who is
  // in the call, and the call stays in the corner.
  await benCall.getByRole('button', { name: 'Minimise the call' }).click()
  await inApp(ben.page, '/talk')
  await ben.page.getByRole('listitem').filter({ hasText: adaName }).click()
  await expect(ben.page.getByRole('status', { name: 'Video call going on' })).toContainText('You')
  await expect(ben.page.getByRole('region', { name: `Call: ${adaName}` })).toBeVisible()
  await shot(ben.page, info, 'c4-small-call')

  // Ada leaves: in a direct chat that ends the call for Ben too, and the
  // call's line says it was answered and how long it lasted, on both sides.
  await adaCall.getByRole('button', { name: 'Leave' }).click()
  await expect(ben.page.getByRole('region', { name: `Call: ${adaName}` })).toHaveCount(0, { timeout: 5_000 })
  await expect(ada.page.getByRole('note').filter({ hasText: /^Video call, \d+ (s|min)/ })).toBeVisible({ timeout: 5_000 })
  await expect(ben.page.getByRole('note').filter({ hasText: /^Video call, \d+ (s|min)/ })).toBeVisible({ timeout: 5_000 })
  await shot(ada.page, info, 'c5-call-line')
  await ada.ctx.close()
  await ben.ctx.close()
})

test('calls: Chromium and Firefox in one call', async ({ baseURL }, info) => {
  test.skip(isPhone(info), 'Firefox has no phone size here')
  test.skip(!!process.env.GITHUB_ACTIONS, 'Firefox never reaches the test LiveKit on a GitHub runner (docs/todo.md, Tests on GitHub)')
  test.setTimeout(180_000)
  const a = unique(info, 'cf')
  const b = unique(info, 'cg')
  const adaName = `Ada ${a}`
  const benName = `Ben ${b}`
  const ada0 = await makeUser(baseURL!, a, { displayName: adaName })
  const ben0 = await makeUser(baseURL!, b, { displayName: benName })
  const fx = await firefox.launch({ firefoxUserPrefs: firefoxPrefs })
  try {
    const ben = await person(fx, baseURL!, b, { ...devices['Desktop Firefox'], viewport: { width: 1440, height: 900 } })
    await openTalk(ben.page)
    const ada = await person(chrome, baseURL!, a, { ...info.project.use, permissions: ['camera', 'microphone'] })
    await openTalk(ada.page)
    await startWith(ada.page, b, benName)
    await ada.page.getByRole('button', { name: 'Video call' }).click()
    const ring = ben.page.getByRole('alertdialog', { name: `Video call from ${adaName}` })
    await expect(ring).toBeVisible({ timeout: 20_000 })
    await ring.getByRole('button', { name: 'Answer' }).click()
    const benCall = ben.page.getByRole('dialog', { name: `Call: ${adaName}` })
    await expect(benCall.getByLabel('Encrypted end to end')).toBeVisible({ timeout: 20_000 })
    // Firefox decodes Chromium's pictures, Chromium hears Firefox (Firefox
    // gives a page's audio analysis of a remote track silence, so its
    // hearing is not measured here).
    await expect.poll(async () => (await framesOf(ben.page, String(ada0.id))).frames, { timeout: 20_000 }).toBeGreaterThan(3)
    await expect.poll(() => soundLevel(ada.page), { timeout: 20_000 }).toBeGreaterThan(0.01)
    // And Chromium decodes Firefox's.
    await expect.poll(async () => (await framesOf(ada.page, String(ben0.id))).frames, { timeout: 20_000 }).toBeGreaterThan(3)
    await shot(ben.page, info, 'c6-firefox')
    // Ben leaves: Ada's side of the direct call ends with it.
    await benCall.getByRole('button', { name: 'Leave' }).click()
    await expect(ada.page.getByRole('dialog', { name: `Call: ${benName}` })).toHaveCount(0, { timeout: 5_000 })
  } finally {
    await fx.close()
  }
})

// over waits until a page shows the call as over: no strip of a call
// going on (so no Join), no call layer, and the call's line saying how
// it ended. within: how long that may take, from the ending; a hang-up
// shows at once, never at LiveKit's room timeout (twenty seconds).
async function over(page: Page, line: RegExp, within: number) {
  await expect(page.locator('.talk-call-strip'), 'the strip of a call going on').toHaveCount(0, { timeout: within })
  await expect(page.getByRole('button', { name: 'Join' })).toHaveCount(0)
  await expect(page.locator('[aria-label^="Call: "]'), 'the call layer').toHaveCount(0, { timeout: within })
  await expect(page.locator('.talk-call-line').last()).toHaveText(line, { timeout: within })
}

// clearOfRing checks that the ring stands over nothing pressable at the
// page's top: the frame's header and the bars a screen marks with
// data-ring-above (Talk's chat header with Call, Find, the star and the
// details; its call strip). Go-live check, 2026-12-04: on a computer the
// ring covered the strip's Join, then the chat header's buttons. The strip
// also gives way while it rings: no Join, Answer being the way in.
async function clearOfRing(page: Page, ring: ReturnType<Page['getByRole']>) {
  const strip = page.locator('.talk-call-strip')
  await expect(strip).toBeVisible({ timeout: 10_000 })
  await expect(strip.getByRole('button', { name: 'Join' })).toHaveCount(0)
  await clearOfBars(page, ring, strip)
}

// clearOfBars waits for the ring to settle under a screen's lowest top bar
// (the ring's place follows the page once a frame, Layer.tsx), then checks
// that no button in view in the page's top bars (the frame's header, the
// marked bars, the screen's own row) lies under it.
async function clearOfBars(page: Page, ring: ReturnType<Page['getByRole']>, lowest: ReturnType<Page['locator']>) {
  await expect(lowest).toBeVisible({ timeout: 10_000 })
  const bar = (await lowest.boundingBox())!
  await expect.poll(async () => (await ring.boundingBox())!.y, { timeout: 5_000 }).toBeGreaterThanOrEqual(bar.y + bar.height)
  const r = (await ring.boundingBox())!
  // The visible ones: on a phone the chat header keeps Back and the
  // details only (Find and the star are in its menu there).
  const controls = []
  for (const b of await page.locator('header.topbar, [data-ring-above], .files-head').getByRole('button').all()) if (await b.isVisible()) controls.push(b)
  expect(controls.length, 'the top bars\' buttons to check').toBeGreaterThanOrEqual(2)
  for (const b of controls) {
    const x = await b.boundingBox()
    if (!x) continue
    const apart = x.x + x.width <= r.x || r.x + r.width <= x.x || x.y + x.height <= r.y || r.y + r.height <= x.y
    expect(apart, `${await b.getAttribute('aria-label') ?? await b.textContent()} under the ring`).toBe(true)
  }
}

// Maintainer, 2026-12-03: "ended a call, still showing join etc". Each way a
// call ends, in a direct chat: the caller hangs up, the one called hangs
// up, a decline, the caller giving up before an answer, the one called
// closing the tab, and vanishing without a word. Both sides show the call
// over within seconds, and so does a reload (the server's state).
test('calls: every way a call ends shows it ended on both sides', async ({ baseURL }, info) => {
  test.setTimeout(420_000)
  const a = unique(info, 'ce')
  const b = unique(info, 'cd')
  const adaName = `Ada ${a}`
  const benName = `Ben ${b}`
  await makeUser(baseURL!, a, { displayName: adaName })
  await makeUser(baseURL!, b, { displayName: benName })
  const use = { ...info.project.use, permissions: ['camera', 'microphone'] }
  const ada = await person(chrome, baseURL!, a, use)
  await openTalk(ada.page)
  await startWith(ada.page, b, benName)
  // Ben in the chat, in a context of his own each round (one round closes
  // his tab, another takes his network).
  const benIn = async () => {
    const ben = await person(chrome, baseURL!, b, use)
    await openTalk(ben.page)
    await ben.page.getByRole('listitem').filter({ hasText: adaName }).click()
    await expect(ben.page.getByRole('heading', { name: adaName, level: 1 })).toBeVisible()
    return ben
  }
  const ring = async (ben: Awaited<ReturnType<typeof benIn>>) => {
    await ada.page.getByRole('button', { name: 'Call', exact: true }).click()
    const r = ben.page.getByRole('alertdialog', { name: `Call from ${adaName}` })
    await expect(r).toBeVisible({ timeout: 20_000 })
    await clearOfRing(ben.page, r)
    return r
  }
  const answered = async (ben: Awaited<ReturnType<typeof benIn>>) => {
    await (await ring(ben)).getByRole('button', { name: 'Answer' }).click()
    await expect(ada.page.getByRole('dialog', { name: `Call: ${benName}` }).getByLabel('Encrypted end to end')).toBeVisible({ timeout: 20_000 })
    await expect(ben.page.getByRole('dialog', { name: `Call: ${adaName}` }).getByLabel('Encrypted end to end')).toBeVisible({ timeout: 20_000 })
    await ada.page.waitForTimeout(1500)
  }
  const leave = (page: Page) => page.locator('[aria-label^="Call: "]').getByRole('button', { name: 'Leave' }).click()
  const length = /^Call, \d+ s/

  // The caller hangs up.
  let ben = await benIn()
  await answered(ben)
  await leave(ada.page)
  await over(ada.page, length, 5_000)
  await over(ben.page, length, 5_000)
  await shot(ben.page, info, 'ce1-caller-hung-up')

  // The one called hangs up.
  await answered(ben)
  await leave(ben.page)
  await over(ben.page, length, 5_000)
  await over(ada.page, length, 5_000)

  // Declined: over for both, the caller told so. The ring over the chat
  // first, as it shows (ce0).
  const declining = await ring(ben)
  await shot(ben.page, info, 'ce0-ringing-in-chat')
  await declining.getByRole('button', { name: 'Decline' }).click()
  await over(ben.page, /^Missed call/, 5_000)
  await over(ada.page, /^Call, no answer/, 5_000)

  // The caller gives up before an answer: the ring stops, the line says
  // missed.
  const r = await ring(ben)
  await leave(ada.page)
  await expect(r).toHaveCount(0, { timeout: 5_000 })
  await over(ada.page, /^Call, no answer/, 5_000)
  await over(ben.page, /^Missed call/, 5_000)
  await shot(ben.page, info, 'ce2-missed')

  // The one called closes the tab mid-call: the page's last word hangs up.
  await answered(ben)
  await ben.page.close({ runBeforeUnload: true })
  await over(ada.page, length, 8_000)
  await ben.ctx.close()

  // The one called vanishes mid-call without a word (a phone's network
  // gone, the browser killed): the hang-up as the page goes never
  // arrives. LiveKit notices them gone, and the caller's side ends the
  // call when they are not back in ten seconds.
  ben = await benIn()
  await answered(ben)
  await ben.ctx.route('**/calls/*/leave', (r) => r.abort())
  await ben.page.close({ runBeforeUnload: false })
  await over(ada.page, length, 30_000)
  await ben.ctx.close()
  ben = await benIn()

  // The server agrees: after a reload neither shows a call going on.
  for (const p of [ada.page, ben.page]) {
    await p.reload()
    await expect(p.locator('.talk-call-line').last()).toHaveText(length, { timeout: 15_000 })
    await expect(p.locator('.talk-call-strip')).toHaveCount(0)
  }
  await shot(ada.page, info, 'ce3-after-reload')
  await ada.ctx.close()
  await ben.ctx.close()
})
