// What the call timing specs share (calls-speed.spec.ts on a test machine,
// golive/calls-speed.spec.ts on a running Hearth): the stand-in voice, the
// probe that takes the times inside the pages, and the medians.
import { mkdtempSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import type { Page } from '@playwright/test'

// voice is what the stand-in microphone says: a tone that changes ten
// times a second, never silent, so first sound waits for no beep and the
// noise suppression does not take it for a hum.
export function voice(): string {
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

// The probe runs in each page from its start. marks are the moments seen
// since the last clear, by name, the first time each, on the wall clock.
type Probe = { marks: Record<string, number>; clear(): void; loud: number; when(what: string, arg?: string): Promise<number> }
export function probe() {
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
      const stream = canvas.captureStream(25)
      const t = setInterval(() => (stream.getVideoTracks()[0].readyState === 'live' ? draw() : clearInterval(t)), 40)
      return stream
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
      // The steps of the connection, for a trace of it (golive/calls-trace.spec.ts).
      if (!(window as unknown as { traced?: boolean }).traced) return
      ;((window as unknown as { links?: RTCPeerConnection[] }).links ??= []).push(this)
      this.addEventListener('track', (e) => mark(`${name} ${e.track.kind} track came`))
      this.addEventListener('iceconnectionstatechange', () => mark(`${name} ice ${this.iceConnectionState}`))
      for (const fn of ['setLocalDescription', 'setRemoteDescription', 'addIceCandidate'] as const) {
        const was = (this[fn] as (...a: unknown[]) => Promise<void>).bind(this)
        ;(this as unknown as Record<string, unknown>)[fn] = (...a: unknown[]) => {
          mark(`${name} ${fn}`)
          return was(...a).then((v) => { mark(`${name} ${fn} done`); return v })
        }
      }
      const poll = setInterval(() => {
        if (this.connectionState === 'closed') return clearInterval(poll)
        const t = this.sctp?.transport ?? this.getTransceivers()[0]?.sender.transport ?? this.getTransceivers()[0]?.receiver.transport
        if (t) mark(`${name} dtls ${t.state}`)
        if (t?.state === 'connected') clearInterval(poll)
      }, 5)
    }
  }
  const WS = window.WebSocket
  window.WebSocket = class extends WS {
    constructor(u: string | URL, pr?: string | string[]) {
      super(u, pr)
      if (!/\/rtc/.test(String(u))) return
      mark('signal asked')
      this.addEventListener('open', () => mark('signal open'))
      this.addEventListener('message', () => mark('signal first word'))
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
        // A shared screen is followed on to its full size: sizes are marked.
        if (tile.dataset.screen && m.width > 8) mark(`${name} ${m.width} wide`)
        if (m.width <= 8 || (tile.dataset.screen && m.width < 1920 && now() - p.marks[name] < 20_000)) v.requestVideoFrameCallback(frame)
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
// watchVideo marks, for a trace, when a picture not there before is first
// encoded and sent, or received and decoded, with its size (needs traced).
export const watchVideo = (page: Page) => page.evaluate(async () => {
  const w = window as unknown as { links: RTCPeerConnection[]; probe: Probe }
  const marks = w.probe.marks
  type S = { type: string; kind?: string; id: string; rid?: string; frameWidth?: number; framesEncoded?: number; packetsSent?: number; framesReceived?: number; framesDecoded?: number; packetsReceived?: number }
  const all = async () => {
    const out: S[] = []
    for (const pc of w.links) if (pc.connectionState !== 'closed') (await pc.getStats()).forEach((x: S) => { if (/^(in|out)bound-rtp$/.test(x.type) && x.kind === 'video') out.push(x) })
    return out
  }
  const old = new Set((await all()).filter((x) => x.packetsSent || x.packetsReceived).map((x) => x.id))
  const until = performance.now() + 4000
  void (async () => {
    while (performance.now() < until) {
      const at = performance.timeOrigin + performance.now()
      for (const x of await all()) {
        if (old.has(x.id)) continue
        for (const k of ['framesEncoded', 'packetsSent', 'packetsReceived', 'framesReceived', 'framesDecoded'] as const) if (x[k]) marks[`first ${k}${x.rid ? ' ' + x.rid : ''}`] ??= at
      }
      await new Promise((d) => setTimeout(d, 10))
    }
  })()
})
export const P = (page: Page) => page.evaluate(() => (window as unknown as { probe: Probe }).probe.marks)
export const when = (page: Page, what: string, arg = '') => page.evaluate(([w, a]) => (window as unknown as { probe: Probe }).probe.when(w, a), [what, arg])
export const clear = (page: Page) => page.evaluate(() => (window as unknown as { probe: Probe }).probe.clear())
export const myId = (page: Page) => page.evaluate(() => (window as unknown as { hearthCall: { localParticipant: { identity: string } } }).hearthCall.localParticipant.identity)

const all: Record<string, number[]> = {}
export const note = (what: string, ms: number) => { (all[what] ??= []).push(Math.round(ms)) }
export function report(round: string) {
  for (const [what, l] of Object.entries(all)) {
    const s = [...l].sort((a, b) => a - b)
    console.log('SPEED', round, what.padEnd(46), `${s[Math.floor((s.length - 1) / 2)]}`.padStart(6), `(${s[0]} to ${s.at(-1)}, ${s.length})`)
    delete all[what]
  }
}
