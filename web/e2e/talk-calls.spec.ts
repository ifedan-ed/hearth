// Talk's calls through a real LiveKit (E2E_CALLS=1: scripts/e2e-server.sh
// runs the deploy's own LiveKit binary), with the browsers' fake camera
// and microphone, at desktop and phone size: two people in one video
// call, their sound and pictures reaching each other (decoded frames and
// sound levels, read from the page's own video and audio elements), the
// call encrypted end to end (the lock; and two outsiders admitted to the
// LiveKit room with a token of their own but without the call's key: every
// frame that reaches the one is encrypted, and the other is shown no
// picture of the sender), the ring, Answer, the people in
// the call shown in the chat, mute and camera off seen by the other,
// leaving (which in a direct chat ends it for both), the call's line in
// the chat. A call between Chromium and Firefox. And every way a call
// ends. Screenshots c0-c6, ce0-ce3.
import { createHmac } from 'node:crypto'
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { chromium, devices, expect, firefox, test, type Browser, type Locator, type Page } from '@playwright/test'
import { chromeArgs, firefoxPrefs, framesOf, inApp, openTalk, person, soundLevel, startWith } from './calls'
import { isPhone, makeUser, shot, unique } from './helpers'

test.skip(!process.env.E2E_CALLS_PORT, 'E2E_CALLS=1 runs the calls (a real LiveKit)')

let chrome: Browser
test.beforeAll(async () => {
  chrome = await chromium.launch({ args: chromeArgs })
})
test.afterAll(async () => {
  await chrome?.close()
})

// token signs a LiveKit token with the test server's key pair: an
// outsider let into the call's LiveKit room, as a server that leaked its
// room would let them in. They never get the call's key. Hidden, the
// others in the call are not told of them.
function token(room: string, identity: string, canPublish = false, hidden = false) {
  const b64 = (o: unknown) => Buffer.from(JSON.stringify(o)).toString('base64url')
  const now = Math.floor(Date.now() / 1000)
  const body = `${b64({ alg: 'HS256', typ: 'JWT' })}.${b64({ iss: 'e2e-calls', sub: identity, nbf: now - 10, exp: now + 600, video: { room, roomJoin: true, canSubscribe: true, canPublish, hidden } })}`
  return `${body}.${createHmac('sha256', process.env.E2E_CALLS_SECRET!).update(body).digest('base64url')}`
}

// outside is a page with LiveKit's own client and nothing of Hearth's.
// Served from localhost, so WebCrypto is there; port 9 answers nothing:
// the page comes from the route.
async function outside() {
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
  return { ctx, page }
}

// listener joins the call's LiveKit room with no encryption at all and
// looks at every frame as it arrives, before any decoder. read() gives how
// many were encrypted, and those that were not. LiveKit's worker ends each
// frame it encrypts with the length of its nonce (12) and the key's index.
// The LiveKit server has no key, and fills a track that stops with frames
// of its own, which are not the sender's and are not counted: a black
// picture of 8 by 8, and silence. The listener is hidden: to the two
// in the call it stays a call of two.
async function listener(room: string) {
  const { ctx, page } = await outside()
  await page.evaluate(async ({ url, tok }) => {
    const LK = (window as unknown as { LivekitClient: typeof import('livekit-client') }).LivekitClient
    const heard = { encrypted: { audio: 0, video: 0 }, clear: [] as string[] }
    ;(window as unknown as { heard: unknown }).heard = heard
    const room = new LK.Room({ adaptiveStream: false })
    room.on(LK.RoomEvent.TrackSubscribed, (track) => {
      const kind = track.kind as 'audio' | 'video'
      type Streams = { createEncodedStreams(): { readable: ReadableStream<{ data: ArrayBuffer }>; writable: WritableStream } }
      const io = (track.receiver as unknown as Streams).createEncodedStreams()
      void io.readable.pipeThrough(new TransformStream({
        transform(frame, on) {
          const b = new Uint8Array(frame.data)
          const start = [...b.slice(0, 10)].map((x) => x.toString(16).padStart(2, '0')).join('')
          const blank = kind === 'video' ? b.length < 80 && start.slice(6) === '9d012a08000800' : start === 'f8fffe00000000000000'
          if (b.length > 14 && b[b.length - 2] === 12 && b[b.length - 1] < 16) heard.encrypted[kind]++
          else if (b.length && !blank && heard.clear.length < 20) heard.clear.push(`${kind}, ${b.length} bytes, ${start}`)
          on.enqueue(frame)
        },
      })).pipeTo(io.writable).catch(() => {}) // the track ended
      track.attach()
    })
    await room.connect(url, tok, { rtcConfig: { encodedInsertableStreams: true } as RTCConfiguration })
  }, { url: `ws://127.0.0.1:${process.env.E2E_CALLS_PORT}`, tok: token(room, 'listener', false, true) })
  return {
    read: () => page.evaluate(() => (window as unknown as { heard: { encrypted: { audio: number; video: number }; clear: string[] } }).heard),
    close: () => ctx.close(),
  }
}

// outsider joins the call's LiveKit room with a key of their own (not the
// call's): the media reaches them, and no picture of the sender is shown.
// `pictures` is the size of each one shown. Two that nobody sent are left
// out: the black 2 by 2 Chromium draws itself when a track ends, now and
// then before the page is done, and the server's 8 by 8 (see listener).
async function outsider(room: string) {
  const { ctx, page } = await outside()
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
    const pictures: string[] = []
    let bytes = 0
    const until = Date.now() + 8000
    while (Date.now() < until) {
      for (const p of room.remoteParticipants.values()) {
        const t = p.getTrackPublication(LK.Track.Source.Camera)?.track
        if (t && !v.srcObject) {
          t.attach(v)
          v.requestVideoFrameCallback(function count(_, { width, height }) {
            if (width > 8 || height > 8) pictures.push(`${width}x${height}`)
            v.requestVideoFrameCallback(count)
          })
        }
        const stats = (await t?.getRTCStatsReport())?.values() ?? []
        for (const s of stats) if (s.type === 'inbound-rtp') bytes = Math.max(bytes, s.bytesReceived ?? 0)
      }
      await new Promise((r) => setTimeout(r, 250))
    }
    await room.disconnect()
    return { pictures, bytes, errors }
  }, { url: `ws://127.0.0.1:${process.env.E2E_CALLS_PORT}`, tok: token(room, 'outsider') })
  await ctx.close()
  return got
}

// Delay only the response. The actual calls service has accepted the
// caller, but the tab still shows Connecting and has no media ticket.
for (const decline of [false, true]) test(decline
  ? 'calls: a decline before the join response prevents opening the media devices'
  : 'calls: leaving before the join response cleans up the accepted call', async ({ baseURL }, info) => {
  test.setTimeout(120_000)
  const a = unique(info, 'la')
  const b = unique(info, 'lb')
  const name = `Ben ${b}`
  await makeUser(baseURL!, a)
  await makeUser(baseURL!, b, { displayName: name })
  const use = { ...info.project.use, permissions: ['camera', 'microphone'] }
  const ben = await person(chrome, baseURL!, b, use)
  const ada = await person(chrome, baseURL!, a, use)
  const { page } = ada
  let release!: () => void
  const gate = new Promise<void>((done) => { release = done })
  try {
    await openTalk(ben.page)
    await openTalk(page)
    await startWith(page, b, name)
    let accepted = ''
    await page.route(/\/talk\/rooms\/\d+\/calls$/, async (route) => {
      const response = await route.fetch()
      if (response.ok()) {
        const { call } = await response.json() as { call: { room: number; id: number } }
        accepted = `/talk/rooms/${call.room}/calls/${call.id}/leave`
        await gate
      }
      await route.fulfill({ response })
    }, { times: 1 })
    await page.getByRole('button', { name: 'Video call' }).click()
    const dialog = page.getByRole('dialog', { name: `Call: ${name}` })
    await expect.poll(() => accepted, { timeout: 20_000 }).not.toBe('')
    await expect(dialog.getByRole('status')).toHaveText('Connecting')
    if (decline) {
      await ben.page.getByRole('alertdialog').getByRole('button', { name: 'Decline' }).click()
      // The caller's chat has received the terminal event. Only now let
      // the older server response reach the still-connecting call layer.
      await expect(page.locator('.talk-call-line').last()).toHaveText(/^Video call, no answer/)
      release()
      await expect(dialog).toHaveCount(0)
    } else {
      await shot(page, info, 'call-leave-connecting')
      await dialog.getByRole('button', { name: 'Leave' }).click()
      await expect(dialog).toHaveCount(0)
      const left = page.waitForResponse((response) =>
        response.request().method() === 'POST' && response.url().endsWith(accepted))
      release()
      expect((await left).ok()).toBe(true)
    }
    await expect(ben.page.getByRole('alertdialog')).toHaveCount(0)
    await expect(page.getByRole('status', { name: 'Video call going on' })).toHaveCount(0)
    expect(await page.evaluate(() => 'hearthCall' in globalThis)).toBe(false)
    await expect(dialog).toHaveCount(0)
  } finally {
    release()
    await ada.ctx.close()
    await ben.ctx.close()
  }
})

// A white icon disappears on the bright green and cyan fills in dark
// high contrast. Measure the button in that theme and put it back before
// the next frame so the call carries on in the person's own theme.
async function checkDarkControl(button: Locator) {
  const ratio = await button.evaluate((el) => {
    const root = document.documentElement
    const theme = root.dataset.theme
    const luminance = (rgb: string) => {
      const [r, g, b] = rgb.match(/[\d.]+/g)!.map((n) => {
        const x = Number(n) / 255
        return x <= 0.04045 ? x / 12.92 : ((x + 0.055) / 1.055) ** 2.4
      })
      return 0.2126 * r + 0.7152 * g + 0.0722 * b
    }
    try {
      root.dataset.theme = 'dark-contrast'
      const style = getComputedStyle(el)
      const a = luminance(style.color), b = luminance(style.backgroundColor)
      return (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05)
    } finally {
      if (theme === undefined) delete root.dataset.theme
      else root.dataset.theme = theme
    }
  })
  expect(ratio, 'call control icon contrast').toBeGreaterThanOrEqual(3)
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
  const answer = ring.getByRole('button', { name: 'Answer' })
  await checkDarkControl(answer)
  // The listener is in the room before the answer, so the first frames
  // anybody sends are looked at too.
  const callId = await ada.page.evaluate(async () => {
    const r = await fetch('/api/v1/talk/rooms', { credentials: 'same-origin' })
    const l = await r.json() as { rooms: Array<{ call?: { id: number } }> }
    return l.rooms.find((x) => x.call)?.call?.id ?? 0
  })
  expect(callId).toBeGreaterThan(0)
  const ear = await listener(`hearth-call-${callId}`)
  await answer.click()

  // In the call: each decodes the other's pictures and hears the other.
  const adaCall = ada.page.getByRole('dialog', { name: `Call: ${benName}` })
  const benCall = ben.page.getByRole('dialog', { name: `Call: ${adaName}` })
  await expect(adaCall.getByLabel('Encrypted end to end')).toBeVisible({ timeout: 20_000 })
  await expect(benCall.getByLabel('Encrypted end to end')).toBeVisible({ timeout: 20_000 })
  await expect.poll(async () => (await framesOf(ben.page, String(ada0.id))).frames, { timeout: 20_000 }).toBeGreaterThan(5)
  await expect.poll(async () => (await framesOf(ada.page, String(ben0.id))).frames, { timeout: 20_000 }).toBeGreaterThan(5)
  expect((await framesOf(ben.page, String(ada0.id))).width).toBeGreaterThan(0)
  await expect(benCall.locator(`.call-tile[data-identity="${ada0.id}"] video`)).toHaveCSS('object-fit', 'contain')
  await expect.poll(() => soundLevel(ben.page), { timeout: 15_000 }).toBeGreaterThan(0.01)
  await expect.poll(() => soundLevel(ada.page), { timeout: 15_000 }).toBeGreaterThan(0.01)
  await shot(ada.page, info, 'c1-call')
  await shot(ben.page, info, 'c2-call-answered')

  // Outsiders in the LiveKit room without the call's key: the media comes,
  // nothing of it in the clear, and nobody is shown a picture of the sender.
  const out = await outsider(`hearth-call-${callId}`)
  const heard = await ear.read()
  console.log(`outsider: ${JSON.stringify(out)}, listener: ${JSON.stringify(heard)}`)
  expect(out.bytes).toBeGreaterThan(10_000)
  expect(out.pictures).toEqual([])
  expect(heard.encrypted.video).toBeGreaterThan(50)
  expect(heard.encrypted.audio).toBeGreaterThan(50)
  expect(heard.clear).toEqual([])
  await ear.close()

  // Ada mutes and turns her camera off: Ben sees both on her tile.
  await adaCall.getByRole('button', { name: 'Mute' }).click()
  await adaCall.getByRole('button', { name: 'Turn camera off' }).click()
  const adaTile = ben.page.locator(`.call-tile[data-identity="${ada0.id}"]:not([data-screen])`)
  await expect(adaTile.getByLabel('Muted')).toBeVisible()
  await expect(adaTile.locator('video')).toHaveCount(0)
  await adaCall.getByRole('button', { name: 'Raise hand' }).click()
  await expect(adaTile.getByLabel('Hand raised')).toBeVisible()
  await checkDarkControl(adaCall.getByRole('button', { name: 'Lower hand' }))
  await shot(ben.page, info, 'c3-muted-hand')
  // The call always has a dark stage, even in the light theme. The
  // raised hand and the keyboard focus ring use its light foreground.
  const foreground = await benCall.evaluate((el) => getComputedStyle(el).color)
  await expect(adaTile.getByLabel('Hand raised')).toHaveCSS('color', foreground)
  await benCall.getByRole('button', { name: 'Devices' }).press('Tab')
  const leave = benCall.getByRole('button', { name: 'Leave' })
  await expect(leave).toBeFocused()
  await expect(leave).toHaveCSS('outline-width', '2px')
  await expect(leave).toHaveCSS('outline-color', foreground)

  // Ben makes the call small and goes back to the chat: it says who is
  // in the call, and the call stays in the corner.
  await benCall.getByRole('button', { name: 'Minimise the call' }).click()
  await inApp(ben.page, '/talk')
  await ben.page.getByRole('listitem').filter({ hasText: adaName }).click()
  await expect(ben.page.getByRole('status', { name: 'Video call going on' })).toContainText('You')
  await expect(ben.page.getByRole('region', { name: `Call: ${adaName}` })).toBeVisible()
  // Small, the call is still heard.
  await adaCall.getByRole('button', { name: 'Unmute' }).click()
  await expect.poll(() => soundLevel(ben.page), { timeout: 15_000 }).toBeGreaterThan(0.01)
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
  // said records what a call's status line says until its call goes
  // (Maintainer, 2026-12-13: hung up on, he was told the other could come
  // back): a hang-up must read Call ended, never a wait for the other.
  const said = (page: Page) => page.evaluate(() => new Promise<string[]>((done) => {
    const seen: string[] = []
    const t = setInterval(() => {
      const s = document.querySelector('[aria-label^="Call: "] [role="status"]')?.textContent ?? ''
      if (s && seen[seen.length - 1] !== s) seen.push(s)
      if (!document.querySelector('[aria-label^="Call: "]')) done(seen)
    }, 25)
    setTimeout(() => {
      clearInterval(t)
      done(seen)
    }, 10_000)
  }))

  // The caller hangs up: Ben is told the call ended.
  let ben = await benIn()
  await answered(ben)
  let heard = said(ben.page)
  await leave(ada.page)
  await over(ada.page, length, 5_000)
  expect(await heard).toEqual(['Call ended'])
  await over(ben.page, length, 5_000)
  await shot(ben.page, info, 'ce1-caller-hung-up')

  // The one called hangs up: Ada is told.
  await answered(ben)
  heard = said(ada.page)
  await leave(ben.page)
  await over(ben.page, length, 5_000)
  expect(await heard).toEqual(['Call ended'])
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

  // The one called closes the tab mid-call: the page's last word says it
  // went (not a hang-up: a reload comes back into the call by itself), and
  // the caller's side waits for them a while (GONE_FOR, 15 s) and ends it.
  await answered(ben)
  await ben.page.close({ runBeforeUnload: true })
  await expect(ada.page.locator('[aria-label^="Call: "]').getByRole('status')).toHaveText(`Waiting for ${benName} to reconnect`, { timeout: 8_000 })
  await over(ada.page, length, 25_000)
  await ben.ctx.close()

  // The one called vanishes mid-call without a word (a phone's network
  // gone, the browser killed): the hang-up as the page goes never
  // arrives. LiveKit notices them gone, and the caller's side ends the
  // call when they are not back in fifteen seconds.
  ben = await benIn()
  await answered(ben)
  await ben.ctx.route('**/calls/*/leave*', (r) => r.abort())
  await ben.page.close({ runBeforeUnload: false })
  await over(ada.page, length, 45_000)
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

// A call answered on two of the person's devices goes on on one of them.
// LiveKit lets one connection per person into a room and puts the device
// that was in first out; that device once hung up as it left, which in a
// direct chat ended the call for both, on the device that stayed as well.
// The web offers no Call or Join in a chat whose call the person is in
// already (on any device), so the way two devices join here is the ring,
// answered on both before either is reported in. Which one LiveKit keeps
// is whichever connected last; the test asks only that one stays.
test('calls: answering on a second device moves the call there', async ({ baseURL }, info) => {
  test.setTimeout(180_000)
  const a = unique(info, 'cm')
  const b = unique(info, 'cn')
  const adaName = `Ada ${a}`
  const benName = `Ben ${b}`
  await makeUser(baseURL!, a, { displayName: adaName })
  await makeUser(baseURL!, b, { displayName: benName })
  const use = { ...info.project.use, permissions: ['camera', 'microphone'] }
  const ada = await person(chrome, baseURL!, a, use)
  await openTalk(ada.page)
  await startWith(ada.page, b, benName)
  const benIn = async () => {
    const ben = await person(chrome, baseURL!, b, use)
    await openTalk(ben.page)
    await ben.page.getByRole('listitem').filter({ hasText: adaName }).click()
    await expect(ben.page.getByRole('heading', { name: adaName, level: 1 })).toBeVisible()
    return ben
  }
  const bens = [await benIn(), await benIn()]
  await ada.page.getByRole('button', { name: 'Call', exact: true }).click()
  const rings = bens.map((b) => b.page.getByRole('alertdialog', { name: `Call from ${adaName}` }))
  for (const r of rings) await expect(r).toBeVisible({ timeout: 20_000 })
  // Both answer while still ringing. Hold each join until we can prove
  // the first device connected before the second takes over.
  const joins = bens.map(({ page }) => page.waitForRequest(/\/calls\/\d+\/join$/))
  const gates = bens.map(() => {
    let release!: () => void
    const ready = new Promise<void>((resolve) => { release = resolve })
    return { ready, release }
  })
  for (const [i, b] of bens.entries()) {
    await b.page.route(/\/calls\/\d+\/join$/, async (route) => {
      await gates[i].ready
      await route.continue()
    }, { times: 1 })
  }
  for (const r of rings) await r.getByRole('button', { name: 'Answer' }).click({ timeout: 5_000 })
  await Promise.all(joins)
  gates[0].release()
  const adaCall = ada.page.getByRole('dialog', { name: `Call: ${benName}` })
  await expect(adaCall.getByLabel('Encrypted end to end')).toBeVisible({ timeout: 20_000 })
  await expect(adaCall.locator('.call-tile[data-identity]')).toHaveCount(2, { timeout: 20_000 })
  gates[1].release()

  // One of Ben's devices is put out and closes its call; the other stays
  // in it. The call is not over: Ada is still in it with Ben, well past
  // the time a hang-up would take to end it.
  const benCall = (p: Page) => p.locator('[aria-label^="Call: "]')
  await expect(benCall(bens[0].page)).toHaveCount(0, { timeout: 20_000 })
  const kept = bens[1]
  await expect(kept.page.getByRole('dialog', { name: `Call: ${adaName}` }).getByLabel('Encrypted end to end')).toBeVisible({ timeout: 20_000 })
  await ada.page.waitForTimeout(6_000)
  await expect(adaCall.getByRole('button', { name: 'Leave' })).toBeVisible()
  await expect(adaCall.getByRole('status')).toHaveCount(0)
  await expect(adaCall.locator(`.call-tile[data-identity]`)).toHaveCount(2)
  await expect(kept.page.getByRole('dialog', { name: `Call: ${adaName}` }).getByRole('button', { name: 'Leave' })).toBeVisible()
  await expect(ada.page.locator('.talk-call-strip')).toHaveCount(1)
  for (const b of bens) await expect(benCall(b.page)).toHaveCount(b === kept ? 1 : 0)

  // Hanging up on the device that stayed ends it for both, as ever.
  await benCall(kept.page).getByRole('button', { name: 'Leave' }).click()
  await expect(ada.page.locator('.talk-call-line').last()).toHaveText(/^Call, \d+ s/, { timeout: 8_000 })
  await expect(ada.page.locator('.talk-call-strip')).toHaveCount(0)
  for (const p of [ada, ...bens]) await p.ctx.close()
})

// A call that receives nothing says so within three seconds, and stops
// saying it the moment media comes again. LiveKit says Reconnecting only
// when its own signalling notices, about 13 s into a cut. The cut here
// is the page's view of it: the browser's statistics (what the page
// reads to see media arrive) stand still on Ben's page, as they do when
// his network is cut; the timing itself is stall.test.ts's.
test('calls: a call that receives nothing says Reconnecting until media comes again', async ({ baseURL }, info) => {
  test.setTimeout(120_000)
  const a = unique(info, 'cr')
  const b = unique(info, 'cs')
  const adaName = `Ada ${a}`
  const benName = `Ben ${b}`
  await makeUser(baseURL!, a, { displayName: adaName })
  await makeUser(baseURL!, b, { displayName: benName })
  const use = { ...info.project.use, permissions: ['camera', 'microphone'] }
  const ada = await person(chrome, baseURL!, a, use)
  await openTalk(ada.page)
  await startWith(ada.page, b, benName)
  const ben = await person(chrome, baseURL!, b, use)
  await openTalk(ben.page)
  await ada.page.getByRole('button', { name: 'Call', exact: true }).click()
  await ben.page.getByRole('alertdialog', { name: `Call from ${adaName}` }).getByRole('button', { name: 'Answer' }).click({ timeout: 20_000 })
  const benCall = ben.page.getByRole('dialog', { name: `Call: ${adaName}` })
  await expect(benCall.getByLabel('Encrypted end to end')).toBeVisible({ timeout: 20_000 })
  await expect(ada.page.getByRole('dialog', { name: `Call: ${benName}` }).getByLabel('Encrypted end to end')).toBeVisible({ timeout: 20_000 })
  // An ordinary call says nothing.
  await ben.page.waitForTimeout(4_000)
  await expect(benCall.getByRole('status')).toHaveCount(0)

  await ben.page.evaluate(() => {
    const w = window as unknown as { cut?: boolean }
    for (const C of [RTCRtpReceiver, RTCRtpSender]) {
      const real = C.prototype.getStats
      const last = new WeakMap<object, RTCStatsReport>()
      C.prototype.getStats = async function (this: RTCRtpReceiver | RTCRtpSender) {
        const kept = last.get(this)
        if (w.cut && kept) return kept
        const r = await real.call(this)
        last.set(this, r)
        return r
      }
    }
    w.cut = true
  })
  const cutAt = Date.now()
  await expect(benCall.getByRole('status')).toHaveText('Reconnecting', { timeout: 6_000 })
  const said = Date.now() - cutAt
  console.log(`Reconnecting said ${said} ms into the cut`)
  expect(said).toBeGreaterThanOrEqual(2_000)
  await shot(ben.page, info, 'cr0-reconnecting')
  await ben.page.evaluate(() => {
    ;(window as unknown as { cut?: boolean }).cut = false
  })
  await expect(benCall.getByRole('status')).toHaveCount(0, { timeout: 2_000 })
  await benCall.getByRole('button', { name: 'Leave' }).click()
  await ada.ctx.close()
  await ben.ctx.close()
})

// people joins `n` people to a call's LiveKit room with LiveKit's own
// client, from one page: a large meeting's crowd, whose tiles show.
// speak(i) has person i send a steady tone, which LiveKit hears as
// speaking.
async function people(room: string, n: number) {
  const req = createRequire(import.meta.url)
  const umd = readFileSync(req.resolve('livekit-client').replace(/livekit-client\.esm\.mjs$/, 'livekit-client.umd.js'))
  const ctx = await chrome.newContext({ permissions: ['microphone'] })
  const page = await ctx.newPage()
  await page.route('http://localhost:9/**', (r) => {
    const u = new URL(r.request().url())
    if (u.pathname === '/lk.js') return r.fulfill({ body: umd, contentType: 'text/javascript' })
    return r.fulfill({ body: '<!doctype html><title>crowd</title><script src="/lk.js"></script>', contentType: 'text/html' })
  })
  await page.goto('http://localhost:9/')
  const toks = Array.from({ length: n }, (_, i) => token(room, `crowd-${i}`, true))
  await page.evaluate(async ({ url, toks }) => {
    const LK = (window as unknown as { LivekitClient: typeof import('livekit-client') }).LivekitClient
    const rooms = []
    for (const tok of toks) {
      // No frame encryption: what they send is a tone nobody needs to
      // decode, and an encrypting client here sent nothing at all.
      const r = new LK.Room()
      await r.connect(url, tok, { autoSubscribe: false })
      rooms.push(r)
    }
    ;(window as unknown as { crowd: unknown[] }).crowd = rooms
  }, { url: `ws://127.0.0.1:${process.env.E2E_CALLS_PORT}`, toks })
  return {
    ctx,
    // A steady tone, not the fake microphone's beep: LiveKit counts
    // someone as speaking from a level held over its window, which a
    // short beep a second does not reach.
    speak: (i: number) => page.evaluate(async (i) => {
      const LK = (window as unknown as { LivekitClient: typeof import('livekit-client') }).LivekitClient
      const rooms = (window as unknown as { crowd: import('livekit-client').Room[] }).crowd
      const audio = new AudioContext()
      const tone = audio.createOscillator()
      const out = audio.createMediaStreamDestination()
      tone.connect(out)
      tone.start()
      await audio.resume()
      await rooms[i].localParticipant.publishTrack(out.stream.getAudioTracks()[0], { source: LK.Track.Source.Microphone })
    }, i),
  }
}

// A large meeting's grid goes in pages: a page full (nine tiles on a
// computer, four on a phone), arrows to the next, and whoever speaks is
// brought onto the first page.
test('calls: a large call goes in grid pages, the one speaking on the first', async ({ baseURL }, info) => {
  test.setTimeout(180_000)
  const size = isPhone(info) ? 4 : 9
  const a = unique(info, 'cg')
  const b = unique(info, 'ch')
  const adaName = `Ada ${a}`
  const benName = `Ben ${b}`
  await makeUser(baseURL!, a, { displayName: adaName })
  await makeUser(baseURL!, b, { displayName: benName })
  const use = { ...info.project.use, permissions: ['camera', 'microphone'] }
  const ada = await person(chrome, baseURL!, a, use)
  await openTalk(ada.page)
  await startWith(ada.page, b, benName)
  const ben = await person(chrome, baseURL!, b, use)
  await openTalk(ben.page)
  await ada.page.getByRole('button', { name: 'Call', exact: true }).click()
  await ben.page.getByRole('alertdialog', { name: `Call from ${adaName}` }).getByRole('button', { name: 'Answer' }).click({ timeout: 20_000 })
  const adaCall = ada.page.getByRole('dialog', { name: `Call: ${benName}` })
  await expect(adaCall.getByLabel('Encrypted end to end')).toBeVisible({ timeout: 20_000 })
  const callId = await ada.page.evaluate(async () => {
    const r = await fetch('/api/v1/talk/rooms', { credentials: 'same-origin' })
    const l = await r.json() as { rooms: Array<{ call?: { id: number } }> }
    return l.rooms.find((x) => x.call)?.call?.id ?? 0
  })
  expect(callId).toBeGreaterThan(0)
  // Both muted: only the one made to speak below speaks.
  await adaCall.getByRole('button', { name: 'Mute' }).click()
  await ben.page.getByRole('dialog', { name: `Call: ${adaName}` }).getByRole('button', { name: 'Mute' }).click()

  // Ada, Ben and `size - 1` more: one more than a page.
  const crowd = await people(`hearth-call-${callId}`, size - 1)
  const tiles = adaCall.locator('.call-tile[data-identity]')
  await adaCall.getByRole('button', { name: 'Grid view' }).click()
  await expect(adaCall.getByText(`1 / 2`)).toBeVisible({ timeout: 20_000 })
  await expect(tiles).toHaveCount(size)
  await adaCall.getByRole('button', { name: 'Next page' }).click()
  await expect(adaCall.getByText(`2 / 2`)).toBeVisible()
  await expect(tiles).toHaveCount(1)
  // Whoever LiveKit listed last is on the second page.
  const id = (await tiles.first().getAttribute('data-identity'))!
  const away = adaCall.locator(`.call-tile[data-identity="${id}"]`)
  await adaCall.getByRole('button', { name: 'Previous page' }).click()
  await expect(adaCall.getByText(`1 / 2`)).toBeVisible()
  await expect(away).toHaveCount(0)
  await shot(ada.page, info, 'cg0-grid-page')

  // They speak: on the first page now, in the place of someone who has
  // not spoken, who goes to the second.
  if (id.startsWith('crowd-')) await crowd.speak(Number(id.slice(6)))
  else await ben.page.getByRole('dialog', { name: `Call: ${adaName}` }).getByRole('button', { name: 'Unmute' }).click()
  await expect(away).toHaveCount(1, { timeout: 15_000 })
  await expect(tiles).toHaveCount(size)
  await shot(ada.page, info, 'cg1-speaker-first-page')
  await adaCall.getByRole('button', { name: 'Next page' }).click()
  await expect(tiles).toHaveCount(1)
  await expect(away).toHaveCount(0)

  await adaCall.getByRole('button', { name: 'Leave' }).click()
  for (const c of [crowd.ctx, ada.ctx, ben.ctx]) await c.close()
})

// A group's call ends for everyone at the host's word (Maintainer,
// 2026-12-13): the one who started it has End for everyone, the others
// do not; someone leaving is just gone (no wait for them to come back);
// End for everyone closes the call on every page, which says Call ended,
// and the chat's line shows it over. Screenshot cg0.
test('calls: a group call, the host ends it for everyone', async ({ baseURL }, info) => {
  test.setTimeout(240_000)
  const tag = unique(info, 'cg')
  const names = ['Ada', 'Ben', 'Cleo']
  const logins = names.map((n) => `${n.toLowerCase()}${tag}`)
  await Promise.all(logins.map((l, i) => makeUser(baseURL!, l, { displayName: `${names[i]} ${tag}` })))
  const use = { ...info.project.use, permissions: ['camera', 'microphone'] }
  const people = await Promise.all(logins.map(async (l) => {
    const p = await person(chrome, baseURL!, l, use)
    await openTalk(p.page)
    return p
  }))
  const [ada, ben, cleo] = people.map((p) => p.page)
  const group = `Standup ${tag}`
  await ada.getByRole('button', { name: 'New', exact: true }).first().click()
  await ada.getByRole('menuitem', { name: 'New chat' }).click()
  const dlg = ada.getByRole('dialog', { name: 'New chat' })
  for (const l of logins.slice(1)) {
    await dlg.getByLabel('Find people').fill(l)
    await dlg.getByRole('option').first().getByRole('button').click()
  }
  await dlg.getByLabel('Group name').fill(group)
  await dlg.getByRole('tab', { name: 'Encrypted' }).click()
  await dlg.getByRole('button', { name: 'Start' }).click()
  await expect(ada.getByRole('heading', { name: group, level: 1 })).toBeVisible()
  await ada.getByRole('button', { name: 'Call', exact: true }).click()
  for (const p of [ben, cleo]) {
    const ring = p.getByRole('alertdialog', { name: `Call from ${group}` })
    await expect(ring).toBeVisible({ timeout: 30_000 })
    await ring.getByRole('button', { name: 'Answer' }).click()
  }
  const call = (p: Page) => p.getByRole('dialog', { name: `Call: ${group}` })
  const tiles = (p: Page) => p.locator('.call-tile[data-identity]:not([data-screen])')
  await expect(tiles(ada)).toHaveCount(3, { timeout: 30_000 })
  // Only the host may end it for everyone.
  const endAll = call(ada).getByRole('button', { name: 'End for everyone' })
  await expect(endAll).toBeVisible({ timeout: 15_000 })
  if (isPhone(info)) expect((await endAll.boundingBox())!.height).toBeGreaterThanOrEqual(44)
  await expect(call(ben).getByRole('button', { name: 'End for everyone' })).toHaveCount(0)
  await shot(ada, info, 'cg0-group-host')

  // Ben leaves: the call goes on for the two, who are told nothing about
  // him coming back.
  await call(ben).getByRole('button', { name: 'Leave' }).click()
  await expect(call(ben)).toHaveCount(0, { timeout: 10_000 })
  await expect(tiles(cleo)).toHaveCount(2, { timeout: 15_000 })
  await cleo.waitForTimeout(3000)
  await expect(call(cleo).getByRole('status')).toHaveCount(0)

  // Ada ends it for everyone: Cleo's call says it ended and closes.
  await endAll.click()
  await expect(call(cleo).getByRole('status')).toHaveText('Call ended', { timeout: 10_000 })
  await expect(call(cleo)).toHaveCount(0, { timeout: 10_000 })
  await expect(call(ada)).toHaveCount(0, { timeout: 10_000 })
  for (const p of [ada, cleo]) await expect(p.locator('.talk-call-strip')).toHaveCount(0, { timeout: 10_000 })
  for (const p of people) await p.ctx.close()
})
