// A Talk call for somebody whose network lets only port 443 out: through
// LiveKit's own TURN over TLS, as the live server has it (deploy/livekit/
// livekit.yaml, "turn"). A LiveKit of this spec's own (the deploy's binary)
// has live's kind of settings: its own TLS certificate, the PROXY header
// asked for, one UDP port, the machine's address and no loopback. In front
// of it a small TCP proxy stands for live's nginx: it writes a PROXY header
// (version 1, nginx's own) and passes the bytes through untouched. Ben's browser is told that
// proxy where LiveKit names turns:<domain>:443, and may use nothing but a
// relay; Ada comes in the usual way. Prints a TURN line of what each got.
//
// LiveKit 1.13.7 gave a caller on IPv6 no relay (their issue 5131).
//
// Unlike live, the machine's address may be a private one, which LiveKit's
// TURN reaches only when allowed (allow_restricted_peer_cidrs).
import { execFileSync, spawn, type ChildProcess } from 'node:child_process'
import { mkdtempSync, readFileSync, writeFileSync } from 'node:fs'
import { createServer, connect, type AddressInfo, type Socket } from 'node:net'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { chromium, expect, test, type Page } from '@playwright/test'
import { chromeArgs, openTalk, person, startWith } from './calls'
import { P, probe, voice } from './calls-probe'
import { isPhone, makeUser, unique } from './helpers'
import { here, ways } from './slowline'

test.skip(!process.env.E2E_CALLS_PORT, 'E2E_CALLS=1 runs the calls (a real LiveKit)')

const root = new URL('../..', import.meta.url).pathname
const domain = 'calls-turn.hearth.invalid'
const [signal, tcp, udp, tls] = [27905, 27906, 27907, 27908]
let livekit: ChildProcess, version = ''

test.beforeAll(async ({ baseURL }) => {
  const server = join(root, execFileSync(join(root, 'scripts/fetch-livekit.sh'), { encoding: 'utf8' }).trim())
  version = execFileSync(server, ['--version'], { encoding: 'utf8' }).trim()
  // The deploy's codecs, as the test server has them.
  const codecs = /enabled_codecs: .*/.exec(readFileSync(join(root, 'scripts/e2e-server.sh'), 'utf8'))![0]
  const dir = mkdtempSync(join(process.env.TMPDIR ?? tmpdir(), 'turn-'))
  execFileSync('openssl', ['req', '-x509', '-newkey', 'ec', '-pkeyopt', 'ec_paramgen_curve:prime256v1', '-nodes', '-days', '2', '-subj', `/CN=${domain}`,
    '-addext', `subjectAltName=DNS:${domain},IP:${here}`, '-keyout', join(dir, 'key.pem'), '-out', join(dir, 'crt.pem')], { stdio: 'pipe' })
  writeFileSync(join(dir, 'livekit.yaml'), `port: ${signal}
bind_addresses: ["127.0.0.1"]
rtc:
  tcp_port: ${tcp}
  udp_port: ${udp}
  use_external_ip: false
  node_ip: ${here}
  enable_loopback_candidate: false
  ips:
    includes: ["${here}/32"]
  congestion_control: {enabled: true, allow_pause: true}
turn:
  enabled: true
  domain: ${domain}
  tls_port: ${tls}
  cert_file: ${dir}/crt.pem
  key_file: ${dir}/key.pem
  proxy_protocol: true
  relay_range_start: 50801
  relay_range_end: 51000
  allow_restricted_peer_cidrs: ["${here}/32"]
keys:
  e2e-calls: ${process.env.E2E_CALLS_SECRET}
webhook:
  api_key: e2e-calls
  urls: ["${baseURL}/api/v1/talk/calls/hook"]
room:
  empty_timeout: 10
  departure_timeout: 5
  ${codecs}
logging: {level: warn}
`)
  livekit = spawn(server, ['--config', join(dir, 'livekit.yaml')], { stdio: 'inherit' })
  await expect.poll(() => fetch(`http://127.0.0.1:${signal}/`).then((r) => r.ok, () => false), { timeout: 20_000 }).toBe(true)
})
test.afterAll(() => { livekit?.kill() })

// proxy is live's way in: each connection begins with a PROXY header, which
// says the caller came over IPv4 or IPv6; then the bytes as they are.
async function proxy(family: 4 | 6) {
  const open = new Set<Socket>()
  const passed = { up: 0, down: 0, connections: 0 }
  const server = createServer((from) => {
    passed.connections++
    const to = connect(tls, '127.0.0.1')
    to.write(family === 4 ? `PROXY TCP4 203.0.113.7 203.0.113.1 ${from.remotePort} 443\r\n` : `PROXY TCP6 2001:db8::7 2001:db8::1 ${from.remotePort} 443\r\n`)
    from.on('data', (b) => { passed.up += b.length })
    to.on('data', (b) => { passed.down += b.length })
    from.pipe(to).pipe(from)
    for (const [s, other] of [[from, to], [to, from]]) {
      open.add(s)
      s.setNoDelay(true)
      s.on('error', () => {})
      s.on('close', () => { open.delete(s); other.destroy() })
    }
  })
  await new Promise<void>((r) => { server.listen(0, here, r) })
  return { passed, port: (server.address() as AddressInfo).port, shut: () => { server.close(); open.forEach((s) => s.destroy()) } }
}

// point sends a page's calls to this spec's LiveKit and, given an address
// for TURN, leaves it no other way than that; told is what LiveKit named.
function point({ signal, turn }: { signal: number; turn?: string }) {
  const WS = window.WebSocket
  window.WebSocket = class extends WS {
    constructor(u: string | URL, p?: string | string[]) {
      const to = new URL(u, location.href)
      if (to.pathname.startsWith('/rtc')) to.port = String(signal)
      super(to, p)
    }
  }
  if (!turn) return
  const told: string[] = (window as unknown as { told: string[] }).told = []
  const only = (c?: RTCConfiguration): RTCConfiguration => ({ ...c, iceTransportPolicy: 'relay', iceServers: (c?.iceServers ?? []).flatMap((s) => {
    const urls = [s.urls].flat()
    told.push(...urls)
    return urls.some((u) => u.startsWith('turns:')) ? [{ ...s, urls: turn }] : []
  }) })
  const PC = window.RTCPeerConnection, conf = PC.prototype.setConfiguration
  PC.prototype.setConfiguration = function (this: RTCPeerConnection, c?: RTCConfiguration) { return conf.call(this, only(c)) }
  window.RTCPeerConnection = class extends PC { constructor(c?: RTCConfiguration) { super(only(c)) } }
}

// got is what a page has received so far: pictures decoded, seconds of
// sound that came (not what the browser made up), and the ways in use.
const got = (p: Page) => p.evaluate(async () => {
  const g = { frames: 0, sound: 0, ways: [] as { type: string; relayProtocol?: string; url?: string; to: string; sent: number; received: number }[] }
  for (const pc of (window as unknown as { links: RTCPeerConnection[] }).links) {
    if (pc.connectionState === 'closed') continue
    const all = await pc.getStats()
    all.forEach((x) => {
      // LiveKit fills a stopped track with pictures of 8 by 8.
      if (x.type === 'inbound-rtp' && x.kind === 'video' && x.frameWidth > 8) g.frames += x.framesDecoded
      if (x.type === 'inbound-rtp' && x.kind === 'audio' && x.totalSamplesReceived) g.sound += x.totalSamplesDuration * (1 - x.concealedSamples / x.totalSamplesReceived)
      const pair = x.type === 'transport' && all.get(x.selectedCandidatePairId)
      if (!pair) return
      const l = all.get(pair.localCandidateId), r = all.get(pair.remoteCandidateId)
      g.ways.push({ type: l.candidateType, relayProtocol: l.relayProtocol, url: l.url, to: `${r.protocol} ${r.address}:${r.port}`, sent: pair.bytesSent, received: pair.bytesReceived })
    })
  }
  return g
})

for (const family of [4, 6] as const) test(`calls: through TURN over TLS behind a proxy, the caller on IPv${family}`, async ({ baseURL }, info) => {
  test.skip(isPhone(info), 'the way in does not depend on the width')
  test.setTimeout(150_000)
  const front = await proxy(family)
  // The browser's TURN client checks the certificate, which is self-signed here.
  const chrome = await chromium.launch({ args: [...chromeArgs, `--use-file-for-fake-audio-capture=${voice()}`, '--ignore-certificate-errors'] })
  try {
    const a = unique(info, 'ta'), b = unique(info, 'tb')
    await makeUser(baseURL!, a, { displayName: `Ada ${a}` })
    await makeUser(baseURL!, b, { displayName: `Ben ${b}` })
    // bypassCSP: Hearth's page may reach only the test server's LiveKit.
    const use = { ...info.project.use, permissions: ['camera', 'microphone'], bypassCSP: true }
    const ada = await person(chrome, baseURL!, a, use), ben = await person(chrome, baseURL!, b, use)
    await ada.ctx.addInitScript(point, { signal })
    await ben.ctx.addInitScript(point, { signal, turn: `turns:${here}:${front.port}?transport=tcp` })
    for (const { ctx } of [ada, ben]) {
      await ctx.addInitScript(() => { (window as unknown as { traced: boolean }).traced = true })
      await ctx.addInitScript(probe)
    }
    await openTalk(ben.page)
    await openTalk(ada.page)
    await startWith(ada.page, b, `Ben ${b}`)
    await ada.page.getByRole('button', { name: 'Video call', exact: true }).click()
    await ben.page.getByRole('alertdialog').getByRole('button', { name: 'Answer' }).click()
    const both = [ada.page, ben.page]
    for (const page of both) await expect.poll(async () => { const m = await P(page); return !!m.sound && !!m['their picture'] }, { timeout: 25_000 }).toBe(true).catch(async (e) => {
      console.log(`TURN ${version} IPv${family}: no call; proxy ${JSON.stringify(front.passed)}\nAda\n${await ways(ada.page)}\nBen\n${await ways(ben.page)}`)
      throw e
    })

    // Ten seconds of the call, each way.
    const look = async () => ({ at: Date.now(), ...front.passed, ada: await got(ada.page), ben: await got(ben.page) })
    const sum = (l: { sent: number; received: number }[], k: 'sent' | 'received') => l.reduce((n, w) => n + w[k], 0)
    const between = (x: Awaited<ReturnType<typeof look>>, y: typeof x) => ({
      seconds: (y.at - x.at) / 1000, proxyUp: y.up - x.up, proxyDown: y.down - x.down,
      benSent: sum(y.ben.ways, 'sent') - sum(x.ben.ways, 'sent'), benReceived: sum(y.ben.ways, 'received') - sum(x.ben.ways, 'received'),
      adaFrames: y.ada.frames - x.ada.frames, adaSound: y.ada.sound - x.ada.sound, benFrames: y.ben.frames - x.ben.frames, benSound: y.ben.sound - x.ben.sound,
    })
    await ada.page.waitForTimeout(2000)
    const from = await look()
    await ada.page.waitForTimeout(10_000)
    const to = await look(), call = between(from, to)
    const told = await ben.page.evaluate(() => [...new Set((window as unknown as { told: string[] }).told)])
    console.log(`TURN ${version} IPv${family}: told ${told}; Ben ${JSON.stringify(to.ben.ways)}; Ada ${JSON.stringify(to.ada.ways)}; ${front.passed.connections} connections; call ${JSON.stringify(call)}`)
    expect(told).toContain(`turns:${domain}:443?transport=tcp`)
    expect(to.ben.ways.length).toBeGreaterThan(0)
    for (const w of to.ben.ways) expect(w).toMatchObject({ type: 'relay', relayProtocol: 'tls', to: `udp ${here}:${udp}` })
    for (const got of [call.adaFrames, call.benFrames]) expect(got).toBeGreaterThan(50)
    for (const got of [call.adaSound, call.benSound]) expect(got).toBeGreaterThan(8)
    // All that Ben's call carried went by the proxy.
    expect(call.benSent).toBeGreaterThan(100_000)
    expect(call.benReceived).toBeGreaterThan(100_000)
    expect(call.proxyUp).toBeGreaterThan(call.benSent * 0.9)
    expect(call.proxyDown).toBeGreaterThan(call.benReceived * 0.9)

    // And nothing comes another way: with the proxy shut both go silent.
    front.shut()
    await ada.page.waitForTimeout(3000)
    const shut = await look()
    await ada.page.waitForTimeout(5000)
    const after = between(shut, await look())
    console.log(`TURN ${version} IPv${family}: proxy shut ${JSON.stringify(after)}`)
    for (const got of [after.adaFrames, after.benFrames]) expect(got).toBeLessThan(3)
    for (const got of [after.adaSound, after.benSound]) expect(got).toBeLessThan(0.5)
  } finally {
    await chrome.close()
    front.shut()
  }
})
