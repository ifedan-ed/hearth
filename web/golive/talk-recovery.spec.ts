// Opt-in live Talk check, with two ordinary disposable accounts. Exercise
// Hearth, its signalling and its media service as deployed. The browser
// supplies the mic and cameras. Only a generated canvas can be shared.
import { devices, expect, test as base, type Page } from '@playwright/test'
import { soundLevel } from '../e2e/calls'
import { watchPolicy } from '../e2e/helpers'
import { account, liveOrigin, privateStep } from './account'

type Account = Awaited<ReturnType<typeof account>>
type Call = { id: number; room: number; startedBy: number; startSeq: number; video: boolean; people: number[] }
type Pair = {
  caller: Page; receiver: Page; a: Account; b: Account; room: number
  before: number; started: boolean; call?: number; errors: () => number
}

const positive = (n: number) => Number.isSafeInteger(n) && n > 0
const rooms = '/talk/rooms'
const dialog = (page: Page) => page.getByRole('dialog', { name: /^Call: / })
const button = (page: Page, name: string) => dialog(page).getByRole('button', { name, exact: true })

// Verify the exact two accounts before calling or ending anything. Do
// not pick from search results, which might include a similar name.
async function current(pair: Pair): Promise<Call | undefined> {
  const view = await pair.a.call('GET', rooms)
  const chat = view.rooms.find((r: { id: number }) => r.id === pair.room)
  if (!view.calls || chat?.kind !== 'direct' || chat.standard !== false ||
      chat.members !== 2 || chat.peer?.user !== pair.b.id || !Number.isSafeInteger(chat.lastSeq)) {
    throw new Error('Expected an encrypted direct chat with the temporary receiver')
  }
  if (!pair.started) {
    if (chat.call) throw new Error('This chat already has a call')
    pair.before = chat.lastSeq
    return
  }
  const c: Call | undefined = chat.call
  if (c && (!positive(c.id) || c.room !== pair.room || c.startedBy !== pair.a.id ||
      !c.video || !positive(c.startSeq) || c.startSeq <= pair.before || (pair.call && pair.call !== c.id))) {
    throw new Error('Unexpected call in the temporary chat')
  }
  return c
}

// Teardown gets its own time even after a timeout. The original Start
// request may have committed even if the browser did not see its reply.
const test = base.extend<{ pair: Pair }>({
  pair: [async ({ browser, page, baseURL }, use) => {
    const origin = liveOrigin(baseURL)
    // The receiver may be a phone. Keep its touch and user agent settings
    // out of the sharer's browser, which needs the desktop controls.
    const sender = await browser.newContext({
      baseURL: origin, locale: 'en-US', viewport: { width: 1440, height: 900 },
      userAgent: devices['Desktop Chrome'].userAgent, isMobile: false, hasTouch: false, deviceScaleFactor: 1,
    })
    try {
      const caller = await sender.newPage()
      const policies = [watchPolicy(caller), watchPolicy(page)]
      let failures = 0
      for (const tab of [caller, page]) tab.on('pageerror', () => { failures++ })
      const [a, b] = await Promise.all([
        account(caller, origin, process.env.GOLIVE_A!),
        account(page, origin, process.env.GOLIVE_B!),
      ])
      if (a.id === b.id) throw new Error('Use two different temporary accounts')
      const { id } = await a.call('POST', rooms, { kind: 'direct', standard: false, members: [b.id] })
      if (!positive(id)) throw new Error('Missing temporary chat')
      const pair: Pair = {
        caller, receiver: page, a, b, room: id, before: 0, started: false,
        errors: () => failures + policies.flat().length,
      }
      await current(pair)
      try {
        await use(pair)
      } finally {
        if (pair.started) {
          const left = await current(pair)
          if (left) {
            await a.call('POST', rooms + '/' + id + '/calls/' + left.id + '/end')
            await expect.poll(async () => !(await current(pair))).toBe(true)
          }
        }
      }
    } finally {
      await sender.close()
    }
  }, { timeout: 100_000 }],
})

test.skip(({ browserName }) => browserName !== 'chromium' || process.env.GOLIVE_TALK !== '1',
  'requires GOLIVE_TALK=1 and Chromium with its synthetic media devices')
test.use({ actionTimeout: 15_000, navigationTimeout: 35_000, trace: 'off', screenshot: 'off', video: 'off', locale: 'en-US' })

// Only this caller's page can trigger a break, and only its single
// LiveKit signal socket. Keep URLs, tickets and frame data in the page.
// No proxy, server control command or change to the host's network.
type Probe = {
  cut: () => void; restored: () => boolean
  blue: (on: boolean) => void; stopped: () => boolean
}
const installProbe = (page: Page) => page.evaluate(() => {
  let signal: WebSocket | undefined
  let dropped: WebSocket | undefined
  window.WebSocket = new Proxy(window.WebSocket, {
    construct(target, args, ctor) {
      const socket = Reflect.construct(target, args, ctor) as WebSocket
      if (/\/rtc(?:\/v\d+)?\/?$/.test(new URL(socket.url).pathname)) {
        socket.addEventListener('open', () => { signal = socket })
      }
      return socket
    },
  })
  let blue = false
  let display: MediaStreamTrack | undefined
  const picker = async () => {
    if (display) throw new Error('Screen capture was requested twice')
    const canvas = document.createElement('canvas')
    canvas.width = 640
    canvas.height = 360
    const g = canvas.getContext('2d')!
    let x = 0
    const paint = () => {
      g.fillStyle = blue ? '#1424e8' : '#e82b14'
      g.fillRect(0, 0, 640, 360)
      g.fillStyle = 'white'
      g.fillRect((x += 12) % 640, 0, 20, 90)
    }
    paint()
    const stream = canvas.captureStream(12)
    display = stream.getVideoTracks()[0]
    const timer = setInterval(() => display?.readyState === 'ended' ? clearInterval(timer) : paint(), 75)
    return stream
  }
  Object.defineProperty(navigator.mediaDevices, 'getDisplayMedia', { value: picker })
  const probe: Probe = {
    cut() {
      if (signal?.readyState !== WebSocket.OPEN) throw new Error('No open signal socket')
      dropped = signal
      dropped.close(4000, 'test interruption')
    },
    restored: () => dropped?.readyState === WebSocket.CLOSED && signal !== dropped && signal?.readyState === WebSocket.OPEN,
    blue: on => { blue = on },
    stopped: () => display?.readyState === 'ended',
  }
  Object.defineProperty(window, 'talkProbe', { value: probe })
})

// A tile left on screen can be frozen. Demand new frames presented in
// this interval and microphone sound from the peer's own playing stream.
async function media(page: Page, peer: number) {
  const [pictures, peak] = await Promise.all([
    page.evaluate(async id => {
      const room = Reflect.get(window, 'hearthCall') as import('livekit-client').Room | undefined
      const v = document.querySelector<HTMLVideoElement>(`.call-tile[data-identity="${id}"]:not([data-screen]) video`)
      const a = document.querySelector<HTMLAudioElement>('audio[data-call-audio="microphone"]')
      if (!v || !a || v.paused || !v.videoWidth || a.paused || a.muted || !a.volume ||
          room?.state !== 'connected' || room.remoteParticipants.size !== 1 || !room.remoteParticipants.has(String(id))) return 0
      let frames = 0
      let handle = 0
      const count = () => {
        frames++
        handle = v.requestVideoFrameCallback(count)
      }
      handle = v.requestVideoFrameCallback(count)
      await new Promise(resolve => setTimeout(resolve, 1000))
      v.cancelVideoFrameCallback(handle)
      return v.isConnected && a.isConnected ? frames : 0
    }, peer),
    soundLevel(page),
  ])
  return { pictures, sound: peak > 0.01 }
}

// Check both directions together, including after a reconnect, and require
// both webhook identities on the original Hearth call.
async function flowing(run: Pair, stage: string, start: number) {
  let evidence: Awaited<ReturnType<typeof media>>[] = []
  await expect.poll(async () => {
    evidence = await Promise.all([media(run.caller, run.b.id), media(run.receiver, run.a.id)])
    return evidence.every(m => m.pictures > 3 && m.sound)
  }, { timeout: 35_000 }).toBe(true)
  for (const p of [run.caller, run.receiver]) {
    await expect(dialog(p).getByLabel('Encrypted end to end')).toBeVisible()
    await expect(dialog(p).locator('.call-status').filter({ hasText: /Connecting|Reconnecting|Waiting for|Call ended/ })).toHaveCount(0)
  }
  await expect.poll(async () => {
    const active = await current(run)
    return active?.id === run.call && active?.people.length === 2 &&
      active.people.includes(run.a.id) && active.people.includes(run.b.id)
  }).toBe(true)
  console.log('Talk check ' + JSON.stringify({ stage, milliseconds: Date.now() - start, receiving: evidence }))
}

// A new centre colour sent after each recovery must reach the picked
// screen's remote video. The canvas and camera have separate tracks.
async function shared({ caller, receiver, a }: Pair, blue: boolean) {
  await expect(button(caller, 'Stop sharing')).toBeVisible()
  await caller.evaluate(on => (Reflect.get(window, 'talkProbe') as Probe).blue(on), blue)
  const video = dialog(receiver).locator(`.call-tile[data-identity="${a.id}"][data-screen] video`)
  await expect(video).toBeVisible()
  await expect.poll(() => video.evaluate((v: HTMLVideoElement, blue) => {
    if (v.paused || v.readyState < 2) return false
    const g = document.createElement('canvas').getContext('2d')!
    g.drawImage(v, v.videoWidth >> 1, v.videoHeight >> 1, 1, 1, 0, 0, 1, 1)
    const [r, , b] = g.getImageData(0, 0, 1, 1).data
    return blue ? b - r > 100 : r - b > 100
  }, blue)).toBe(true)
}

test('Talk keeps a two-person video call and shared screen through a signal break and reload', async ({ pair }) => {
  const { caller, receiver, room } = pair
  await privateStep('Open the same encrypted direct chat on two devices', async () => {
    await Promise.all([caller, receiver].map(async p => {
      await p.goto('/talk/r/' + room)
      await p.waitForFunction(() => performance.getEntriesByName('talk-ready').length > 0)
      await expect(p.locator('.talk-room').getByRole('textbox', { name: 'Message' }).first()).toBeVisible()
    }))
    await installProbe(caller)
  })
  await privateStep('Start and answer an encrypted video call', async () => {
    pair.started = true
    await caller.getByRole('button', { name: 'Video call', exact: true }).click()
    const ring = receiver.getByRole('alertdialog', { name: /^Video call from / })
    await expect(ring).toBeVisible()
    const started = await current(pair)
    if (!started) throw new Error('Call not attached to the temporary chat')
    pair.call = started.id
    const start = Date.now()
    await ring.getByRole('button', { name: 'Answer', exact: true }).click()
    await flowing(pair, 'answered', start)
  })
  await privateStep('See the generated display on the receiver', async () => {
    await button(caller, 'Share screen').click()
    await shared(pair, false)
  })
  await privateStep('Restore the caller’s signalling and keep sharing', async () => {
    const start = Date.now()
    await caller.evaluate(() => (Reflect.get(window, 'talkProbe') as Probe).cut())
    await expect.poll(() => caller.evaluate(() => (Reflect.get(window, 'talkProbe') as Probe).restored()),
      { timeout: 30_000 }).toBe(true)
    await shared(pair, true)
    await flowing(pair, 'signal restored', start)
  })
  await privateStep('Rejoin on reload with the same call and shared screen', async () => {
    const start = Date.now()
    const path = '/api/v1' + rooms + '/' + room + '/calls/' + pair.call + '/join'
    await Promise.all([
      receiver.waitForResponse(r => r.request().method() === 'POST' && new URL(r.url()).pathname === path && r.ok()),
      receiver.reload({ waitUntil: 'domcontentloaded' }),
    ])
    await shared(pair, false)
    await flowing(pair, 'receiver rejoined', start)
  })
  await privateStep('Stop the display track and continue the camera call', async () => {
    const start = Date.now()
    await button(caller, 'Stop sharing').click()
    await expect(button(caller, 'Share screen')).toBeVisible()
    await expect.poll(() => caller.evaluate(() => (Reflect.get(window, 'talkProbe') as Probe).stopped())).toBe(true)
    await expect(dialog(receiver).locator('.call-tile[data-screen]')).toHaveCount(0)
    await flowing(pair, 'screen stopped', start)
  })
  await privateStep('End promptly for both people with no stale call after reload', async () => {
    const start = Date.now()
    await button(caller, 'Leave').click()
    await expect(dialog(receiver).locator('.call-status')).toHaveText('Call ended', { timeout: 10_000 })
    await Promise.all([caller, receiver].map(p => expect(dialog(p)).toHaveCount(0, { timeout: 10_000 })))
    await expect.poll(async () => !(await current(pair))).toBe(true)
    console.log('Talk check ' + JSON.stringify({ stage: 'ended', milliseconds: Date.now() - start }))
    await receiver.reload({ waitUntil: 'domcontentloaded' })
    await receiver.waitForFunction(() => performance.getEntriesByName('talk-ready').length > 0)
    await expect(dialog(receiver)).toHaveCount(0)
    await expect(receiver.getByRole('alertdialog', { name: /^Video call from / })).toHaveCount(0)
    expect(await receiver.evaluate(() => sessionStorage.getItem('hearth.call') === null)).toBe(true)
    expect(pair.errors()).toBe(0)
  })
})
