// How fast a call answers each press, measured (docs/performance.md, "Talk:
// calls, press by press"). On a test machine, never the live server:
//   E2E_CALLS=1 NO_MAIL_SERVER=1 the test runner playwright <worktree> calls-speed.spec.ts --project calls-speed
// (--project calls-speed-phone: a phone's size, the processor slowed four
// times.)
//
// Two people in a direct chat call each other with pictures, over and over;
// the first call of each round is one with nothing of calls fetched yet.
// The times are taken inside the pages, not by the test's own waiting: the
// press is the click event's, first sound is the first loud sample out of
// the element playing the other person, first picture the first frame of
// theirs given to the screen. Both pages run on one machine, so their
// clocks are the same.
//
//   near  nothing in the way
//   far   100 ms there and back on each request and on LiveKit's
//         signalling (relay, below). The sound and pictures themselves, and
//         the handshakes of their connection, are not delayed: a real line
//         adds a few round trips to those.
//
// It prints SPEED lines (medians, and the least and most) and holds
// nothing to a budget.
import { mkdtempSync, writeFileSync } from 'node:fs'
import { connect, createServer, type Server, type Socket } from 'node:net'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { chromium, expect, test, type Browser, type Page } from '@playwright/test'
import { chromeArgs, openTalk, person, startWith } from './calls'
import { isPhone, makeUser, unique } from './helpers'

test.skip(!process.env.E2E_CALLS_RELAY_PORT, 'E2E_CALLS=1 and --project calls-speed run it')

const CALLS = 8
const FAR = 100

// voice is what the stand-in microphone says: a tone that changes ten
// times a second, never silent, so first sound waits for no beep and the
// noise suppression does not take it for a hum.
function voice(): string {
  const rate = 48_000, n = rate * 10
  const b = Buffer.alloc(44 + n * 2)
  b.write('RIFF', 0); b.writeUInt32LE(36 + n * 2, 4); b.write('WAVEfmt ', 8); b.writeUInt32LE(16, 16)
  b.writeUInt16LE(1, 20); b.writeUInt16LE(1, 22); b.writeUInt32LE(rate, 24); b.writeUInt32LE(rate * 2, 28)
  b.writeUInt16LE(2, 32); b.writeUInt16LE(16, 34); b.write('data', 36); b.writeUInt32LE(n * 2, 40)
  let at = 0
  for (let i = 0; i < n; i++) {
    const step = Math.floor(i / (rate / 10))
    at += (2 * Math.PI * (300 + ((step * 7) % 11) * 90)) / rate
    b.writeInt16LE(Math.round(12_000 * Math.sin(at)), 44 + i * 2)
  }
  const file = join(mkdtempSync(join(process.env.TMPDIR ?? tmpdir(), 'voice-')), 'voice.wav')
  writeFileSync(file, b)
  return file
}

// relay carries LiveKit's signalling, each piece held back by half of
// delay in each direction; a new connection waits for a whole one, as
// TCP's own greeting would.
let delay = 0
function relay(): Server {
  const pipe = (from: Socket, to: Socket) => {
    from.on('data', (d) => setTimeout(() => to.writable && to.write(d), delay / 2))
    from.on('close', () => setTimeout(() => to.destroy(), delay / 2))
    from.on('error', () => {})
  }
  const s = createServer((c) => {
    c.pause()
    setTimeout(() => {
      const up = connect(Number(process.env.E2E_CALLS_PORT), '127.0.0.1')
      c.setNoDelay(true)
      up.setNoDelay(true)
      pipe(c, up)
      pipe(up, c)
      c.resume()
    }, delay)
  })
  s.listen(Number(process.env.E2E_CALLS_RELAY_PORT), '127.0.0.1')
  return s
}

// The probe runs in each page from its start. marks are the moments seen
// since the last clear, by name, the first time each, on the wall clock.
type Probe = { marks: Record<string, number>; clear(): void; loud: number; when(what: string, arg?: string): Promise<number> }
function probe() {
  const now = () => performance.timeOrigin + performance.now()
  // The track last seen in each element: the large tile keeps its element
  // when a shared screen takes the place of a camera.
  const seen = new WeakMap<object, string>()
  let ears: { el: HTMLAudioElement; an: AnalyserNode; buf: Float32Array<ArrayBuffer> }[] = []
  let ctx: AudioContext | undefined
  const p: Probe = {
    marks: {}, loud: 0,
    clear() { p.marks = {}; ears = []; p.loud = 0 },
    // when waits for one thing to be so on the page.
    when(what, arg = '') {
      const is: Record<string, () => boolean> = {
        button: () => !!document.querySelector(`.call-full button[aria-label="${arg}"]:not(:disabled)`),
        muted: () => !!document.querySelector('.call-tile:not([data-identity="' + arg + '"]) .call-tile-name [aria-label="Muted"]'),
        heard: () => now() - p.loud < 40,
        silent: () => p.loud > 0 && now() - p.loud > 200,
        picture: () => !!document.querySelector(`.call-tile[data-identity="${arg}"]:not([data-screen]) video`),
        noPicture: () => !document.querySelector(`.call-tile[data-identity="${arg}"]:not([data-screen]) video`),
        shown: () => !!document.querySelector(arg),
        gone: () => !document.querySelector(arg),
      }
      return new Promise((done, no) => {
        const from = now()
        const t = setInterval(() => {
          if (is[what]()) { clearInterval(t); done(what === 'silent' ? p.loud : now()) }
          else if (now() - from > 20_000) { clearInterval(t); no(new Error(`never: ${what} ${arg}`)) }
        }, 4)
      })
    },
  }
  ;(window as unknown as { probe: Probe }).probe = p
  const mark = (name: string, at = now()) => { p.marks[name] ??= at }
  addEventListener('click', (e) => {
    const b = (e.target as Element).closest?.('button')
    if (b) mark('press ' + (b.getAttribute('aria-label') ?? b.textContent), performance.timeOrigin + e.timeStamp)
  }, true)
  const md = navigator.mediaDevices
  if (md) {
    const open = md.getUserMedia.bind(md)
    md.getUserMedia = async (c) => {
      const kind = [c?.audio && 'mic', c?.video && 'camera'].filter(Boolean).join('+')
      mark(`${kind} asked`)
      const s = await open(c)
      // Chromium's stand-ins open in a few ms. A real microphone and camera
      // do not: the round "devices" takes 250 and 500 ms (assumed figures).
      if ((window as unknown as { slowDevices?: boolean }).slowDevices) await new Promise((r) => setTimeout(r, c?.video ? 500 : 250))
      mark(`${kind} open`)
      return s
    }
    // The screen picker answers at once with a moving picture.
    md.getDisplayMedia = async () => {
      mark('screen asked')
      const canvas = document.createElement('canvas')
      canvas.width = 1280; canvas.height = 720
      const g = canvas.getContext('2d')!
      let n = 0
      const draw = () => { g.fillStyle = `hsl(${(n += 7) % 360} 60% 50%)`; g.fillRect(0, 0, 1280, 720) }
      draw()
      setInterval(draw, 40)
      return canvas.captureStream(25)
    }
  }
  const PC = window.RTCPeerConnection
  let pcs = 0
  window.RTCPeerConnection = class extends PC {
    constructor(c?: RTCConfiguration) {
      super(c)
      const name = `link ${(pcs++ % 2) + 1}`
      mark(`${name} made`)
      this.addEventListener('connectionstatechange', () => this.connectionState === 'connected' && mark(`${name} up`))
    }
  }
  setInterval(() => {
    if (document.querySelector('.call-ring')) mark('ring shown')
    const full = document.querySelector('.call-full')
    if (!full) return
    mark('call shown')
    if (full.querySelector('button[aria-label="Mute"]:not(:disabled), button[aria-label="Unmute"]:not(:disabled)')) mark('controls')
    const me = String((window as unknown as { hearthCall?: { localParticipant?: { identity?: string } } }).hearthCall?.localParticipant?.identity ?? '')
    for (const v of full.querySelectorAll<HTMLVideoElement>('.call-tile video')) {
      const track = (v.srcObject as MediaStream | null)?.getVideoTracks()[0]?.id
      if (!track || seen.get(v) === track) continue
      seen.set(v, track)
      const tile = v.closest<HTMLElement>('.call-tile')!
      const whose = tile.dataset.identity === me ? 'own' : 'their'
      const name = `${whose} ${tile.dataset.screen ? 'screen' : 'picture'}`
      // LiveKit's server fills a stopped track with pictures of 8 by 8.
      const frame = (_: number, m: VideoFrameCallbackMetadata) => {
        if (seen.get(v) !== track) return
        if (m.width > 8) mark(name)
        else v.requestVideoFrameCallback(frame)
      }
      v.requestVideoFrameCallback(frame)
    }
    for (const el of document.querySelectorAll<HTMLAudioElement>('audio[data-call-audio="microphone"]')) {
      const stream = el.srcObject as MediaStream | null
      if (!stream?.getAudioTracks().length || ears.some((x) => x.el === el)) continue
      ctx ??= new AudioContext()
      const an = ctx.createAnalyser()
      an.fftSize = 1024
      ctx.createMediaStreamSource(stream).connect(an)
      ears.push({ el, an, buf: new Float32Array(an.fftSize) })
    }
    for (const { el, an, buf } of ears) {
      an.getFloatTimeDomainData(buf)
      if (el.paused || !buf.some((x) => Math.abs(x) > 0.02)) continue
      p.loud = now()
      mark('sound')
    }
  }, 8)
}
const P = (page: Page) => page.evaluate(() => (window as unknown as { probe: Probe }).probe.marks)
const when = (page: Page, what: string, arg = '') => page.evaluate(([w, a]) => (window as unknown as { probe: Probe }).probe.when(w, a), [what, arg])
const clear = (page: Page) => page.evaluate(() => (window as unknown as { probe: Probe }).probe.clear())
const myId = (page: Page) => page.evaluate(() => (window as unknown as { hearthCall: { localParticipant: { identity: string } } }).hearthCall.localParticipant.identity)

const all: Record<string, number[]> = {}
const note = (what: string, ms: number) => { (all[what] ??= []).push(Math.round(ms)) }
function report(round: string) {
  for (const [what, l] of Object.entries(all)) {
    const s = [...l].sort((a, b) => a - b)
    console.log('SPEED', round, what.padEnd(46), `${s[Math.floor((s.length - 1) / 2)]}`.padStart(6), `(${s[0]} to ${s.at(-1)}, ${s.length})`)
    delete all[what]
  }
}

let chrome: Browser
let server: Server
test.beforeAll(async () => {
  server = relay()
  chrome = await chromium.launch({ args: [...chromeArgs, `--use-file-for-fake-audio-capture=${voice()}`] })
})
test.afterAll(async () => {
  await chrome?.close()
  server?.close()
})

// trial is two calls, to see that the spec itself works (-g trial, which
// needs no machine alone); -g 'near|far|devices' measures: no delay, FAR,
// and FAR with devices that take their time to open.
for (const round of ['trial', 'near', 'far', 'devices']) {
  const calls = round === 'trial' ? 2 : CALLS
  test(`a call of two, press by press, ${round}`, async ({ baseURL }, info) => {
    test.setTimeout(600_000)
    delay = round === 'near' ? 0 : FAR
    const a = unique(info, `v${round[0]}a`), b = unique(info, `v${round[0]}b`)
    const [adaName, benName] = [`Ada ${a}`, `Ben ${b}`]
    await makeUser(baseURL!, a, { displayName: adaName })
    await makeUser(baseURL!, b, { displayName: benName })
    const use = { ...info.project.use, permissions: ['camera', 'microphone'] }
    const ada = await person(chrome, baseURL!, a, use)
    const ben = await person(chrome, baseURL!, b, use)
    if (round === 'devices') for (const { ctx } of [ada, ben]) await ctx.addInitScript(() => { (window as unknown as { slowDevices: boolean }).slowDevices = true })
    await ada.ctx.addInitScript(probe)
    await ben.ctx.addInitScript(probe)
    for (const { ctx, page } of [ada, ben]) {
      const cdp = await ctx.newCDPSession(page)
      if (delay) await cdp.send('Network.emulateNetworkConditions', { offline: false, latency: delay, downloadThroughput: 20e6 / 8, uploadThroughput: 10e6 / 8 })
      if (isPhone(info)) await cdp.send('Emulation.setCPUThrottlingRate', { rate: 4 })
    }
    await openTalk(ben.page)
    await openTalk(ada.page)
    await startWith(ada.page, b, benName)

    const dialog = ada.page.getByRole('dialog', { name: `Call: ${benName}` })
    const press = async (page: Page, name: string) => {
      await clear(page)
      await page.locator('.call-full').getByRole('button', { name, exact: true }).click()
      return (await P(page))[`press ${name}`]
    }
    for (let i = 0; i < calls; i++) {
      // The first call of a round fetches the call's code; it is told apart.
      const kind = i === 0 ? 'first call: ' : ''
      await clear(ada.page)
      await clear(ben.page)
      await ada.page.getByRole('button', { name: 'Video call' }).click()
      const ring = ben.page.getByRole('alertdialog')
      await expect(ring).toBeVisible({ timeout: 20_000 })
      // The caller is through before the answer, as when a phone rings.
      await when(ada.page, 'button', 'Mute')
      await ada.page.waitForTimeout(1000)
      await ring.getByRole('button', { name: 'Answer' }).click()
      for (const { page } of [ada, ben]) await expect.poll(async () => { const m = await P(page); return !!m.sound && !!m['their picture'] }, { timeout: 30_000 }).toBe(true)
      const A = await P(ada.page), B = await P(ben.page)
      const call = A['press Video call'], answer = B['press Answer']
      note(`${kind}Call to the call's screen`, A['call shown'] - call)
      note(`${kind}Call to the other's ring`, B['ring shown'] - call)
      note(`${kind}Call to controls (Connecting gone)`, A.controls - call)
      note(`${kind}Answer to the call's screen`, B['call shown'] - answer)
      note(`${kind}Answer to controls (Connecting gone)`, B.controls - answer)
      note(`${kind}Answer to hearing the caller`, B.sound - answer)
      note(`${kind}Answer to the caller hearing`, A.sound - answer)
      note(`${kind}Answer to seeing the caller`, B['their picture'] - answer)
      note(`${kind}Answer to the caller seeing`, A['their picture'] - answer)
      // Where the time goes, each from the press.
      for (const [who, m, from] of [['caller', A, call], ['answerer', B, answer]] as const) {
        for (const [k, at] of Object.entries(m)) if (/asked|open|made|up$|own picture/.test(k)) note(`${kind}  ${who}, ${k}`, at - from)
      }
      if (i === 0) {
        const bytes = (page: Page, from: number) => page.evaluate((from) => (performance.getEntriesByType('resource') as PerformanceResourceTiming[]).filter((r) => performance.timeOrigin + r.startTime >= from)
          .map((r) => ({ name: new URL(r.name).pathname.replace(/\d{3,}/g, 'N'), at: Math.round(performance.timeOrigin + r.startTime - from), took: Math.round(r.duration), kb: Math.round(r.transferSize / 102.4) / 10 })), from)
        console.log('SPEED', round, 'fetched by the caller', JSON.stringify(await bytes(ada.page, call)))
        console.log('SPEED', round, 'fetched by the answerer', JSON.stringify(await bytes(ben.page, answer)))
      }

      const me = await myId(ada.page)
      let at = await press(ada.page, 'Mute')
      note('Mute to the button changed', (await when(ada.page, 'button', 'Unmute')) - at)
      note('Mute to silence at the other', (await when(ben.page, 'silent')) - at)
      await ben.page.waitForTimeout(500)
      let heard = when(ben.page, 'heard')
      at = await press(ada.page, 'Unmute')
      note('Unmute to heard by the other', (await heard) - at)

      let seen = when(ben.page, 'noPicture', me)
      at = await press(ada.page, 'Turn camera off')
      note('Camera off to gone at the other', (await seen) - at)
      await ben.page.waitForTimeout(500)
      await clear(ben.page)
      at = await press(ada.page, 'Turn camera on')
      note('Camera on to the button changed', (await when(ada.page, 'button', 'Turn camera off')) - at)
      await expect.poll(async () => (await P(ben.page))['their picture'], { timeout: 20_000 }).toBeTruthy()
      note('Camera on to seen by the other', (await P(ben.page))['their picture'] - at)
      const own = (await P(ada.page))['own picture']
      if (own) note('Camera on to own picture', own - at)

      if (!isPhone(info)) {
        await clear(ben.page)
        at = await press(ada.page, 'Share screen')
        await expect.poll(async () => (await P(ben.page))['their screen'], { timeout: 20_000 }).toBeTruthy()
        note('Share to seen by the other', (await P(ben.page))['their screen'] - at)
        seen = when(ben.page, 'gone', '.call-tile[data-screen]')
        at = await press(ada.page, 'Stop sharing')
        note('Stop sharing to gone at the other', (await seen) - at)
      }
      heard = when(ada.page, 'shown', '#call-audioinput')
      at = await press(ada.page, 'Devices')
      note(`${kind}Devices to its panel, filled`, (await heard) - at)
      await ada.page.keyboard.press('Escape')
      await expect(ada.page.getByRole('dialog', { name: 'Devices' })).toHaveCount(0)

      if (i === calls - 1) await cost(ada.page, round, round === 'trial' ? 1000 : 10_000)

      const gone = when(ben.page, 'gone', '.call-full button[aria-label="Mute"]:not(:disabled), .call-full button[aria-label="Unmute"]:not(:disabled)')
      const left = when(ada.page, 'gone', '.call-full')
      at = await ada.page.evaluate(() => {
        const b = document.querySelector<HTMLElement>('.call-full button[aria-label="Leave"]')!
        const at = performance.timeOrigin + performance.now()
        b.click()
        return at
      })
      note('Leave to the call gone', (await left) - at)
      note('Leave to over at the other', (await gone) - at)
      await expect(dialog).toHaveCount(0)
      await expect(ben.page.locator('.call-full')).toHaveCount(0, { timeout: 20_000 })
      await ada.page.waitForTimeout(600)
    }
    report(round)
    await ada.ctx.close()
    await ben.ctx.close()
  })
}

// cost is what a steady call of two with both cameras takes: the page's
// main thread and memory, and the whole browser's processor (both pages,
// the stand-in cameras included) in cores.
async function cost(page: Page, round: string, ms: number) {
  const cdp = await page.context().newCDPSession(page)
  const all = await chrome.newBrowserCDPSession()
  await cdp.send('Performance.enable')
  const look = async () => {
    const { metrics } = await cdp.send('Performance.getMetrics')
    const get = (n: string) => metrics.find((m) => m.name === n)?.value ?? 0
    const { processInfo } = await all.send('SystemInfo.getProcessInfo')
    return { at: Date.now(), main: get('TaskDuration'), heap: get('JSHeapUsedSize'), cpu: processInfo.reduce((n, p) => n + p.cpuTime, 0) }
  }
  await page.waitForTimeout(Math.min(ms, 3000))
  const a = await look()
  await page.waitForTimeout(ms)
  const b = await look()
  const sec = (b.at - a.at) / 1000
  console.log('SPEED', round, 'steady call of two', JSON.stringify({ mainThreadPercent: Math.round(1000 * (b.main - a.main) / sec) / 10, heapMB: Math.round(b.heap / 1e5) / 10, browserCoresBothPages: Math.round(100 * (b.cpu - a.cpu) / sec) / 100 }))
}
