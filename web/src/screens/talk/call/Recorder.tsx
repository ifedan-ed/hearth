// The page LiveKit's recorder records a call from (/recorder,
// Boot.public.recorder; internal/talk recording.go): the call as the
// speaker view shows it, the one speaking or sharing large, and everyone's
// sound, with no controls. The recorder opens it in its own browser with a
// token it made for the call's room, in which nobody sees it; the page
// asks Hearth with that token for the call and, for a chat's, the media
// key, which LiveKit's recorder has no other way to use.
//
// It tells the recorder when to begin and to end by the two words it
// listens for on the console.
import { useEffect, useRef, useState, useSyncExternalStore } from 'react'
import { api, type Schemas } from '../../../api/client'
import type { TalkEvent } from '../store'

type RecorderCall = Schemas['TalkRecorderCall']
type LiveModule = typeof import('./live')
type Parts = { live: LiveModule; Stage: typeof import('./LiveView').Stage }

// KEY: Hearth's word that the call has a new key (talk keyTopic).
const KEY = 'hearth.key'

const token = new URLSearchParams(location.search).get('token') ?? ''
const ask = () => api<RecorderCall>('POST', '/talk/recorder', { token })

// mediaKey is the call's key as LiveKit's createKeyMaterialFromBuffer makes
// it (callcrypt.ts does the same for people's devices).
async function mediaKey(c: RecorderCall) {
  const raw = Uint8Array.from(atob(c.key!), (x) => x.charCodeAt(0))
  return { key: await crypto.subtle.importKey('raw', raw, 'HKDF', false, ['deriveBits', 'deriveKey']), n: c.n }
}

// wayIn joins the call as live.ts joins any, with no devices.
function wayIn(first: RecorderCall): Parameters<LiveModule['enterBy']>[2] {
  let next: RecorderCall | null = first
  const talk = { roomOf: () => undefined, hasCallEnded: () => false, applyCall: () => {}, callKey: async () => mediaKey(await ask()) }
  return {
    title: '', direct: false, mini: false, resume: 'recorder', noAnswer: 0, layer: () => {}, leave: () => {},
    start: { mic: false, camera: false, tracks: [] },
    ...(first.key ? { talk: talk as unknown as import('./live').Talk } : {}),
    async join() {
      const c = next ?? await ask()
      next = null
      return { j: { call: c.call, url: c.url, token }, key: c.key ? () => mediaKey(c) : null }
    },
  }
}

export default function Recorder() {
  const [parts, setParts] = useState<Parts | null>(null)
  useEffect(() => {
    void Promise.all([import('./live'), import('./LiveView'), ask()]).then(([live, view, call]) => {
      live.onData(KEY, () => void ask().then((c) => live.onEvent({ call: c.call } as TalkEvent)))
      setParts({ live, Stage: view.Stage })
      void live.enterBy(0, false, wayIn(call))
    })
  }, [])
  return parts && <Recorded {...parts} />
}

function Recorded({ live, Stage }: Parts) {
  const l = useSyncExternalStore(live.subscribe, live.getLive)
  const phase = l?.phase
  const began = useRef(false)
  useEffect(() => {
    if (phase === 'in' && !began.current) {
      began.current = true
      console.log('START_RECORDING')
    }
    // Over, or gone at once (live.ts closes a call that ends without a
    // word to say).
    if (phase === 'over' || (!phase && began.current)) console.log('END_RECORDING')
  }, [phase])
  // Everyone's sound: each track in an element of its own.
  useEffect(() => {
    for (const p of live.lkRoom()?.remoteParticipants.values() ?? []) {
      for (const pub of p.audioTrackPublications.values()) if (pub.track && !pub.track.attachedElements.length) pub.track.attach()
    }
  }, [live, l?.version])
  return (
    <div className="call-full">
      <Stage tiles={live.tiles().filter((t) => !t.p.isLocal)} grid={false} />
    </div>
  )
}
