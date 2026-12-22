// The page of the Safari check (group-call.spec.ts): the web app's own
// call (screens/talk/call: live.ts, its encryption worker and LiveView)
// with no server behind it. The spec hands it a LiveKit token and the
// call's key, which Hearth's server and Talk's worker give in the app.
import { useState } from 'react'
import { createRoot } from 'react-dom/client'
import * as live from '../src/screens/talk/call/live'
import LiveView from '../src/screens/talk/call/LiveView'
import '../src/styles.css'

type Joining = Awaited<ReturnType<live.Way['join']>>['j']

// The call's keys by their notice's seq, as Talk's worker hands them out.
const keys = new Map<number, { key: CryptoKey; n: number }>()
async function addKey(seq: number, raw: number[], n: number) {
  keys.set(seq, { key: await crypto.subtle.importKey('raw', new Uint8Array(raw), 'HKDF', false, ['deriveBits', 'deriveKey']), n })
}
const callOf = (keySeq: number) => ({ id: 1, room: 1, startSeq: 1, keySeq, video: true, startedAt: new Date().toISOString() }) as unknown as Joining['call']

let show: (on: boolean) => void = () => {}
function Page() {
  const [on, setOn] = useState(false)
  show = setOn
  return on ? <LiveView full /> : null
}
createRoot(document.getElementById('root')!).render(<Page />)

type Room = NonNullable<ReturnType<typeof live.lkRoom>>

const harness = {
  can: () => ({ transform: 'RTCRtpScriptTransform' in window, peer: 'RTCPeerConnection' in window, agent: navigator.userAgent }),
  // enter joins; note says why it could not.
  async enter(a: { url: string; token: string; key: number[] }) {
    await addKey(1, a.key, 0)
    const talk = { roomOf: () => undefined, callKey: async (_: number, seq: number) => keys.get(seq)!, hasCallEnded: () => false } as unknown as live.Talk
    await live.enterBy(1, true, {
      title: 'Group', direct: false, mini: false, resume: 'chat:1', noAnswer: 60_000, talk,
      join: async () => ({ j: { url: a.url, token: a.token, call: callOf(1) } as Joining, key: () => talk.callKey(1, 1) }),
      leave: () => {},
      layer: (p) => { if (p.live !== undefined) show(p.live) },
    })
    const l = live.getLive()
    return { phase: l?.phase, note: l?.note, mic: l?.mic, camera: l?.camera }
  },
  // move is the call's next key, as its notice brings it.
  async move(a: { key: number[]; seq: number; n: number }) {
    await addKey(a.seq, a.key, a.n)
    await live.onEvent({ t: 'call', room: 1, call: callOf(a.seq) } as Parameters<typeof live.onEvent>[0])
    return live.getLive()?.call?.keySeq
  },
  // sees is what this page lists, draws and has decoded of everyone.
  async sees() {
    const room = live.lkRoom() as Room | null
    const l = live.getLive()
    const others: Record<string, { frames: number; sound: number; tracks: string[] }> = {}
    for (const p of room?.remoteParticipants.values() ?? []) {
      const got = (others[p.identity] = { frames: 0, sound: 0, tracks: [] as string[] })
      for (const pub of p.trackPublications.values()) {
        got.tracks.push(`${pub.source}${pub.isSubscribed ? '' : ' (not subscribed)'}${pub.isMuted ? ' (muted)' : ''}`)
        ;(await pub.track?.getRTCStatsReport())?.forEach((s: { type: string; framesDecoded?: number; totalAudioEnergy?: number }) => {
          if (s.type !== 'inbound-rtp') return
          got.frames += s.framesDecoded ?? 0
          got.sound += s.totalAudioEnergy ?? 0
        })
      }
    }
    return {
      tiles: [...document.querySelectorAll<HTMLElement>('.call-tile[data-identity]:not([data-screen])')].map((e) => e.dataset.identity!).sort(),
      videos: [...document.querySelectorAll<HTMLVideoElement>('.call-tile video')].filter((v) => v.videoWidth > 0).length,
      phase: l?.phase, note: l?.note, encrypted: l?.encrypted, muteAudio: l?.muteAudio, others,
    }
  },
}
;(globalThis as unknown as { harness: typeof harness }).harness = harness
