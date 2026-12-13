// A call's quality on a running Hearth (the go-live check's way: two
// temporary accounts, run from the test machine, never from the server;
// scripts/golive-dell.sh). Written after Maintainer's call of 2026-12-13
// ("Reconnecting" kept showing, the pictures poor, the other side told he
// could come back after he left). Each test is a direct call between the
// two accounts with the browsers' stand-in camera and microphone; both
// pages are sampled every second for what the person sees and what
// really arrives:
//   - the status line: every time it turns to Reconnecting is counted,
//     and its seconds;
//   - the other's sound and picture: subscribed, bytes and bitrate, the
//     picture's size and frames a second, lost packets;
//   - how the media travels (the selected candidate pair: host, srflx or
//     relay; UDP or TCP).
// Then one hangs up and the other must say "Call ended", never "Waiting
// for ... to come back".
//
// The tests: two Chromium pages for CALLQ_SECONDS (default 300); one
// Chromium and one Firefox page; and one through TURN alone (the second
// page's connections forced to relay candidates, as a network that lets
// nothing but port 443 through), each for CALLQ_SHORT seconds (default
// 90). The figures are printed as one JSON line per page ("callq ...")
// and the test fails on any Reconnecting, a direction without sound or
// picture, or the wrong ending.
//
// Run: scripts/golive-dell.sh https://HOST accounts.env calls.spec.ts --project desktop
// (the accounts' display names start with "Callq": "Callq Ada", "Callq Ben").
import { chromium, expect, firefox, test, type Browser, type BrowserContext, type Page } from '@playwright/test'
import { signIn, signedIn } from '../e2e/helpers'

const A = process.env.GOLIVE_A!
const B = process.env.GOLIVE_B!
const PW = process.env.GOLIVE_PASSWORD!
const LONG = Number(process.env.CALLQ_SECONDS || 300)
const SHORT = Number(process.env.CALLQ_SHORT || 90)
const nameA = /Callq Ada/
const nameB = /Callq Ben/

const chromeArgs = ['--use-fake-ui-for-media-stream', '--use-fake-device-for-media-stream', '--autoplay-policy=no-user-gesture-required']
const firefoxPrefs = { 'media.navigator.streams.fake': true, 'media.navigator.permission.disabled': true, 'media.autoplay.default': 0 }

test.skip(({ browserName }) => browserName !== 'chromium', 'the calls run in browsers of their own; the desktop project only')

// relayOnly makes every RTCPeerConnection of the page take relay
// candidates alone (TURN), whatever the page asks.
const relayOnly = () => {
  const P = window.RTCPeerConnection
  const force = (c?: RTCConfiguration) => ({ ...(c ?? {}), iceTransportPolicy: 'relay' as RTCIceTransportPolicy })
  const Forced = function (this: unknown, c?: RTCConfiguration) {
    return new P(force(c))
  } as unknown as typeof RTCPeerConnection
  Forced.prototype = P.prototype
  Object.setPrototypeOf(Forced, P)
  const set = P.prototype.setConfiguration
  P.prototype.setConfiguration = function (c?: RTCConfiguration) {
    return set.call(this, force(c))
  }
  window.RTCPeerConnection = Forced
}

type Who = { ctx: BrowserContext; page: Page; label: string }

async function person(browser: Browser, login: string, label: string, relay = false): Promise<Who> {
  const ctx = await browser.newContext({ baseURL: process.env.E2E_BASE_URL, viewport: { width: 1280, height: 800 }, permissions: browser.browserType().name() === 'chromium' ? ['camera', 'microphone'] : [] })
  if (relay) await ctx.addInitScript(relayOnly)
  const page = await ctx.newPage()
  page.on('pageerror', (e) => console.log(`[${label}] pageerror: ${e.message}`))
  await signIn(page, login, PW)
  await signedIn(page)
  return { ctx, page, label }
}

async function openChat(page: Page, login: string, name: RegExp) {
  await page.goto('/talk')
  await expect(page.getByRole('list', { name: 'Chats' }).or(page.getByText('No chats yet'))).toBeVisible({ timeout: 30_000 })
  const row = page.getByRole('listitem').filter({ hasText: name })
  if (await row.count()) {
    await row.first().click()
  } else {
    await page.getByRole('button', { name: 'New', exact: true }).first().click()
    await page.getByRole('menuitem', { name: 'New chat' }).click()
    const dlg = page.getByRole('dialog', { name: 'New chat' })
    await dlg.getByLabel('Find people').fill(login)
    await dlg.getByRole('option').filter({ hasText: name }).getByRole('button').click()
    await dlg.getByRole('button', { name: 'Start' }).click()
  }
  await expect(page.getByRole('heading', { name, level: 1 })).toBeVisible({ timeout: 30_000 })
}

// sample starts the page's own sampler: every second, the status line
// and the stats of the others' tracks and of the connection (the call's
// LiveKit room is globalThis.hearthCall, live.ts).
async function sample(page: Page) {
  await page.evaluate(() => {
    type Row = Record<string, unknown>
    const w = window as unknown as { callq: Row[]; hearthCall?: any }
    w.callq = []
    setInterval(async () => {
      const row: Row = { t: Date.now(), status: document.querySelector('.call-status')?.textContent ?? '', vis: document.visibilityState }
      // The other's picture as the page draws it: the main tile's size.
      const v = document.querySelector<HTMLVideoElement>('.call-main video, .call-stage.grid .call-tile:not([data-identity="' + (w.hearthCall?.localParticipant.identity ?? '') + '"]) video')
      row.box = v ? `${v.clientWidth}x${v.clientHeight}` : ''
      const room = w.hearthCall
      if (room) {
        row.state = room.state
        for (const p of room.remoteParticipants.values()) {
          for (const pub of p.trackPublications.values()) {
            const kind = pub.kind as string
            row[`${kind}Subscribed`] = pub.isSubscribed
            const t = pub.track
            // Each of the others' tracks as LiveKit has it: subscribed,
            // enabled, muted, a track object, its stream state.
            row.pubs = `${row.pubs ?? ''}${pub.source}:${pub.isSubscribed ? 'S' : '-'}${pub.isEnabled ? 'E' : '-'}${pub.isMuted ? 'M' : '-'}${t ? 'T' : '-'}:${pub.streamState ?? ''} `
            if (!t || pub.source === 'screen_share') continue
            const rep: RTCStatsReport | undefined = await t.getRTCStatsReport().catch(() => undefined)
            rep?.forEach((s: any) => {
              if (s.type === 'inbound-rtp') {
                row[`${kind}Bytes`] = ((row[`${kind}Bytes`] as number) ?? 0) + (s.bytesReceived ?? 0)
                row[`${kind}Lost`] = ((row[`${kind}Lost`] as number) ?? 0) + (s.packetsLost ?? 0)
                if (kind === 'video') {
                  row.width = s.frameWidth ?? 0
                  row.height = s.frameHeight ?? 0
                  row.fps = s.framesPerSecond ?? 0
                  row.frames = s.framesDecoded ?? 0
                } else {
                  row.energy = s.totalAudioEnergy ?? 0
                  row.concealed = s.concealedSamples ?? 0
                  row.samples = s.totalSamplesReceived ?? 0
                }
              }
            })
            if (rep && !row.path) {
              const all = [...(rep as any).values()]
              const pair = all.find((s: any) => s.type === 'candidate-pair' && (s.selected || (s.nominated && s.state === 'succeeded')))
              const local = pair && all.find((s: any) => s.id === pair.localCandidateId)
              if (local) row.path = `${local.candidateType}/${local.protocol}${local.relayProtocol ? '/' + local.relayProtocol : ''}`
            }
          }
        }
      }
      // What this page's camera sends, layer by layer.
      const cam = room?.localParticipant.getTrackPublication('camera')?.track
      const out: RTCStatsReport | undefined = cam ? await cam.getRTCStatsReport().catch(() => undefined) : undefined
      out?.forEach((s: any) => {
        if (s.type === 'outbound-rtp') row.sent = `${row.sent ?? ''}${s.rid ?? '-'}:${s.active === false ? 'off' : 'on'}:${s.frameWidth ?? 0}:${s.bytesSent ?? 0}:${s.qualityLimitationReason ?? ''} `
      })
      w.callq.push(row)
    }, 1000)
  })
}

type Sum = {
  who: string; seconds: number; reconnectingTimes: number; reconnectingSeconds: number
  audioKbps: number; videoKbps: number; audioOk: boolean; videoOk: boolean
  width: number; height: number; fps: number; audioLost: number; videoLost: number; concealedPct: number; paths: string[]
  detail: { pubs?: string; sent?: string; vis?: string; box?: string }
}

// summary reads the page's samples from `from` on: Reconnecting counted
// as it appears (one each time it turns on), the media over the whole
// stretch.
async function summary(page: Page, who: string, from: number): Promise<Sum> {
  const rows = (await page.evaluate(() => (window as unknown as { callq: Record<string, any>[] }).callq)).filter((r) => r.t >= from)
  let times = 0, secs = 0, was = false
  for (const r of rows) {
    const on = /Reconnecting/.test(r.status)
    if (on && !was) times++
    if (on) secs++
    was = on
  }
  const first = rows.find((r) => r.audioBytes !== undefined) ?? rows[0]
  const last = rows[rows.length - 1]
  const dur = Math.max(1, (last.t - first.t) / 1000)
  const kbps = (k: string) => Math.round((((last[k] ?? 0) - (first[k] ?? 0)) * 8) / dur / 1000)
  const mid = (k: string) => {
    const v = rows.map((r) => r[k] ?? 0).sort((a: number, b: number) => a - b)
    return v[Math.floor(v.length / 2)] ?? 0
  }
  // Sound arrived and played all along: its bytes and energy grew in
  // each ten-second stretch.
  const steady = (k: string) => {
    for (let i = 10; i < rows.length; i += 10) if ((rows[i][k] ?? 0) <= (rows[i - 10][k] ?? 0)) return false
    return rows.length > 10
  }
  const samples = (last.samples ?? 0) - (first.samples ?? 0)
  return {
    who, seconds: Math.round(dur), reconnectingTimes: times, reconnectingSeconds: secs,
    audioKbps: kbps('audioBytes'), videoKbps: kbps('videoBytes'),
    audioOk: steady('audioBytes') && steady('energy'), videoOk: steady('frames'),
    width: mid('width'), height: mid('height'), fps: mid('fps'),
    audioLost: (last.audioLost ?? 0) - (first.audioLost ?? 0), videoLost: (last.videoLost ?? 0) - (first.videoLost ?? 0),
    concealedPct: samples > 0 ? Math.round((((last.concealed ?? 0) - (first.concealed ?? 0)) / samples) * 1000) / 10 : 0,
    paths: [...new Set(rows.map((r) => r.path).filter(Boolean))] as string[],
    detail: { pubs: last.pubs, sent: last.sent, vis: last.vis, box: last.box },
  }
}

// callFor rings from a, answers on b, keeps the call for `seconds`, then a
// hangs up; it gives both pages' figures and what b said at the end.
async function callFor(a: Who, b: Who, seconds: number) {
  await b.page.goto('/talk')
  await openChat(a.page, B, nameB)
  await a.page.getByRole('button', { name: 'Video call', exact: true }).click()
  const ring = b.page.getByRole('alertdialog', { name: /^(Video call|Call) from Callq Ada/ })
  await expect(ring).toBeVisible({ timeout: 30_000 })
  await ring.getByRole('button', { name: 'Answer' }).click()
  const callA = a.page.getByRole('dialog', { name: /^Call: Callq Ben/ })
  const callB = b.page.getByRole('dialog', { name: /^Call: Callq Ada/ })
  await expect(callA.getByLabel('Encrypted end to end')).toBeVisible({ timeout: 30_000 })
  await expect(callB.getByLabel('Encrypted end to end')).toBeVisible({ timeout: 30_000 })
  // A video call starts with both cameras on (never pressed here: a press
  // while the camera was still starting turned it off, and the other side
  // then had no picture to measure).
  for (const c of [callA, callB]) await expect(c.getByRole('button', { name: 'Turn camera off' })).toBeVisible({ timeout: 30_000 })
  await sample(a.page)
  await sample(b.page)
  // The first seconds are the connection settling (the picture's layers
  // ramp up): counted from five seconds in.
  await a.page.waitForTimeout(5000)
  const from = Date.now()
  await a.page.waitForTimeout(seconds * 1000)
  const sa = await summary(a.page, a.label, from)
  const sb = await summary(b.page, b.label, from)
  // a hangs up: b must say the call ended, and never that a may come back.
  const said: string[] = []
  const watch = b.page.evaluate(() => new Promise<string[]>((done) => {
    const seen: string[] = []
    const t = setInterval(() => {
      const s = document.querySelector('.call-status')?.textContent ?? ''
      if (s && seen[seen.length - 1] !== s) seen.push(s)
      if (!document.querySelector('.call-full')) {
        clearInterval(t)
        done(seen)
      }
    }, 50)
    setTimeout(() => done(seen), 20_000)
  }))
  await callA.getByRole('button', { name: 'Leave' }).click()
  said.push(...(await watch))
  await expect(callB).toHaveCount(0, { timeout: 20_000 })
  return { sa, sb, said }
}

function report(name: string, r: { sa: Sum; sb: Sum; said: string[] }) {
  for (const s of [r.sa, r.sb]) console.log(`callq ${name} ${JSON.stringify(s)}`)
  console.log(`callq ${name} ending ${JSON.stringify(r.said)}`)
}

function check(r: { sa: Sum; sb: Sum; said: string[] }) {
  for (const s of [r.sa, r.sb]) {
    expect.soft(s.reconnectingTimes, `${s.who}: Reconnecting shown`).toBe(0)
    expect.soft(s.audioOk, `${s.who}: the other's sound all along`).toBe(true)
    expect.soft(s.videoOk, `${s.who}: the other's picture all along`).toBe(true)
  }
  expect.soft(r.said.some((x) => /come back/.test(x)), `ending said: ${r.said.join(' | ')}`).toBe(false)
  expect.soft(r.said, 'the other side says the call ended').toContain('Call ended')
}

let chrome: Browser
let fox: Browser
test.beforeAll(async () => {
  chrome = await chromium.launch({ args: chromeArgs })
})
test.afterAll(async () => {
  await chrome?.close()
  await fox?.close()
})

test('two Chromium pages', async () => {
  test.setTimeout((LONG + 180) * 1000)
  const a = await person(chrome, A, 'chromium-a')
  const b = await person(chrome, B, 'chromium-b')
  const r = await callFor(a, b, LONG)
  report('chromium-chromium', r)
  check(r)
  await a.ctx.close()
  await b.ctx.close()
})

test('Chromium and Firefox', async () => {
  test.setTimeout((SHORT + 180) * 1000)
  fox = await firefox.launch({ firefoxUserPrefs: firefoxPrefs })
  const a = await person(chrome, A, 'chromium-a')
  const b = await person(fox, B, 'firefox-b')
  const r = await callFor(a, b, SHORT)
  report('chromium-firefox', r)
  check(r)
  await a.ctx.close()
  await b.ctx.close()
})

test('through TURN alone', async () => {
  test.setTimeout((SHORT + 180) * 1000)
  const a = await person(chrome, A, 'chromium-a')
  const b = await person(chrome, B, 'chromium-b-relay', true)
  const r = await callFor(a, b, SHORT)
  report('relay', r)
  check(r)
  expect(r.sb.paths.every((p) => p.startsWith('relay')), `b's path: ${r.sb.paths}`).toBe(true)
  await a.ctx.close()
  await b.ctx.close()
})
