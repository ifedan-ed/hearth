// What an interview day costs the calls' server, measured (docs/
// performance.md, "Large calls and a day of interviews"). On a test machine
// alone, never the live server:
//   E2E_CALLS=1 the test runner playwright <worktree> calls-measure.spec.ts --project calls-measure
//
// The people are LiveKit's own load tester's (scripts/fetch-livekit-cli.sh):
// each sender has a camera in three layers and a microphone, each viewer
// takes the pictures and sounds of nine others (sounds40 has what the sounds
// of the rest cost). One person is a sender and a viewer, so 40 people are 80 connections. They run
// on the same machine as LiveKit, and what they cost is said beside it: with
// no processor left over (idle near 0) a figure is not the server's.
//
//   all40       40 people, every camera on
//   sounds40    40 microphones without a camera, each viewer taking 25
//   speakers40  40 people, three of them with camera and microphone
//   rooms15     15 calls of three, every camera on
//   change      those 45 people leave and come into 15 other calls at once
//   hearth      45 people ask Hearth for their call in the same second, and
//               their pages for the timetable
//   phone       a real page of Hearth at a phone's size, its processor
//               slowed four times, in a call with 39 others
//   computer    the same page at a computer's size, in a call with 8 others
//
// It prints CALLS lines and holds nothing to a budget.
import { spawn, type ChildProcess, execFileSync } from 'node:child_process'
import { createHmac, randomBytes } from 'node:crypto'
import { existsSync, mkdtempSync, readdirSync, readFileSync, writeFileSync } from 'node:fs'
import { networkInterfaces, tmpdir } from 'node:os'
import { join } from 'node:path'
import { devices, expect, test } from '@playwright/test'
import { chromeArgs } from './calls'
import { api, makeUser, password, unique } from './helpers'

test.skip(!process.env.E2E_CALLS_PORT, 'E2E_CALLS=1 runs it with a real LiveKit')
test.use({ launchOptions: { args: chromeArgs } })
test.describe.configure({ mode: 'serial' })

const root = new URL('../..', import.meta.url).pathname
const LK = join(root, '.work/bin/lk')
const server = () => join(root, execFileSync(join(root, 'scripts/fetch-livekit.sh'), { encoding: 'utf8' }).trim())
const wait = (ms: number) => new Promise((r) => setTimeout(r, ms))
const say = (what: string, o: object) => console.log('CALLS', what, JSON.stringify(o))

type Server = { pid: number; url: string; key: string; secret: string; stop: () => void }
let own: Server

const b64 = (x: string) => Buffer.from(x).toString('base64url')
function token(s: Server, video: object) {
  const now = Math.floor(Date.now() / 1000)
  const body = `${b64(JSON.stringify({ alg: 'HS256', typ: 'JWT' }))}.${b64(JSON.stringify({ iss: s.key, sub: 'measure', nbf: now - 10, exp: now + 600, video }))}`
  return `${body}.${createHmac('sha256', s.secret).update(body).digest('base64url')}`
}

// inRooms counts who LiveKit has in rooms of these names.
async function inRooms(s: Server, prefix: string): Promise<number> {
  const r = await fetch(s.url.replace('ws', 'http') + '/twirp/livekit.RoomService/ListRooms', { method: 'POST', body: '{}',
    headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${token(s, { roomList: true })}` } })
  const rooms = ((await r.json()) as { rooms?: { name: string; num_participants?: number; numParticipants?: number }[] }).rooms ?? []
  return rooms.filter((x) => x.name.startsWith(prefix)).reduce((n, x) => n + (x.num_participants ?? x.numParticipants ?? 0), 0)
}

// A LiveKit of its own for the calls without a page, on the machine's
// address as live's is on its own, with live's settings for a call.
test.beforeAll(async () => {
  test.setTimeout(180_000)
  if (!existsSync(LK)) execFileSync(join(root, 'scripts/fetch-livekit-cli.sh'), { stdio: 'inherit' })
  const ip = Object.values(networkInterfaces()).flat().find((a) => a && a.family === 'IPv4' && !a.internal && !a.address.startsWith('100.'))!.address
  const secret = randomBytes(24).toString('hex')
  const [port, tcp, udp] = [27895, 27896, 27897]
  // The deploy's codecs, as the test server has them.
  const codecs = /enabled_codecs: .*/.exec(readFileSync(join(root, 'scripts/e2e-server.sh'), 'utf8'))![0]
  const file = join(mkdtempSync(join(process.env.TMPDIR ?? tmpdir(), 'measure-')), 'livekit.yaml')
  writeFileSync(file, `port: ${port}
bind_addresses: ["127.0.0.1"]
rtc:
  tcp_port: ${tcp}
  udp_port: ${udp}
  use_external_ip: false
  node_ip: ${ip}
  ips:
    includes: ["${ip}/32"]
  congestion_control: {enabled: true, allow_pause: true}
keys:
  measure: ${secret}
room:
  empty_timeout: 5
  departure_timeout: 5
  ${codecs}
logging: {level: warn}
`)
  const p = spawn(server(), ['--config', file], { stdio: 'inherit' })
  own = { pid: p.pid!, url: `ws://127.0.0.1:${port}`, key: 'measure', secret, stop: () => p.kill() }
  await expect.poll(() => fetch(`http://127.0.0.1:${port}/`).then((r) => r.ok, () => false), { timeout: 20_000 }).toBe(true)
  say('machine', { cores: cores(), load: readFileSync('/proc/loadavg', 'utf8').trim(), idle: (await sampled(5000, own.pid)).idle })
})
test.afterAll(() => own?.stop())

const cores = () => readFileSync('/proc/cpuinfo', 'utf8').match(/^processor/gm)!.length

// ticks are the processor time used so far, in hundredths of a second: the
// machine's idle time, one process's, and that of all the processes this run
// has started or uses, by their names.
const MINE = /^(livekit-server|lk|node|chrome|chromium|headless_shell|hearth|postgres|valkey-server|npm|esbuild)/
function ticks(pid: number) {
  const cpu = readFileSync('/proc/stat', 'utf8').split('\n')[0].split(/\s+/).slice(1).map(Number)
  let server = 0, mine = 0, tester = 0
  for (const d of readdirSync('/proc')) {
    if (!/^\d+$/.test(d)) continue
    try {
      const s = readFileSync(`/proc/${d}/stat`, 'utf8')
      const name = s.slice(s.indexOf('(') + 1, s.lastIndexOf(')'))
      const f = s.slice(s.lastIndexOf(')') + 2).split(' ')
      const used = Number(f[11]) + Number(f[12])
      if (Number(d) === pid) server = used
      if (name === 'lk') tester += used
      if (MINE.test(name)) mine += used
    } catch { /* it ended meanwhile */ }
  }
  const idle = cpu[3] + cpu[4]
  return { idle, all: cpu.slice(0, 8).reduce((a, b) => a + b, 0), server, mine, tester, at: Date.now() }
}
const loopback = () => Number(readFileSync('/sys/class/net/lo/statistics/rx_bytes', 'utf8'))
const memory = (pid: number) => Number(/VmRSS:\s+(\d+)/.exec(readFileSync(`/proc/${pid}/status`, 'utf8'))?.[1] ?? 0) / 1024

// sampled is what a stretch of time cost: LiveKit's cores on average and in
// its worst second, its memory, what went through it (everything here goes
// through the loopback once in and once out), and what the machine had left.
async function sampled(ms: number, pid: number) {
  const first = ticks(pid), bytes = loopback()
  let last = first, peak = 0, rss = 0, least = 100
  while (Date.now() - first.at < ms) {
    await wait(1000)
    const t = ticks(pid), took = (t.at - last.at) / 10
    peak = Math.max(peak, (t.server - last.server) / took)
    least = Math.min(least, 100 * (t.idle - last.idle) / Math.max(1, t.all - last.all))
    rss = Math.max(rss, memory(pid))
    last = t
  }
  const took = (last.at - first.at) / 10, two = (n: number) => Math.round(n * 100) / 100
  // Processes that end take their time with them: then there is no figure.
  const ended = last.tester < first.tester || last.mine < first.mine
  const busy = last.all - first.all - (last.idle - first.idle)
  return { livekitCores: two((last.server - first.server) / took), worstSecond: two(peak), memoryMB: Math.round(rss), mbits: Math.round((loopback() - bytes) * 8 / 1e6 / (took / 100)),
    testerCores: ended ? null : two((last.tester - first.tester) / took), othersCores: ended ? null : two(Math.max(0, busy - (last.mine - first.mine)) / took), idle: Math.round(100 * (last.idle - first.idle) / (last.all - first.all)), idleLeast: Math.round(least) }
}

// people runs the load tester in one room; out is its own summary.
function people(s: Server, room: string, o: { video: number; audio: number; view: number; seconds: number; rate?: number; layout?: string }): { p: ChildProcess; out: Promise<string> } {
  const p = spawn(LK, ['perf', 'load-test', '--url', s.url, '--api-key', s.key, '--api-secret', s.secret, '--room', room, '--video-publishers', String(o.video), '--audio-publishers', String(o.audio),
    '--subscribers', String(o.view), '--layout', o.layout ?? '3x3', '--num-per-second', String(o.rate ?? 5), '--duration', `${o.seconds}s`, '--yes'], { env: { ...process.env, LIVEKIT_LEGACY_AUTH: '1' } })
  let text = ''
  p.stdout.on('data', (d) => { text += d })
  p.stderr.on('data', (d) => { text += d })
  return { p, out: new Promise((r) => p.on('close', () => r(text))) }
}

// viewers reads the tester's summary: the total line's tracks, bitrate and
// losses, and any error.
function viewers(text: string) {
  const plain = text.replace(/\x1b\[[0-9;]*m/g, '')
  return { total: plain.split('\n').filter((l) => /total/i.test(l)).map((l) => l.replace(/[│|]/g, ' ').replace(/\s+/g, ' ').trim()).at(-1) ?? plain.slice(-300), errors: plain.split('\n').filter((l) => /error|could not|failed/i.test(l) && !/bitrate/i.test(l)).slice(0, 3).map((l) => l.trim().slice(0, 200)) }
}

async function steady(name: string, video: number, view: number, audio = video, layout = '3x3') {
  const run = people(own, `measure-${name}`, { video, audio, view, seconds: 75, rate: 5, layout })
  const all = Math.max(video, audio) + view
  const from = Date.now()
  await expect.poll(() => inRooms(own, `measure-${name}`), { timeout: 60_000, intervals: [500] }).toBeGreaterThanOrEqual(all)
  const everybody = Date.now() - from
  await wait(5000)
  const cost = await sampled(40_000, own.pid)
  say(name, { connections: all, everybodyInMs: everybody, ...cost, ...viewers(await run.out) })
}

test('40 people, every camera on', async () => {
  test.setTimeout(200_000)
  await steady('all40', 40, 40)
})

test('40 people, sounds only', async () => {
  test.setTimeout(200_000)
  await steady('sounds40', 0, 40, 40, '5x5')
})

test('40 people, three speakers', async () => {
  test.setTimeout(200_000)
  await steady('speakers40', 3, 40)
})

test('15 calls of three, and everybody changing calls at once', async () => {
  test.setTimeout(300_000)
  const rooms = (round: string, seconds: number) => Array.from({ length: 15 }, (_, i) => people(own, `measure-${round}-${i}`, { video: 3, audio: 3, view: 3, seconds, rate: 10 }))
  const first = rooms('first', 90)
  await expect.poll(() => inRooms(own, 'measure-first'), { timeout: 60_000, intervals: [500] }).toBeGreaterThanOrEqual(90)
  await wait(5000)
  say('rooms15', { connections: 90, ...(await sampled(30_000, own.pid)) })
  // The change: the old calls end as the new ones begin.
  for (const r of first) r.p.kill('SIGINT')
  const from = Date.now()
  const second = rooms('second', 45)
  const cost = sampled(15_000, own.pid)
  await expect.poll(() => inRooms(own, 'measure-second'), { timeout: 60_000, intervals: [200] }).toBeGreaterThanOrEqual(90)
  const all = Date.now() - from
  say('change', { everybodyInMs: all, ...(await cost) })
  const sums = await Promise.all(second.map((r) => r.out))
  say('change-viewers', { rooms: sums.map((s) => viewers(s).total).slice(0, 3), errors: sums.flatMap((s) => viewers(s).errors).slice(0, 5) })
  await Promise.all(first.map((r) => r.out))
})

// aDay is an interview day going on now: rooms with two interviewers each,
// as many applicants, and a welcome instead of a round when asked.
async function aDay(baseURL: string, who: string, rooms: number, welcome: boolean) {
  await makeUser(baseURL, who, { displayName: 'Alex Morgan' })
  const a = await api(baseURL, who, password)
  const utc = new Date(), ahead = 12 - utc.getUTCHours()
  const there = new Date(utc.getTime() + ahead * 3_600_000)
  const minute = there.getUTCHours() * 60 + there.getUTCMinutes()
  const d = await a.call('POST', '/interviews', { title: 'Residency interviews', day: there.toISOString().slice(0, 10), zone: ahead ? `Etc/GMT${ahead > 0 ? '-' : '+'}${Math.abs(ahead)}` : 'UTC' })
  const at = `/interviews/${d.id}`
  await a.call('PUT', at, { title: d.title, day: d.day, zone: d.zone, starts: welcome ? minute + 60 : minute - 2, length: 20, gap: 5, each: 1,
    events: welcome ? [{ id: 0, title: 'Welcome', starts: minute - 2, length: 30, who: 'everyone', video: true }] : [] })
  for (let i = 1; i <= rooms; i++) await a.call('POST', `${at}/rooms`, { name: `Room ${i}`, people: [{ name: `Dr. ${i} First` }, { name: `Dr. ${i} Second` }] })
  await a.call('POST', `${at}/applicants`, { people: Array.from({ length: rooms }, (_, i) => ({ name: `Applicant ${i + 1}` })) })
  const day = await a.call('POST', `${at}/timetable`)
  await a.dispose()
  return day as { rooms: { id: number; people: { link: string }[] }[]; applicants: { id: number; link: string }[] }
}
const pageOf = (link: string) => `/api/v1/interview/${new URL(link).pathname.split('/').at(-1)}`

test('45 people ask Hearth at once', async ({ baseURL }, info) => {
  test.setTimeout(180_000)
  const day = await aDay(baseURL!, unique(info, 'cm'), 15, false)
  const links = [...day.rooms.flatMap((r) => r.people), ...day.applicants].map((p) => pageOf(p.link))
  const timed = async (f: () => Promise<Response>) => {
    const from = performance.now()
    const r = await f()
    const body = await r.json().catch(() => ({}))
    return { ms: performance.now() - from, status: r.status, body: body as { items?: { id: string; opens?: string; closes?: string }[]; call?: { id: number } } }
  }
  const told = (what: string, l: { ms: number; status: number }[]) => {
    const s = l.map((x) => x.ms).sort((x, y) => x - y)
    say(what, { asked: l.length, refused: l.filter((x) => x.status >= 400).length, medianMs: Math.round(s[Math.floor(s.length / 2)]), slowestMs: Math.round(s.at(-1)!) })
  }
  const pages = await Promise.all(links.map((l) => timed(() => fetch(baseURL + l))))
  told('hearth-pages', pages)
  const items = pages.map((p) => p.body.items!.find((i) => i.opens && Date.parse(i.opens) <= Date.now())!.id)
  const post = (path: string, attempt: string, body?: string) => fetch(baseURL + path, { method: 'POST', body, headers: { 'Content-Type': 'application/json', 'X-Talk-Attempt': attempt, Origin: baseURL! } })
  const calls = await Promise.all(links.map((l, i) => timed(() => post(`${l}/items/${items[i]}/call`, `m${i}`, '{"video":true}'))))
  told('hearth-calls', calls)
  const again = await Promise.all(links.map((l, i) => timed(() => post(`${l}/items/${items[i]}/call`, `m${i}`, '{"video":true}'))))
  told('hearth-calls-again', again)
  told('hearth-leaves', await Promise.all(links.map((l, i) => timed(() => post(`${l}/items/${items[i]}/calls/${calls[i].body.call?.id ?? 0}/leave`, `m${i}`)))))
  expect(calls.filter((c) => c.status !== 200)).toEqual([])
})

// The page: a phone among 39 others, or a computer in a call of nine.
for (const { on, others, cameras } of [{ on: 'phone', others: 39, cameras: 39 }, { on: 'phone', others: 39, cameras: 3 }, { on: 'computer', others: 8, cameras: 8 }]) {
  test(`a ${on} in a call of ${others + 1}, ${cameras} cameras on`, async ({ browser, baseURL }, info) => {
    test.setTimeout(240_000)
    const s: Server = { pid: Number(execFileSync('pgrep', ['-f', 'livekit-server --config .*/server\\.']).toString().split('\n')[0]), url: `ws://127.0.0.1:${process.env.E2E_CALLS_PORT}`, key: 'e2e-calls', secret: process.env.E2E_CALLS_SECRET!, stop: () => {} }
    const day = await aDay(baseURL!, unique(info, 'cm'), 1, true)
    const phone = on === 'phone'
    const { defaultBrowserType: _, ...device } = devices[phone ? 'Pixel 7' : 'Desktop Chrome']
    const ctx = await browser.newContext({ ...device, viewport: phone ? { width: 390, height: 844 } : { width: 1440, height: 900 }, baseURL })
    const page = await ctx.newPage()
    await page.goto(new URL(day.applicants[0].link).pathname)
    await page.getByRole('button', { name: 'Join', exact: true }).click()
    const call = page.getByRole('dialog', { name: 'Call: Welcome' })
    await expect(call.getByRole('button', { name: 'Raise hand' })).toBeEnabled({ timeout: 40_000 })
    const cdp = await ctx.newCDPSession(page)
    if (phone) await cdp.send('Emulation.setCPUThrottlingRate', { rate: 4 })
    const room = await page.evaluate(() => (window as unknown as { hearthCall: { name: string } }).hearthCall.name)
    const run = people(s, room, { video: cameras, audio: cameras, view: others - cameras, seconds: 80, rate: 5 })
    await expect.poll(() => page.evaluate(() => (window as unknown as { hearthCall: { remoteParticipants: Map<string, unknown> } }).hearthCall.remoteParticipants.size), { timeout: 60_000 }).toBeGreaterThanOrEqual(others)
    await wait(5000)
    const look = () => page.evaluate(async () => {
      const w = window as unknown as { hearthCall: { engine: { pcManager?: { subscriber?: { getStats(): Promise<RTCStatsReport> }; publisher: { getStats(): Promise<RTCStatsReport> } } } }; long?: number }
      if (w.long === undefined) {
        w.long = 0
        new PerformanceObserver((l) => { for (const e of l.getEntries()) w.long! += e.duration }).observe({ entryTypes: ['longtask'] })
      }
      let bytes = 0, decoded = 0, dropped = 0, frozen = 0, concealed = 0, samples = 0, pictures = 0
      // One connection carries both ways where the server allows it.
      const pc = w.hearthCall.engine.pcManager
      const stats = await (pc?.subscriber ?? pc?.publisher)?.getStats()
      stats?.forEach((r) => {
        if (r.type !== 'inbound-rtp') return
        bytes += r.bytesReceived
        if (r.kind === 'video') { decoded += r.framesDecoded ?? 0; dropped += r.framesDropped ?? 0; frozen += r.totalFreezesDuration ?? 0; pictures++ } else { concealed += r.concealedSamples ?? 0; samples += r.totalSamplesReceived ?? 0 }
      })
      const heap = (performance as unknown as { memory?: { usedJSHeapSize: number } }).memory?.usedJSHeapSize ?? 0
      return { at: performance.now(), bytes, decoded, dropped, frozen, concealed, samples, pictures, heap, long: w.long, tiles: document.querySelectorAll('.call-tile').length, playing: document.querySelectorAll('.call-tile video').length }
    })
    const a = await look()
    const cost = await sampled(30_000, s.pid)
    const b = await look()
    const sec = (b.at - a.at) / 1000
    await page.screenshot({ path: `screenshots/calls-measure/${on}-${cameras}.png` })
    const pressed = Date.now()
    await call.getByRole('button', { name: /^(Mute|Unmute)$/ }).first().click()
    say(`${on}-${cameras}`, { tiles: b.tiles, playing: b.playing, mbitsIn: Math.round((b.bytes - a.bytes) * 80 / sec / 1e6) / 10, framesASecond: Math.round((b.decoded - a.decoded) / sec), framesDropped: b.dropped - a.dropped,
      frozenSeconds: Math.round((b.frozen - a.frozen) * 10) / 10, soundMadeUpPercent: Math.round(1000 * (b.concealed - a.concealed) / Math.max(1, b.samples - a.samples)) / 10, longTasksPercent: Math.round((b.long - a.long) / (sec * 10)), heapMB: Math.round(b.heap / 1e6), pressMs: Date.now() - pressed, ...cost })
    run.p.kill('SIGINT')
    await run.out
    await ctx.close()
  })
}
