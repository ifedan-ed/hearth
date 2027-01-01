// The calls of a stand-in for another server (other-server.ts,
// encrypted-server.ts) that carries its chats' calls (internal/talk
// farcalls.go): through the test's own LiveKit, at an address a page
// reaches only by carry. There Ana is 501 and whoever is here 502.
import type { Browser, Page } from '@playwright/test'
import { outside, token } from './calls'

export type Act = { do: string; call?: number; seq?: number; video?: boolean; page?: boolean }

export const CALLS = 'wss://calls.example.org'

export function callHost() {
  const state = { on: false, acts: [] as string[], now: undefined as undefined | { call: number; startSeq: number; keySeq: number; video: boolean; startedAt: string; answeredAt?: string; endedAt?: string; people: string[]; joined: string[] } }
  const room = () => `far-call-${state.now!.call}`
  return {
    state, room,
    told: () => (state.on ? { calls: CALLS, call: state.now && { ...state.now, at: new Date().toISOString() } } : {}),
    // act does what somebody asks for, and gives their token.
    act: (from: string, a: Act) => {
      state.acts.push(a.page ? 'page' : a.do)
      const at = new Date().toISOString()
      if (a.do === 'start') {
        state.now = { call: Math.floor(Math.random() * 1e9) + 1, startSeq: a.seq!, keySeq: a.seq!, video: !!a.video, startedAt: at, people: [from], joined: [from] }
      } else if (a.do === 'join') {
        const c = state.now!
        if (c.people[0] !== from) c.answeredAt ??= at
        for (const l of [c.people, c.joined]) if (!l.includes(from)) l.push(from)
      } else if (a.do !== 'state') Object.assign(state.now!, { endedAt: at, people: [] })
      return ['start', 'join'].includes(a.do) && !from.startsWith('ana@') ? token(room(), '502', true) : undefined
    },
  }
}

// carry takes what a page says to the calls' address to the test's LiveKit.
export async function carry(page: Page) {
  await page.routeWebSocket((u) => u.href.startsWith(CALLS), (ws) => {
    const to = new WebSocket(ws.url().replace(CALLS, `ws://127.0.0.1:${process.env.E2E_CALLS_PORT}`))
    to.binaryType = 'arraybuffer'
    const waiting: Array<string | Buffer> = []
    const send = (m: string | Buffer) => to.send(typeof m === 'string' ? m : new Uint8Array(m))
    ws.onMessage((m) => (to.readyState === WebSocket.OPEN ? send(m) : void waiting.push(m)))
    to.onopen = () => waiting.splice(0).forEach(send)
    to.onmessage = (e) => ws.send(typeof e.data === 'string' ? e.data : Buffer.from(e.data as ArrayBuffer))
    to.onclose = () => void ws.close()
    ws.onClose(() => to.close())
  })
}

// goIn has Ana in the call with its key as LiveKit's phone libraries take
// it (docs/talk-format.md, "Calls"), her camera and microphone on: what she
// sees, hears and reads she has opened, not only been sent. frames counts
// the pictures of the other she sees in a second, sound is the energy of
// what she hears in one, read what has come over the data channel, by
// topic, and send sends there.
export async function goIn(chrome: Browser, room: string, key: string) {
  const { ctx, page } = await outside(chrome)
  await page.evaluate(async ({ url, tok, key }) => {
    const LK = (window as unknown as { LivekitClient: typeof import('livekit-client') }).LivekitClient
    const keys = new LK.ExternalE2EEKeyProvider()
    const raw = Uint8Array.from(atob(key), (c) => c.charCodeAt(0))
    ;(keys as unknown as { onSetEncryptionKey(k: CryptoKey): void }).onSetEncryptionKey(await crypto.subtle.importKey('raw', raw, 'PBKDF2', false, ['deriveBits', 'deriveKey']))
    const room = new LK.Room({ encryption: { keyProvider: keys, worker: (window as unknown as { e2eeWorker(): Worker }).e2eeWorker() } })
    const v = document.createElement('video')
    v.muted = true
    document.body.append(v)
    const read: string[] = []
    Object.assign(window, { ana: { room, read } })
    room.on(LK.RoomEvent.TrackSubscribed, (t) => void (t.kind === 'video' ? t.attach(v) : t.attach()))
    room.on(LK.RoomEvent.DataReceived, (b, _p, _k, topic) => void read.push(`${topic} ${new TextDecoder().decode(b)}`))
    await room.setE2EEEnabled(true)
    await room.connect(url, tok)
    await room.localParticipant.enableCameraAndMicrophone()
  }, { url: `ws://127.0.0.1:${process.env.E2E_CALLS_PORT}`, tok: token(room, '501', true), key })
  type Ana = { ana: { room: import('livekit-client').Room; read: string[] } }
  return {
    close: () => ctx.close(),
    read: () => page.evaluate(() => (window as unknown as Ana).ana.read),
    send: (topic: string, text: string) => page.evaluate(({ topic, text }) =>
      (window as unknown as Ana).ana.room.localParticipant.publishData(new TextEncoder().encode(text), { reliable: true, topic }), { topic, text }),
    sound: () => page.evaluate(async () => {
      const energy = async () => {
        let sum = 0
        for (const p of (window as unknown as Ana).ana.room.remoteParticipants.values()) for (const t of p.audioTrackPublications.values()) (await t.track?.getRTCStatsReport())?.forEach((x) => { sum += x.type === 'inbound-rtp' ? x.totalAudioEnergy ?? 0 : 0 })
        return sum
      }
      const was = await energy()
      await new Promise((r) => setTimeout(r, 1000))
      return await energy() - was
    }),
    frames: () => page.evaluate(async () => {
      const v = document.querySelector('video')!
      let n = 0
      const count = (_: number, m: { width: number }) => {
        if (m.width > 8) n++
        v.requestVideoFrameCallback(count)
      }
      v.requestVideoFrameCallback(count)
      await new Promise((r) => setTimeout(r, 1000))
      return n
    }),
  }
}
