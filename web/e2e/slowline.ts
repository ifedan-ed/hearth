// A viewer on a slow line watching a shared screen: the relay that makes the
// line slow, a page of words to share, and what the viewer got of it, line
// by line (golive/share-weak.spec.ts on a running Hearth,
// calls-slow.spec.ts on a test machine).
import { createSocket } from 'node:dgram'
import { networkInterfaces } from 'node:os'
import { expect, type Page } from '@playwright/test'
import { clear, note, P } from './calls-probe'

// line is the other's way in: every packet from the calls server passes a
// relay in this test, which lets through so many kbit/s (0: all) after a
// queue of so many ms (wait), loses that share (loseUp: of what the other
// sends) and holds each back so many ms each way (late). Chrome's own throttle leaves
// WebRTC alone, and the test machine's kernel has no tbf (both tried, 2026-12-28).
export const line = { kbit: 0, lose: 0, loseUp: 0, wait: 300, late: 0, passed: 0, dropped: 0, sent: 0 }
const relays = new Map<string, Promise<number>>()
// fresh gives the next call relays of its own: the calls server keeps an
// address with the call it last had there for some ten seconds.
export const fresh = () => { relays.clear(); Object.assign(line, { kbit: 0, lose: 0, loseUp: 0, passed: 0, dropped: 0, sent: 0 }) }
export const told = () => `relay at ${here}, for ${[...relays.keys()].join(', ') || 'nobody'}; ${line.sent} bytes to the server, ${line.passed} from it`
export const here = (Object.values(networkInterfaces()).flat() as { family: string; internal: boolean; address: string }[]).find((a) => a && a.family === 'IPv4' && !a.internal)!.address
export const relay = (host: string, port: number) => {
  const key = `${host}:${port}`
  if (!relays.has(key)) relays.set(key, new Promise((done) => {
    const front = createSocket('udp4'), up = createSocket(host.includes(':') ? 'udp6' : 'udp4')
    let back: { address: string; port: number } | undefined
    let queue: Buffer[] = [], held = 0, credit = 0, last = Date.now()
    const later = (f: () => void) => (line.late ? setTimeout(f, line.late) : f())
    const out = (b: Buffer) => { later(() => back && front.send(b, back.port, back.address)); line.passed += b.length }
    front.on('message', (b, r) => { back = r; line.sent += b.length; if (Math.random() >= line.loseUp) later(() => up.send(b, port, host)) })
    up.on('message', (b) => {
      if (Math.random() < line.lose) { line.dropped++; return }
      if (!line.kbit) return out(b)
      if (held + b.length > line.kbit / 8 * line.wait) { line.dropped++; return }
      queue.push(b); held += b.length
    })
    setInterval(() => {
      const now = Date.now()
      credit = Math.min(credit + (now - last) * line.kbit / 8, 3000); last = now
      while (queue.length && (!line.kbit || credit >= queue[0].length)) { const b = queue.shift()!; held -= b.length; credit -= b.length; out(b) }
      if (!queue.length) queue = []
    }, 2)
    up.bind(0)
    front.bind(0, () => done(front.address().port))
  }))
  return relays.get(key)!
}
// throughRelay points the page's calls at the relay: the server's UDP
// addresses are changed as they come, the others (TCP, TURN) dropped. IPv6
// too: on the test machine LiveKit's 127.0.0.1 did not always answer (2026-12-29).
export function throughRelay(here: string) {
  const ask = (window as unknown as { relayTo(h: string, p: number): Promise<number> }).relayTo
  const point = async (c: string) => {
    const f = c.split(' ')
    if (f[2]?.toLowerCase() !== 'udp' || !/^[\d.]+$|:/.test(f[4])) return ''
    const port = await ask(f[4], Number(f[5]))
    f[4] = here; f[5] = String(port)
    return f.join(' ')
  }
  const proto = RTCPeerConnection.prototype
  type Say<T> = (this: RTCPeerConnection, x?: T) => Promise<void>
  const set = proto.setRemoteDescription as Say<RTCSessionDescriptionInit>, add = proto.addIceCandidate as Say<RTCIceCandidateInit>, conf = proto.setConfiguration
  proto.setRemoteDescription = async function (this: RTCPeerConnection, d: RTCSessionDescriptionInit) {
    const lines: string[] = []
    for (const l of (d.sdp ?? '').split('\r\n')) {
      const to = l.startsWith('a=candidate:') ? await point(l) : l
      if (to || !l) lines.push(to)
    }
    return set.call(this, { type: d.type, sdp: lines.join('\r\n') })
  } as typeof proto.setRemoteDescription
  proto.addIceCandidate = async function (this: RTCPeerConnection, c: RTCIceCandidateInit) {
    if (!c?.candidate) return add.call(this, c)
    const to = await point(c.candidate)
    return to ? add.call(this, { candidate: to, sdpMid: c.sdpMid, sdpMLineIndex: c.sdpMLineIndex }) : undefined
  } as typeof proto.addIceCandidate
  proto.setConfiguration = function (this: RTCPeerConnection, c?: RTCConfiguration) { return conf.call(this, { ...c, iceServers: [] }) }
  for (const make of ['createOffer', 'createAnswer'] as const) {
    const was = proto[make] as (o?: unknown) => Promise<RTCSessionDescriptionInit>
    ;(proto as unknown as Record<string, unknown>)[make] = async function (this: RTCPeerConnection, o?: unknown) {
      const d = await was.call(this, o)
      return { type: d.type, sdp: d.sdp?.replace(/a=candidate:.*\r\n/g, '') }
    }
  }
  const PC = window.RTCPeerConnection
  // The page's own addresses are never told: a server that can reach them
  // (on a test machine) would call back past the relay.
  window.RTCPeerConnection = class extends PC {
    constructor(c?: RTCConfiguration) {
      super({ ...c, iceServers: [] })
      Object.defineProperty(this, 'onicecandidate', { get: () => null, set: () => {} })
      const on = this.addEventListener.bind(this) as (...a: unknown[]) => void
      this.addEventListener = ((type: string, ...rest: unknown[]) => { if (type !== 'icecandidate') on(type, ...rest) }) as typeof this.addEventListener
    }
  }
}

export function page1080() {
  navigator.mediaDevices.getDisplayMedia = async () => {
    const canvas = document.createElement('canvas')
    canvas.width = 1920; canvas.height = 1080
    const g = canvas.getContext('2d')!
    const words = 'the quick brown fox jumps over the lazy dog while seven wizards box quietly '.repeat(4)
    g.fillStyle = '#fff'; g.fillRect(0, 0, 1920, 1080)
    g.fillStyle = '#222'; g.font = '16px sans-serif'
    for (let y = 0; y < 48; y++) g.fillText(words.slice((y * 7) % 70), 20, 30 + y * 22)
    let n = 0
    const draw = () => {
      g.fillStyle = '#fff'; g.fillRect(0, 500, 1920, 24)
      g.fillStyle = '#a00'; g.fillText(`${n++} ${words}`, 20, 518)
    }
    draw()
    const stream = canvas.captureStream(25)
    const t = setInterval(() => (stream.getVideoTracks()[0].readyState === 'live' ? draw() : clearInterval(t)), 40)
    return stream
  }
}

// ways tells how a page's calls run: the state of each connection, the
// addresses tried and what came in.
export const ways = (p: Page) => p.evaluate(async () => {
  const out: string[] = []
  for (const pc of (window as unknown as { links: RTCPeerConnection[] }).links) {
    out.push(`${pc.connectionState} ${pc.iceConnectionState} ${pc.signalingState}`)
    if (pc.connectionState === 'closed') continue
    const all = await pc.getStats()
    all.forEach((x) => {
      if (x.type === 'inbound-rtp') out.push(`  in ${x.kind} ${x.packetsReceived} packets, ${x.framesDecoded ?? x.totalSamplesReceived} decoded`)
      if (x.type === 'outbound-rtp') out.push(`  out ${x.kind} ${x.rid ?? ''} ${x.packetsSent} packets`)
      if (x.type !== 'candidate-pair') return
      const l = all.get(x.localCandidateId), m = all.get(x.remoteCandidateId)
      out.push(`  ${x.nominated ? '* ' : ''}${x.state} ${l?.candidateType} ${l?.address}:${l?.port} ${l?.protocol} to ${m?.candidateType} ${m?.address}:${m?.port} ${m?.protocol}, ${x.bytesReceived} in`)
    })
  }
  return out.join('\n')
})

// watched calls ben from page's chat for each cell (kbit/s, 0 is all; ms of
// queue; a name for the way tried), shares the page of words and prints a
// WEAK line: what came, in four stretches of five seconds.
export type Cell = readonly [number, number, string]
export async function watched(page: Page, ben: Page, cells: readonly Cell[], before?: (name: string) => void, after?: () => void) {
  const chat = page.url()
  const bar = page.locator('.call-full')
  for (const [kbit, wait, name] of cells) {
    before?.(name)
    Object.assign(line, { kbit: 0 })
    await page.waitForTimeout(3000)
    await page.goto(chat).catch(() => page.waitForTimeout(3000).then(() => page.goto(chat)))
    await page.getByRole('button', { name: 'Video call', exact: true }).click()
    await ben.getByRole('alertdialog').getByRole('button', { name: 'Answer' }).click()
    for (const p of [page, ben]) await expect.poll(async () => { const m = await P(p); return !!m.sound && !!m['their picture'] }, { timeout: 30_000 }).toBe(true)
    after?.()
    for (const p of [page, ben]) await p.locator('.call-full').getByRole('button', { name: 'Turn camera off', exact: true }).click()
    await page.waitForTimeout(2000)
    Object.assign(line, { kbit, wait })
    await page.waitForTimeout(8000)
    // On an open line: three shares, each until it is as wide as it was shared.
    if (!kbit) {
      for (let n = 0; n < 3; n++) {
        for (const p of [page, ben]) await clear(p)
        await bar.getByRole('button', { name: 'Share screen', exact: true }).click()
        const full = await expect.poll(async () => !!(await P(ben))['their screen 1920 wide'], { timeout: 15_000 }).toBe(true).then(() => true, () => false)
        const at = (await P(page))['press Share screen'], m = await P(ben)
        note(`${name}: seen`, m['their screen'] - at)
        note(`${name}: full size`, full ? m['their screen 1920 wide'] - at : 15_000)
        await bar.getByRole('button', { name: 'Stop sharing', exact: true }).click()
        await page.waitForTimeout(1500)
      }
    }
    for (const p of [page, ben]) await clear(p)
    await bar.getByRole('button', { name: 'Share screen', exact: true }).click()
    await page.waitForTimeout(500)
    const codec = await page.evaluate(async () => {
      const out: string[] = []
      for (const pc of (window as unknown as { links: RTCPeerConnection[] }).links) if (pc.connectionState !== 'closed') {
        const all = await pc.getStats()
        all.forEach((x) => { if (x.type === 'outbound-rtp' && x.kind === 'video' && x.active) out.push(`${all.get(x.codecId)?.mimeType ?? '?'} ${x.rid ?? ''} ${x.scalabilityMode ?? ''}`) })
      }
      return out.join(', ')
    })
    const said: string[] = []
    const [passed, dropped, from] = [line.passed, line.dropped, Date.now()]
    type Got = { w: number; n: number; b: number; froze: number; lost: number; heard: number; hid: number; t: number }
    const got = () => ben.evaluate(async () => {
      const g = { w: 0, n: 0, b: 0, froze: 0, lost: 0, heard: 0, hid: 0, t: performance.now() }
      for (const pc of (window as unknown as { links: RTCPeerConnection[] }).links) if (pc.connectionState !== 'closed') (await pc.getStats()).forEach((x) => {
        if (x.type !== 'inbound-rtp') return
        g.b += x.bytesReceived; g.lost += x.packetsLost
        // The screen is a wide picture by its shape and size: the camera's is 640 by 480.
        if (x.kind === 'video' && x.frameWidth >= 960) { g.w = x.frameWidth; g.n = x.framesDecoded; g.froze = x.totalFreezesDuration }
        if (x.kind === 'audio') { g.heard += x.totalSamplesReceived; g.hid += x.concealedSamples }
      })
      return g
    }) as Promise<Got>
    let a = await got()
    for (let t = 0; t < 4; t++) {
      await page.waitForTimeout(5000)
      const b = await got()
      said.push(`${b.w}w ${((b.n - a.n) / (b.t - a.t) * 1000).toFixed(1)}/s ${Math.round((b.b - a.b) * 8 / (b.t - a.t))}k voice lost ${Math.round((b.hid - a.hid) / Math.max(1, b.heard - a.heard) * 100)}%`)
      a = b
    }
    if (line.passed === passed) {
      const way = await ways(ben)
      throw new Error(`the relay carried nothing (${here}; for ${[...relays.keys()].join(', ') || 'nobody'}):\n${way}`)
    }
    const at = (await P(page))['press Share screen'], m = await P(ben)
    console.log('WEAK', kbit || 'open', `kbit/s, queue ${wait} ms, ${name} (${codec}): relay passed ${Math.round((line.passed - passed) * 8 / (Date.now() - from))} kbit/s, dropped ${line.dropped - dropped}; seen ${Math.round(m['their screen'] - at)}, full ${Math.round(m['their screen 1920 wide'] - at)}, frozen ${a.froze.toFixed(1)} s |`, said.join(' | '))
    await ben.screenshot({ path: `screenshots/desktop/${process.env.GOLIVE_A ? 'golive-' : ''}weak-${kbit}-${wait}-${name.replace(/ /g, '')}.png` })
    await bar.getByRole('button', { name: 'Leave', exact: true }).click()
    for (const p of [page, ben]) await expect(p.locator('.call-full')).toHaveCount(0)
    await page.waitForTimeout(1500)
  }
}

// lossy is one call while the line loses packets, both ways: a LOST line for
// each share lost, with what each side got in ten seconds of the other's
// voice (made up by the browser, how long it is held back) and picture.
export async function lossy(page: Page, ben: Page, shares: readonly number[]) {
  const got = (p: Page) => p.evaluate(async () => {
    const g = { heard: 0, hid: 0, held: 0, out: 0, fec: 0, nack: 0, w: 0, n: 0, froze: 0, codec: '', sends: '', t: performance.now() }
    for (const pc of (window as unknown as { links: RTCPeerConnection[] }).links) if (pc.connectionState !== 'closed') {
      const all = await pc.getStats()
      all.forEach((x) => {
        if (x.type === 'outbound-rtp' && x.kind === 'audio') g.sends = `${all.get(x.codecId)?.sdpFmtpLine} ${x.targetBitrate}`
        if (x.type !== 'inbound-rtp') return
        if (x.kind === 'audio') { g.heard += x.totalSamplesReceived; g.hid += x.concealedSamples - (x.silentConcealedSamples ?? 0); g.held += x.jitterBufferDelay; g.out += x.jitterBufferEmittedCount; g.fec += x.fecPacketsReceived ?? 0; g.nack += x.nackCount ?? 0; g.codec = `${all.get(x.codecId)?.mimeType} ${all.get(x.codecId)?.sdpFmtpLine}` }
        else if (x.framesDecoded) { g.w = x.frameWidth; g.n += x.framesDecoded; g.froze += x.totalFreezesDuration }
      })
    }
    return g
  })
  for (const share of shares) {
    Object.assign(line, { kbit: 0, lose: share, loseUp: share })
    await page.waitForTimeout(6000)
    const [passed, dropped] = [line.passed, line.dropped]
    const a = await Promise.all([got(ben), got(page)])
    await page.waitForTimeout(10_000)
    const b = await Promise.all([got(ben), got(page)])
    if (line.passed === passed || (share && line.dropped === dropped)) throw new Error('the relay carried or lost nothing')
    const say = b.map((y, i) => {
      const x = a[i], s = (y.t - x.t) / 1000
      return `${i ? 'hears the lossy one' : 'on the lossy line'}: voice made up ${((y.hid - x.hid) / Math.max(1, y.heard - x.heard) * 100).toFixed(1)}%, held ${Math.round((y.held - x.held) / Math.max(1, y.out - x.out) * 1000)} ms, asked again ${y.nack - x.nack}, fec ${y.fec - x.fec}; picture ${y.w}w ${((y.n - x.n) / s).toFixed(1)}/s, frozen ${(y.froze - x.froze).toFixed(1)} s`
    })
    console.log(`LOST ${share * 100}% each way |`, say.join(' | '))
    if (share === shares[0]) console.log('LOST codec', b[0].codec, '| sends', b[0].sends)
  }
  Object.assign(line, { lose: 0, loseUp: 0 })
}

// pictured is why a picture stands still on a line that loses packets: each
// second, what Ben (on that line) sends of his camera, by layer, and what
// Ada gets of it: a PICT line each.
export async function pictured(ada: Page, ben: Page, share: number, seconds: number) {
  const got = (p: Page) => p.evaluate(async () => {
    const out: Record<string, number | string> = {}
    for (const pc of (window as unknown as { links: RTCPeerConnection[] }).links) if (pc.connectionState !== 'closed') (await pc.getStats()).forEach((x) => {
      if (x.kind === 'video' && x.type === 'outbound-rtp') {
        const k = `out ${x.rid ?? ''} `
        Object.assign(out, { [`${k}frames`]: x.framesEncoded, [`${k}keys`]: x.keyFramesEncoded, [`${k}kB`]: Math.round(x.bytesSent / 1000), [`${k}again`]: x.retransmittedPacketsSent, [`${k}nack`]: x.nackCount, [`${k}pli`]: x.pliCount, [`${k}on`]: `${x.active} ${x.frameWidth ?? 0}w ${x.qualityLimitationReason}` })
      }
      if (x.kind === 'video' && x.type === 'inbound-rtp' && x.framesReceived) Object.assign(out, { 'in frames': x.framesDecoded, 'in received': x.framesReceived, 'in keys': x.keyFramesDecoded, 'in dropped': x.framesDropped, 'in lost': x.packetsLost, 'in nack': x.nackCount, 'in pli': x.pliCount, 'in again': x.retransmittedPacketsReceived ?? 0, 'in frozen': Math.round(x.totalFreezesDuration * 10) / 10, 'in w': `${x.frameWidth}w` })
      if (x.type === 'candidate-pair' && x.nominated && x.availableOutgoingBitrate) out['out may'] = `${Math.round(x.availableOutgoingBitrate / 1000)}k`
    })
    return out
  })
  Object.assign(line, { kbit: 0, lose: share, loseUp: share })
  let was = await Promise.all([got(ben), got(ada)])
  for (let i = 1; i <= seconds; i++) {
    await ada.waitForTimeout(1000)
    const now = await Promise.all([got(ben), got(ada)])
    const say = now.map((y, j) => Object.entries(y).filter(([k]) => k.startsWith(j ? 'in' : 'out')).map(([k, v]) => `${k.replace(/^(in|out) /, '')} ${typeof v === 'number' ? Math.round((v - Number(was[j][k] ?? 0)) * 10) / 10 : v}`).join(', '))
    console.log(`PICT ${share * 100}% ${i} | sends ${say[0]} | gets ${say[1]}`)
    was = now
  }
}
