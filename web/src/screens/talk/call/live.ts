// The call itself (docs/plans/talk.md, section 6): one LiveKit room per
// call, with frame encryption keyed from the call's notice in the chat.
//
// The key: the caller's device makes it and seals it into a notice in the
// room (store.sendCallNotice, the worker's callSeal); every member's
// device opens it like any message, and the worker hands this page only
// a CryptoKey that cannot be exported (callKey), which CallKeys gives to
// LiveKit's frame encryption worker (e2ee.ts). LiveKit relays frames it
// cannot decode; what it sees is who is in the call and who is muted.
// When someone is taken out of the chat during the call, LiveKit drops
// them (the server asks it) and the member in the call with the lowest
// id seals a new key in the room's next key generation, which the one
// taken out cannot open; everyone moves to it (KeySeq), keeping the old
// one in LiveKit's ring for frames already on the way.
//
// This module is the chunk with LiveKit's client: fetched only to start
// or answer a call.
import {
  BaseKeyProvider, ConnectionState, isE2EESupported, LocalVideoTrack, Room, RoomEvent, Track, VideoPresets,
  type Participant, type RemoteParticipant,
} from 'livekit-client'
import { api, ApiError, csrfToken, type Schemas } from '../../../api/client'
import { currentBoot } from '../../../lib/boot'
import * as talk from '../store'
import type { Call, TalkEvent } from '../store'
import { RING_FOR, setState as setLayer } from './index'
import { e2eeWorker } from './e2ee'

type Joining = Schemas['TalkJoining']

// CallKeys gives LiveKit the call's keys as the worker made them (not
// extractable), in one ring shared by everyone in the call.
class CallKeys extends BaseKeyProvider {
  constructor() {
    // No ratcheting: every key comes from a notice, never derived here.
    super({ sharedKey: true, ratchetWindowSize: 0 })
  }
  set(key: CryptoKey, n: number) {
    this.onSetEncryptionKey(key, undefined, n)
  }
}

// Phase: connecting (keys, the token, LiveKit), in the call, or over (a
// moment to say why, then gone).
export type Phase = 'connecting' | 'in' | 'over'

export type Live = {
  phase: Phase
  room: number
  call?: Call
  video: boolean
  // note: why it is over, or what failed ("No answer", "Declined").
  note?: string
  // encrypted: LiveKit says our frames are encrypted.
  encrypted: boolean
  mic: boolean
  camera: boolean
  screen: boolean
  hand: boolean
  // grid: every tile the same size; otherwise the one speaking is large.
  grid: boolean
  // facing: the camera on a phone, front ("user") or back.
  facing: 'user' | 'environment'
  since: number
  version: number
}

let live: Live | null = null
let lk: Room | null = null
let keys: CallKeys | null = null
let keyIndex = 0
let keySeq = 0
let noAnswer: ReturnType<typeof setTimeout> | undefined
// alone: in a direct chat's call, the other person left (their network,
// most likely); the call ends if they are not back in GONE_FOR.
let alone: ReturnType<typeof setTimeout> | undefined
const GONE_FOR = 10_000
const listeners = new Set<() => void>()

export const getLive = () => live
export const lkRoom = () => lk

export function subscribe(l: () => void) {
  listeners.add(l)
  return () => {
    listeners.delete(l)
  }
}

function set(p: Partial<Live>) {
  if (!live) return
  live = { ...live, ...p, version: live.version + 1 }
  for (const l of listeners) l()
}

// redraw is LiveKit saying something changed (someone came, a track, who
// is speaking).
const redraw = () => set({})

const me = () => currentBoot()?.user?.id ?? 0

// enter starts a call in a room (no call given: start one, or join the one
// going on there) or answers one.
export async function enter(o: { room: number; video: boolean; call?: Call }) {
  if (live && live.phase !== 'over') {
    if (live.room === o.room) return setLayer({ full: true })
    await hangUp()
  }
  live = { phase: 'connecting', room: o.room, video: o.video, encrypted: false, mic: true, camera: o.video, screen: false, hand: false,
    grid: false, facing: 'user', since: Date.now(), version: 0 }
  if (o.call) setLayer({ inCall: o.call.id })
  setLayer({ live: true, full: true })
  redraw()
  try {
    if (!isE2EESupported()) throw new Error('This browser cannot join encrypted calls')
    let j: Joining
    let key: { key: CryptoKey; n: number }
    if (o.call) {
      j = await api<Joining>('POST', `/talk/rooms/${o.room}/calls/${o.call.id}/join`)
      key = await talk.callKey(o.room, j.call.keySeq)
    } else {
      const notice = await talk.sendCallNotice(o.room, 0, { notice: 'call', video: o.video })
      j = await api<Joining>('POST', `/talk/rooms/${o.room}/calls`, { seq: notice.seq, video: o.video })
      // Someone started one at the same moment: theirs is joined, with its key.
      key = j.call.startSeq === notice.seq ? await talk.callKey(o.room, notice.seq, notice.client) : await talk.callKey(o.room, j.call.keySeq)
    }
    if (!live || live.room !== o.room) return
    set({ call: j.call })
    setLayer({ inCall: j.call.id })
    await connect(j, key)
  } catch (e) {
    await end(e instanceof ApiError || e instanceof Error ? e.message : 'The call could not start')
  }
}

async function connect(j: Joining, key: { key: CryptoKey; n: number }) {
  keys = new CallKeys()
  keys.set(key.key, key.n)
  keyIndex = key.n
  keySeq = j.call.keySeq
  const room = new Room({
    adaptiveStream: true, dynacast: true,
    videoCaptureDefaults: { resolution: VideoPresets.h720.resolution, facingMode: 'user' },
    audioCaptureDefaults: { echoCancellation: true, noiseSuppression: true, autoGainControl: true },
    encryption: { keyProvider: keys, worker: e2eeWorker() },
  })
  lk = room
  for (const e of [RoomEvent.ParticipantConnected, RoomEvent.ParticipantDisconnected, RoomEvent.TrackSubscribed, RoomEvent.TrackUnsubscribed,
    RoomEvent.TrackMuted, RoomEvent.TrackUnmuted, RoomEvent.ActiveSpeakersChanged, RoomEvent.LocalTrackPublished, RoomEvent.LocalTrackUnpublished,
    RoomEvent.ParticipantAttributesChanged, RoomEvent.ConnectionStateChanged, RoomEvent.TrackSubscriptionStatusChanged]) room.on(e, redraw)
  room.on(RoomEvent.ParticipantEncryptionStatusChanged, (on: boolean, p?: Participant) => {
    if (!p || p === room.localParticipant) set({ encrypted: on })
  })
  room.on(RoomEvent.ParticipantConnected, () => {
    clearTimeout(noAnswer)
    clearTimeout(alone)
  })
  // A direct chat's call is two people: when the other is gone and not
  // back soon, it is over here too (hanging up on their side ends it on
  // the server, and that event comes first; this is for a lost network).
  room.on(RoomEvent.ParticipantDisconnected, () => {
    if (lk !== room || room.remoteParticipants.size > 0 || talk.roomOf(j.call.room)?.kind !== 'direct') return
    clearTimeout(alone)
    alone = setTimeout(() => {
      if (lk === room && room.remoteParticipants.size === 0) void end('')
    }, GONE_FOR)
  })
  room.on(RoomEvent.Disconnected, () => void end(live?.phase === 'in' ? '' : 'The call ended'))
  await room.setE2EEEnabled(true)
  // The page closing or going away mid-call hangs up too, by a request
  // that outlives the page (LiveKit would notice only later).
  addEventListener('pagehide', leaveOnHide)
  await room.connect(j.url, j.token)
  // A browser may hold sound back until a press; this runs within the
  // press that started or answered the call.
  await room.startAudio().catch(() => {})
  set({ phase: 'in', since: Date.now() })
  await room.localParticipant.setMicrophoneEnabled(true).catch(() => set({ mic: false }))
  if (live?.video) await room.localParticipant.setCameraEnabled(true).catch(() => set({ camera: false }))
  // A direct chat's call that nobody answers ends by itself.
  const chat = talk.roomOf(j.call.room)
  if (chat?.kind === 'direct' && room.remoteParticipants.size === 0) {
    noAnswer = setTimeout(() => {
      if (lk === room && room.remoteParticipants.size === 0) void end('No answer')
    }, RING_FOR)
  }
}

// onEvent is a call event while this chunk is loaded: a new key, a member
// asked to make one, or the one called saying no.
export async function onEvent(ev: TalkEvent) {
  const c = ev.call
  if (!live || !c || live.call?.id !== c.id || !lk) return
  set({ call: c })
  if (c.endedAt) return void end('')
  if (ev.declined && ev.declined !== me() && lk.remoteParticipants.size === 0 && talk.roomOf(c.room)?.kind === 'direct') return void end('Declined')
  if (c.keySeq > keySeq) {
    keySeq = c.keySeq
    const k = await talk.callKey(c.room, c.keySeq)
    keys?.set(k.key, k.n)
    keyIndex = Math.max(keyIndex, k.n)
  }
  if (ev.rekey && lowestHere()) await rekey(c)
}

// lowestHere: of those in the call now, this person has the lowest id, so
// it is this device that seals the new key.
function lowestHere(): boolean {
  if (!lk) return false
  const ids = [...lk.remoteParticipants.values()].map((p: RemoteParticipant) => Number(p.identity))
  return ids.every((id) => id > me())
}

async function rekey(c: Call) {
  try {
    const n = (keyIndex + 1) % 16
    const notice = await talk.sendCallNotice(c.room, c.startSeq, { notice: 'callkey', n })
    const k = await talk.callKey(c.room, notice.seq, notice.client)
    keys?.set(k.key, k.n)
    keyIndex = k.n
    keySeq = notice.seq
    await api('POST', `/talk/rooms/${c.room}/calls/${c.id}/key`, { seq: notice.seq })
  } catch {
    // Someone else's device made it first, or the chat's keys moved on
    // meanwhile: the next event brings the newer key.
  }
}

// leaveOnHide tells the server the person left as the page goes (a
// closed tab, a reload, iOS taking Safari's page away). Not api(): the
// request must outlive the page (fetch's keepalive).
function leaveOnHide() {
  const c = live?.call
  if (!c) return
  void fetch(`/api/v1/talk/rooms/${c.room}/calls/${c.id}/leave`, {
    method: 'POST', credentials: 'same-origin', keepalive: true, headers: { 'X-CSRF-Token': csrfToken() },
  }).catch(() => {})
}

// The controls.

export async function toggleMic() {
  if (!lk || !live) return
  const on = !live.mic
  await lk.localParticipant.setMicrophoneEnabled(on).then(() => set({ mic: on }), () => {})
}

export async function toggleCamera() {
  if (!lk || !live) return
  const on = !live.camera
  await lk.localParticipant.setCameraEnabled(on, { facingMode: live.facing }).then(() => set({ camera: on }), () => {})
}

// flipCamera turns a phone's camera between front and back.
export async function flipCamera() {
  if (!lk || !live) return
  const facing = live.facing === 'user' ? 'environment' : 'user'
  const pub = lk.localParticipant.getTrackPublication(Track.Source.Camera)
  if (pub?.track instanceof LocalVideoTrack) await pub.track.restartTrack({ facingMode: facing }).catch(() => {})
  set({ facing })
}

export async function toggleScreen() {
  if (!lk || !live) return
  const on = !live.screen
  await lk.localParticipant.setScreenShareEnabled(on, { audio: false }).then(() => set({ screen: on }), () => set({ screen: false }))
}

export async function toggleHand() {
  if (!lk || !live) return
  const on = !live.hand
  await lk.localParticipant.setAttributes({ hand: on ? '1' : '' }).then(() => set({ hand: on }), () => {})
}

export const toggleGrid = () => set({ grid: !live?.grid })

export async function useDevice(kind: MediaDeviceKind, id: string) {
  await lk?.switchActiveDevice(kind, id).catch(() => {})
  redraw()
}

export const devices = (kind: MediaDeviceKind) => Room.getLocalDevices(kind, false)

export const hangUp = () => end('')

// end leaves the call, says why for a moment when there is a reason, and
// takes the layer down. However it ends (Hang up, no answer, declined,
// the other gone, LiveKit dropping us), the server is told at once
// (leave): the call is over the moment nobody is in it, and the chat
// shows its line from the answer, not from LiveKit's timeout twenty
// seconds later, which left Join on screen after the call.
async function end(note: string) {
  clearTimeout(noAnswer)
  clearTimeout(alone)
  const room = lk
  lk = null
  keys = null
  removeEventListener('pagehide', leaveOnHide)
  const c = live?.call
  setLayer({ inCall: 0 })
  if (room && room.state !== ConnectionState.Disconnected) await room.disconnect().catch(() => {})
  // A call the server ended (its event) needs no word back.
  if (c && !c.endedAt) {
    void api<Call>('POST', `/talk/rooms/${c.room}/calls/${c.id}/leave`).then(talk.applyCall, () => {})
  }
  if (!live) return
  if (note) {
    set({ phase: 'over', note })
    const was = live
    setTimeout(() => {
      if (live === was) close()
    }, 2500)
  } else close()
}

function close() {
  live = null
  for (const l of listeners) l()
  setLayer({ live: false })
}
