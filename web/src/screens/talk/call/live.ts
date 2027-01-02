// The call itself (docs/plans/talk.md, section 6): one LiveKit room per
// call, with frame encryption keyed from the call's notice in the chat.
//
// The key: the caller's device makes it and seals it into a notice in the
// room (roomCall.sendCallNotice, the worker's callSeal); every member's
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
// A meeting's call (screens/meet; internal/talk meetings.go) goes through
// the same code by another Way: the server starts it, and it has no frame
// encryption (a meeting is Standard, and a guest has no Talk keys). It
// has a chat of its own over LiveKit's data channel (chat.ts), and its
// page hears the server's word that the lobby changed by the same channel
// (onData).
//
// Staying in the call (docs/decisions.md, "Talk's calls: staying in"):
// LiveKit's client mends a broken connection itself (an ICE restart, a
// new signalling connection, a full reconnect), and the call says
// Reconnecting meanwhile. When LiveKit gives up (a long loss, the server
// leaving), this tab joins the same call again with a new token for up
// to REJOIN_FOR, the microphone and camera as they were and a shared
// screen handed over as it is (asking for it again would need a press).
// A reload comes back into the call by itself: the call is remembered in
// the tab (sessionStorage, resumable) and the page going away is not a
// hang-up for the server. Speech comes first when the network is short:
// the microphone's sender has high priority (and redundant audio), video
// is sent in layers the server drops first (simulcast, dynacast).
//
// This module is the chunk with LiveKit's client: fetched only to start
// or answer a call. Talk's store is reached only through what a chat's
// call is handed by index.ts (Ctl), never imported here,
// then (it is in memory already whenever a chat's call starts), so a
// meeting's page never loads it.
import {
  BaseKeyProvider, ConnectionQuality, ConnectionState, DisconnectReason, isE2EESupported, LocalAudioTrack, LocalVideoTrack, Room, RoomEvent, Track, TrackEvent, VideoPresets,
  type AudioCaptureOptions, type LocalTrack, type LocalTrackPublication, type Participant, type RemoteParticipant, type RoomOptions,
  type ScreenShareCaptureOptions, type TrackPublishOptions,
} from 'livekit-client'
import { api, ApiError, csrfToken, type Schemas } from '../../../api/client'
import { currentBoot } from '../../../lib/boot'
import { holdPage } from '../../../lib/stale'
import type { Call, TalkEvent } from '../store'
import { e2eeWorker } from './e2ee'
import { picks } from './picks'
import { remember, resumable, type Resume } from './resume'
import { arrange, mainOf } from './stage'
import { POLL_MS, StallWatch } from './stall'

type Joining = Schemas['TalkJoining']
type Key = { key: CryptoKey; n: number }

// Way is how this tab reaches a call: a chat's (chatWay) or a meeting's
// link (screens/meet). join starts or joins it (the call named: that one,
// when coming back to it) and gives LiveKit's token with the media key
// (null: no frame encryption); leave tells the server the person hung up,
// or (page) that the page is going away, which is not a hang-up; a hang-up
// gives the request, so the call can wait for it (end).
export type Way = {
  title: string
  // direct: a chat of two, where the other one gone ends the call and
  // nobody answering does too.
  direct: boolean
  // mini: the call may shrink to a corner (a chat's, while the person
  // reads on); a meeting's page is the call.
  mini: boolean
  // endToEnd: only the people in the chat hold the call's key (an Encrypted
  // chat's); a Standard chat's is in a notice the server can read.
  endToEnd?: boolean
  // Keep the ticket before waiting for a key. Even when that key never
  // arrives, Leave can now tell the server which call to end.
  join(call?: Call): Promise<{ j: Joining; key: (() => Promise<Key>) | null }>
  // A chat can hear the call end before this tab gets the call id.
  hasCallEnded?: (id: number) => boolean
  // Only chats have key notices, and they belong to this call attempt.
  talk?: Talk
  leave(c: Call, page: boolean): Promise<unknown> | void
  // elsewhere: another server carries the call (elsewhere.ts).
  elsewhere?: boolean
  // resume names the call in the tab's memory for a reload ("chat:<room>",
  // "meet:<token>").
  resume: string
  // Only for the automatic return to this call after a reload.
  restore?: Resume
  // start is what the person got ready before joining (a meeting's page).
  start?: Start
  // layer shows the call on the page: Talk's call layer (index.ts) for a
  // chat's, the meeting's page for a meeting's (which draws by getLive).
  layer(p: LayerPatch): void
  // noAnswer: a direct chat's call nobody joins ends after this many ms.
  noAnswer: number
  // chat: the call has its own chat (a meeting's; chat.ts).
  chat?: boolean
  // breakouts: the call's own path, under which a host's words are asked
  // (breakouts.ts: its breakout rooms, End for everyone), and the headers
  // the asking takes; absent where a call has no host (a direct chat's).
  breakouts?: { base(c: Call): string; headers(): Record<string, string> }
  // whole: people of other servers may be in it, so it has no breakout
  // rooms; its hosts moderate it all the same.
  whole?: boolean
}

// Start is a call's beginning as chosen before it: the microphone and
// camera on or off, and those already open (the call takes them over and
// lets go of them when it ends).
export type Start = { mic: boolean; camera: boolean; tracks: MediaStreamTrack[] }

// LayerPatch is what a call tells its page's layer (index.ts's state).
export type LayerPatch = { live?: boolean; full?: boolean; inCall?: number }

// Ctl is what Talk's call layer gives a chat's call: its state's setter
// and how long a call rings (index.ts). Passed in, not imported, so a
// meeting's page loads this chunk without Talk's store.
export type Ctl = { layer: (p: LayerPatch) => void; ringFor: number; talk: Talk }

// Talk is the part of Talk's store a chat's call uses.
export type Talk = typeof import('./roomCall').chat

// setLayer is the layer of the call on now (its Way's).
let setLayer: (p: LayerPatch) => void = () => {}

// setFull grows the call to the whole screen or shrinks it to a corner.
export const setFull = (full: boolean) => setLayer({ full })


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
  // title: the chat's or the meeting's; mini as Way's.
  title: string
  mini: boolean
  video: boolean
  // note: why it is over, or what failed ("No answer", "Declined").
  note?: string
  // encrypted: LiveKit says our frames are encrypted; endToEnd as Way's.
  encrypted: boolean
  endToEnd: boolean
  mic: boolean
  camera: boolean
  screen: boolean
  hand: boolean
  // grid: every tile the same size; otherwise the one speaking is large.
  grid: boolean
  // page: the grid's page shown (gridPage).
  page: number
  // facing: the camera on a phone, front ("user") or back.
  facing: 'user' | 'environment'
  // unread: a meeting chat's messages not seen yet (its page draws it).
  unread: number
  // reconnecting: the connection broke and is being mended (LiveKit's own
  // or this tab joining again).
  reconnecting: boolean
  // stalled: nothing came in for a few seconds while something was
  // expected (stall.ts); said as Reconnecting too, before LiveKit knows.
  stalled: boolean
  // waitingFor: in a direct call, the other one's name while their side
  // is gone and the call waits for them to come back.
  waitingFor?: string
  // weak: this tab's connection is poor, said beside the call.
  weak: boolean
  // muteAudio: the browser holds the others' sound back until a press
  // (a call joined again without one, after a reload).
  muteAudio: boolean
  // part: which of the call's rooms this tab is in (0: the main room, 1
  // and up a breakout room; breakouts.ts).
  part: number
  // split: the call is split into breakout rooms now (breakouts.ts), so
  // being alone in a room is not "Calling".
  split: boolean
  since: number
  version: number
}

let live: Live | null = null
// A call is not interrupted for a newer build of the app (lib/stale.ts).
holdPage(() => !!live)
let way: Way | null = null
let lk: Room | null = null
// own: this tab's microphone, camera and screen tracks by source.
const own = new Map<Track.Source, MediaStreamTrack>()
// want: whether the person wants the microphone and camera on (their
// presses), which a rejoin brings back; what LiveKit has may differ for a
// while (a device gone, a room going down).
const want = { mic: true, camera: false }
// given: the tracks a Start brought that are not published yet.
const given = new Map<Track.Source, MediaStreamTrack>()
// barred: what a host turned off for this person (held.ts). LiveKit refuses
// it; pressing its button then opens no device and no picker.
let barred: (Device | 'screen')[] = []
export const bar = (now: typeof barred) => { barred = now }
function letGo(source: Track.Source) {
  given.get(source)?.stop()
  given.delete(source)
}
// The devices this call uses: the ones the person last chose in this
// browser (picks.ts), then what they choose during it.
const chosen = new Map<MediaDeviceKind, string>()
const choosing = new Map<MediaDeviceKind, Promise<boolean>>()
// choices: which of them are there, asked as the call begins.
let choices: ReturnType<typeof availableChoices> | null = null
let keys: CallKeys | null = null
let noAnswer: ReturnType<typeof setTimeout> | undefined
// alone: in a direct chat's call, the other person's side went (a reload,
// a lost network, a closed tab); the call ends if they are not back in
// GONE_FOR. Long enough for a reload to join again (measured in
// talk-call-recovery.spec), short enough that a closed tab does not leave
// the other alone in a call for long.
let alone: ReturnType<typeof setTimeout> | undefined
const GONE_FOR = 15_000
// REJOIN_FOR: how long this tab keeps joining the call again after
// LiveKit gave up on the connection, before it says the connection is
// lost. REJOIN_PAUSE: between tries.
const REJOIN_FOR = 90_000
const REJOIN_PAUSE = 2_000
const listeners = new Set<() => void>()
// data: who listens to a data channel topic (onData), with the sender's
// identity as LiveKit's server stamped it ("" for the server itself).
const data = new Map<string, Set<(payload: Uint8Array, from: string) => void>>()
// chat: the meeting chat's chunk, once a meeting's call loaded it.
let chat: typeof import('./chat') | null = null

export const getLive = () => live
export const lkRoom = () => lk
// breakoutWay: where this call's breakout rooms are asked, if it has any.
export const breakoutWay = () => way?.breakouts
export const isWhole = () => !!way?.whole
// setSplit: breakouts.ts says whether the call is split now.
export const setSplit = (split: boolean) => live?.split !== split && set({ split })

// onData hears data channel messages under a topic in the call (a
// meeting's page: the server saying the lobby changed).
export function onData(topic: string, fn: (payload: Uint8Array, from: string) => void) {
  let fns = data.get(topic)
  if (!fns) data.set(topic, (fns = new Set()))
  fns.add(fn)
  return () => {
    fns.delete(fn)
  }
}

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
// is speaking, a connection's quality).
const redraw = () => set({})

const me = () => currentBoot()?.user?.id ?? 0

// enter starts a call in a chat (no call given: start one, or join the
// one going on there) or answers one.
export function enter(o: { room: number; video: boolean; call?: Call }, ctl: Ctl, restore?: Resume) {
  const talk = ctl.talk
  const chat = talk.roomOf(o.room)
  const title = chat ? (chat.kind === 'direct' ? chat.peer?.displayName || chat.peer?.username || 'Call' : chat.name || 'Call') : 'Call'
  const by = chatWay(talk, o, title, chat?.kind === 'direct', ctl)
  by.elsewhere = chat?.elsewhere
  by.whole = chat?.far
  // Only the server that carries a call hears its hosts.
  if (chat?.elsewhere) by.breakouts = undefined
  // Said only of a chat this device knows as Encrypted.
  by.endToEnd = chat?.standard === false
  by.restore = restore
  return enterBy(o.room, o.video, by, o.call)
}

// resumeChat comes back into the chat's call this tab was in when its
// page went (a reload), if it is still going on; ready opens Talk's keys
// and list in the tab and mounts the call layer.
export async function resumeChat(ctl: Ctl, ready: () => Promise<void>, current: () => boolean) {
  const r = resumable('chat:')
  if (!r || !current()) return
  await ready()
  if (!current() || live || entering || ending || pageGone) return
  const latest = resumable('chat:')
  if (!latest || latest.call !== r.call || latest.at !== r.at) return
  const call = ctl.talk.roomOf(r.room)?.call
  if (!call || call.id !== r.call) return remember(null)
  ctl.layer({ live: true, full: true, inCall: call.id })
  await enter({ room: r.room, video: r.video, call }, ctl, r)
}

// chatWay is a chat's call: keys from the chat's notices, made and opened
// by Talk's worker, so LiveKit carries frames it cannot decode.
function chatWay(talk: Talk, o: { room: number; video: boolean; call?: Call }, title: string, direct: boolean, ctl: Ctl): Way {
  return {
    title, direct, mini: true, layer: ctl.layer, noAnswer: ctl.ringFor, resume: `chat:${o.room}`,
    talk, hasCallEnded: talk.hasCallEnded,
    breakouts: direct ? undefined : { base: (c) => `/talk/rooms/${o.room}/calls/${c.id}`, headers: () => ({}) },
    async join(again?: Call) {
      const call = again ?? o.call
      if (!isE2EESupported()) throw new Error(`This browser cannot ${call ? 'join' : 'make'} encrypted calls`)
      if (call) {
        const j = await api<Joining>('POST', `/talk/rooms/${o.room}/calls/${call.id}/join`)
        return { j, key: () => talk.callKey(o.room, j.call.keySeq, j.call.startSeq) }
      }
      const notice = await talk.sendCallNotice(o.room, 0, { notice: 'call', video: o.video })
      if (way !== this) throw new Error('Call cancelled')
      const j = await api<Joining>('POST', `/talk/rooms/${o.room}/calls`, { seq: notice.seq, video: o.video })
      // Someone started one at the same moment: theirs is joined, with its key.
      const key = () => j.call.keySeq === notice.seq ? talk.callKey(o.room, notice.seq, j.call.startSeq, notice.client) : talk.callKey(o.room, j.call.keySeq, j.call.startSeq)
      return { j, key }
    },
    leave(c, page) {
      const path = `/talk/rooms/${c.room}/calls/${c.id}/leave`
      // Not api() as the page goes: the request must outlive the page
      // (fetch's keepalive). The page going is not a hang-up: a direct
      // call waits a moment for a reload to come back into it.
      if (page) {
        void fetch(`/api/v1${path}?page=true`, { method: 'POST', credentials: 'same-origin', keepalive: true, headers: { 'X-CSRF-Token': csrfToken() } }).catch(() => {})
        return
      }
      return api<Call>('POST', path).then(talk.applyCall, () => {})
    },
  }
}

// Only the latest request waiting for the old room to close can enter.
let entering: Way | null = null

// A retry in the same chat can join the call a cancelled attempt started.
// Keep the older ticket only until we know the retry's call id or it fails.
const pendingLeaves = new Map<number, { by: Way; call: Call }>()
async function lateTicket(by: Way, call: Call) {
  if (way?.resume === by.resume) {
    if (!live?.call) {
      pendingLeaves.set(call.id, { by, call })
      return
    }
    if (live.call.id === call.id) return
  }
  await by.leave(call, pageGone)
}

function settleLeaves(keep?: number) {
  for (const [id, { by, call }] of pendingLeaves) {
    pendingLeaves.delete(id)
    if (id !== keep) void by.leave(call, pageGone)
  }
}

// enterBy starts or joins a call by a Way: a chat's (enter) or a
// meeting's (screens/meet). room names it in the layer (0 for a meeting).
export async function enterBy(room: number, video: boolean, by: Way, call?: Call) {
  entering = by
  const drop = () => by.start?.tracks.forEach((t) => t.stop())
  if (ending) await ending
  if (entering !== by) return drop()
  if (live && live.phase !== 'over') {
    if (live.room === room && room !== 0) return setLayer({ full: true })
    await end('')
    if (entering !== by) return drop()
  }
  entering = null
  way = by
  setLayer = by.layer
  // An older page may have remembered only the kind of call. In that
  // case leave the devices off until the person turns them on.
  want.mic = by.restore ? by.restore.mic === true : by.start?.mic ?? true
  want.camera = by.restore ? by.restore.camera === true : by.start?.camera ?? video
  for (const t of by.start?.tracks ?? []) given.set(sourceOf(t.kind === 'audio' ? 'mic' : 'camera'), t)
  const last = picks()
  for (const kind of ['audioinput', 'videoinput', 'audiooutput'] as const) {
    const id = last[kind]
    if (id && id !== 'default') chosen.set(kind, id)
  }
  // Asked for beside the ticket, so the call waits no longer for it.
  choices = chosen.size ? availableChoices() : null
  live = { phase: 'connecting', room, title: by.title, mini: by.mini, video, encrypted: false, endToEnd: !!by.endToEnd, ...want, screen: false, hand: false,
    grid: false, page: 0, facing: 'user', unread: 0, reconnecting: false, stalled: false, weak: false, muteAudio: false, part: 0, split: false, since: Date.now(), version: 0 }
  if (call) setLayer({ inCall: call.id })
  setLayer({ live: true, full: true })
  redraw()
  // The page closing or going away mid-call says so, by a request that
  // outlives the page (LiveKit would notice only later), and keeps the
  // call in the tab's memory for a reload.
  addEventListener('pagehide', leaveOnHide)
  try {
    const { j, key } = await by.join(call)
    if (!live || way !== by) {
      await lateTicket(by, j.call)
      return
    }
    settleLeaves(j.call.id)
    if (j.call.endedAt || by.hasCallEnded?.(j.call.id)) return end('Call ended', false)
    receiveCall(j.call)
    // A chat's call that ended meanwhile is not rung anew. A meeting or an
    // interview is its link: reloaded by who was alone in it, it goes on
    // in a call with another number.
    if (by.restore && by.restore.call !== j.call.id && by.resume.startsWith('chat:')) return end('The call ended')
    setLayer({ inCall: j.call.id })
    if (by.elsewhere) {
      const { reach } = await import('./elsewhere')
      if (way !== by) return
      // The page loading again for this is nobody leaving: a call that
      // nobody has answered yet would be over.
      removeEventListener('pagehide', leaveOnHide)
      await reach(j.url, { way: by.resume, call: j.call.id, room, video, at: Date.now(), ...want }, !!by.restore)
      if (way !== by) return
      addEventListener('pagehide', leaveOnHide)
    }
    await open(j, key, {})
    if (way !== by) return
    rememberCall()
  } catch (e) {
    if (way !== by) return
    // Long enough to be read: it says why pressing Call did nothing.
    await end(e instanceof ApiError || e instanceof Error ? e.message : 'The call could not start', true, 6000)
    return
  }
  // A direct chat's call that nobody answers ends by itself.
  const r = lk
  if (r && by.direct && r.remoteParticipants.size === 0) {
    noAnswer = setTimeout(() => {
      if (lk === r && r.remoteParticipants.size === 0 && live?.waitingFor === undefined) void end('No answer')
    }, by.noAnswer)
  }
}

// Only screen tracks carry over to another connection. Read mic and
// camera choices when opening each device, as they can change meanwhile.
type Kept = { screen?: MediaStreamTrack; sound?: MediaStreamTrack }

// A shared screen's sound (Maintainer, 2026-12-09): Chromium's picker (Chrome,
// Edge) has its own Share audio box for a tab's sound or the whole
// system's; Firefox and Safari give the picture only, so they are not
// asked for sound and nothing promises it. withSound tells them apart by
// suppressLocalAudioPlayback, a constraint only a browser that captures a
// display's sound knows.
const withSound = () => !!(navigator.mediaDevices?.getSupportedConstraints?.() as Record<string, boolean> | undefined)?.suppressLocalAudioPlayback

// shareOptions are the screen picker's. The sound is taken as it is: no
// echo cancelling, noise suppression or gain control, which are for a
// voice and would duck music or a film's quiet parts. The whole system's
// sound is offered beside a tab's (systemAudio), and this page's own
// sound is left out of it where the browser can (restrictOwnAudio), so
// the call's voices are not sent back to the people speaking.
function shareOptions(): ScreenShareCaptureOptions {
  if (!withSound()) return { audio: false }
  const audio = { echoCancellation: false, noiseSuppression: false, autoGainControl: false, restrictOwnAudio: true } as AudioCaptureOptions
  return { audio, systemAudio: 'include' }
}

// SCREEN and SOUND publish a shared screen's two tracks. The sound goes
// as music does, in stereo at 64 kbit/s, every packet sent (DTX would
// drop a film's quiet parts, and RED would double it), and after speech
// when the network is short (the microphone's priority is high).
const SCREEN: TrackPublishOptions = { source: Track.Source.ScreenShare }
const SOUND: TrackPublishOptions = { source: Track.Source.ScreenShareAudio, audioPreset: { maxBitrate: 64_000, priority: 'medium' }, dtx: false, red: false }

// A room change reuses the captured tracks without another picker. If
// the picture cannot be published, release both tracks. Never send the
// computer's sound by itself after the Stop sharing control disappears.
async function resumeShare(room: Room, { screen, sound }: Kept) {
  const lp = room.localParticipant
  const drop = async (source: Track.Source, track?: MediaStreamTrack) => {
    if (!track) return
    track.stop()
    if (own.get(source) === track) own.delete(source)
    const published = lp.getTrackPublication(source)?.track
    if (published?.mediaStreamTrack === track) await lp.unpublishTrack(published).catch(() => {})
  }
  const visible = () => screen?.readyState === 'live' && lp.isScreenShareEnabled
  const picture = screen?.readyState === 'live' && await lp.publishTrack(screen, SCREEN).catch(() => undefined)
  if (lk !== room) return
  if (!picture || !visible()) {
    await Promise.all([drop(Track.Source.ScreenShare, screen), drop(Track.Source.ScreenShareAudio, sound)])
    return
  }
  if (sound?.readyState === 'live') {
    const audio = await lp.publishTrack(sound, SOUND).catch(() => undefined)
    // The person could have stopped sharing during the second publish.
    if (lk === room && (!audio || !visible())) await drop(Track.Source.ScreenShareAudio, sound)
  }
}

// roomOptions are one LiveKit room's settings, the same for every
// connection. Simulcast and dynacast send each picture in layers and only
// those someone watches, adaptive streams take only what a tile's size
// needs; speech goes before pictures on the way out (the sender's
// priority) with redundancy against lost packets (RED), so a short
// network keeps the voices.
function roomOptions(choice: Partial<Record<MediaDeviceKind, string>>): RoomOptions {
  // A device can disappear between enumeration and capture.
  const prefer = (id?: string) => id ? { ideal: id } : undefined
  return {
    adaptiveStream: true, dynacast: true,
    // A room LiveKit drops keeps this tab's tracks, so a shared screen
    // can go on in the next one; own (above) stops what is not kept.
    stopLocalTrackOnUnpublish: false,
    // LiveKit would leave on beforeunload, before pagehide says the page
    // went, and the call would take that for a hang-up; leaveOnHide
    // leaves itself, after telling the server it is only the page.
    disconnectOnPageLeave: false,
    videoCaptureDefaults: { resolution: VideoPresets.h720.resolution, deviceId: prefer(choice.videoinput) },
    audioCaptureDefaults: { echoCancellation: true, noiseSuppression: true, autoGainControl: true, deviceId: prefer(choice.audioinput) },
    audioOutput: choice.audiooutput ? { deviceId: choice.audiooutput } : undefined,
    publishDefaults: {
      simulcast: true, videoSimulcastLayers: [VideoPresets.h180, VideoPresets.h360],
      audioPreset: { maxBitrate: 32_000, priority: 'high' }, dtx: true, red: true,
    },
    // A meeting's call has no frame encryption (no key): LiveKit's own
    // transport encryption only.
    encryption: keys ? { keyProvider: keys, worker: e2eeWorker() } : undefined,
  }
}

// FINAL: how LiveKit says a call is over for this tab rather than a
// connection to mend: hung up here, taken out, the room closed, or the
// same person joining from another tab or device.
const FINAL = new Set<DisconnectReason | undefined>([DisconnectReason.CLIENT_INITIATED, DisconnectReason.PARTICIPANT_REMOVED,
  DisconnectReason.ROOM_DELETED, DisconnectReason.ROOM_CLOSED, DisconnectReason.DUPLICATE_IDENTITY])

// watchMedia samples what the room receives every POLL_MS while it is
// this call's (StallWatch, stall.ts) and says stalled while it stands
// still.
function watchMedia(room: Room, mine: () => boolean) {
  const watch = new StallWatch()
  const t = setInterval(() => {
    if (!mine()) return clearInterval(t)
    void received(room).then((bytes) => {
      if (!mine() || !live) return
      const stalled = live.phase === 'in' && watch.sample(bytes, Date.now())
      if (stalled !== live.stalled) set({ stalled })
    })
  }, POLL_MS)
}

// received is the bytes the room took in so far: the others' sound
// first, then their pictures (a few tracks: any of them moving shows the
// connection alive), and the transports' own and the server's reports
// on what this tab sends (remote-inbound-rtp), so the others' network
// failing is not taken for this tab's. Undefined while nothing is
// expected (alone, connecting, nobody sending and nothing sent) and while
// the browser gives no counter at all: Firefox has no transport figures,
// and with the others' tracks not yet arrived a count of nothing stood
// still and said Reconnecting (Maintainer's call of 2026-12-13).
async function received(room: Room): Promise<number | undefined> {
  if (room.state !== ConnectionState.Connected || room.remoteParticipants.size === 0) return undefined
  const pubs = [...room.remoteParticipants.values()].flatMap((p) => [...p.trackPublications.values()])
    .filter((p) => p.isSubscribed && !p.isMuted && p.track)
    .sort((a, b) => Number(b.kind === Track.Kind.Audio) - Number(a.kind === Track.Kind.Audio))
    .slice(0, 4)
  const tracks: { getRTCStatsReport(): Promise<RTCStatsReport | undefined> }[] = pubs.map((p) => p.track!)
  for (const source of [Track.Source.Microphone, Track.Source.Camera]) {
    const t = room.localParticipant.getTrackPublication(source)?.track
    if (t) tracks.push(t)
  }
  if (tracks.length === 0) return undefined
  const reports = await Promise.all(tracks.map((t) => t.getRTCStatsReport().catch(() => undefined)))
  let bytes: number | undefined
  const add = (n?: number) => {
    if (n !== undefined) bytes = (bytes ?? 0) + n
  }
  const transports = new Set<string>()
  for (const r of reports) {
    r?.forEach((s: { id: string; type: string; bytesReceived?: number; packetsReceived?: number; roundTripTimeMeasurements?: number }) => {
      if (s.type === 'inbound-rtp') add(s.bytesReceived)
      else if (s.type === 'remote-inbound-rtp') add(s.roundTripTimeMeasurements ?? s.packetsReceived)
      else if (s.type === 'transport' && !transports.has(s.id)) {
        transports.add(s.id)
        add(s.bytesReceived)
      }
    })
  }
  return bytes
}

// A ticket can predate an event heard while waiting for it. Keep the
// newest notice even between rooms, when there is no LiveKit listener.
function receiveCall(c: Call) {
  const seen = way?.talk?.roomOf(c.room)?.call
  const here = live?.call
  const keySeq = Math.max(c.keySeq, seen?.id === c.id ? seen.keySeq : 0, here?.id === c.id ? here.keySeq : 0)
  // A call going on keeps the start its keys must name (callKey).
  const call = { ...c, keySeq, startSeq: here?.id === c.id ? here.startSeq : c.startSeq }
  set({ call })
  return call
}

// Keep the installed key and the notice it came from together. A move
// and a broadcast use the same choice as the active connection.
let callKeyNow: (Key & { seq: number }) | null = null
let readingKey: { seq: number; read: Promise<Key> } | null = null

async function loadKey(by: Way, c: Call, first?: () => Promise<Key>) {
  const seq = c.keySeq
  if (readingKey?.seq !== seq) {
    const read = first ? first() : by.talk?.callKey(c.room, seq, c.startSeq)
    if (!read) throw new Error('The call could not be opened')
    readingKey = { seq, read }
  }
  const request = readingKey
  try {
    const k = await request.read
    if (way !== by || live?.call?.keySeq !== seq || callKeyNow?.seq === seq) return
    if (lk) keys?.set(k.key, k.n)
    callKeyNow = { ...k, seq }
  } catch (e) {
    // A newer notice can supersede a failed read as well as a late one.
    if (way === by && live?.call?.keySeq === seq) throw e
  } finally {
    if (readingKey === request) readingKey = null
  }
}

// open connects one LiveKit room for the call (the first time, or again
// after a lost connection) and publishes the devices still chosen.
async function open(j: Joining, first: (() => Promise<Key>) | null, kept: Kept) {
  const by = way
  if (!by) return
  const asked = choices ?? (chosen.size ? availableChoices() : {})
  choices = null
  const choice = await asked
  if (way !== by) return
  while ((first || by.talk) && live?.call && callKeyNow?.seq !== live.call.keySeq) {
    await loadKey(by, live.call, first && j.call.keySeq === live.call.keySeq ? first : undefined)
    if (way !== by) return
  }
  const key = callKeyNow
  keys = key ? new CallKeys() : null
  if (key) keys?.set(key.key, key.n)
  const room = new Room(roomOptions(choice))
  lk = room
  // A diagnostic handle: the call's LiveKit room, for the browser's
  // console and the recovery tests (talk-call-recovery.spec).
  ;(globalThis as { hearthCall?: Room }).hearthCall = room
  const mine = () => lk === room
  const changed = () => mine() && redraw()
  for (const e of [RoomEvent.ParticipantConnected, RoomEvent.ParticipantDisconnected, RoomEvent.TrackSubscribed, RoomEvent.TrackUnsubscribed,
    RoomEvent.TrackMuted, RoomEvent.TrackUnmuted, RoomEvent.ActiveSpeakersChanged, RoomEvent.ParticipantAttributesChanged,
    RoomEvent.ConnectionStateChanged, RoomEvent.TrackSubscriptionStatusChanged, RoomEvent.TrackStreamStateChanged,
    RoomEvent.MediaDevicesChanged, RoomEvent.ActiveDeviceChanged]) room.on(e, changed)
  // What this tab sends, as LiveKit has it: a microphone that could not
  // be restarted after its device went, a screen share the browser's own
  // Stop sharing ended.
  // A microphone arriving first says nothing about a camera that has
  // yet to open. Keep both controls usable through the entire rejoin.
  let opening = true
  const localChanged = () => mine() && !opening && syncLocal(room)
  for (const e of [RoomEvent.TrackMuted, RoomEvent.TrackUnmuted]) room.on(e, localChanged)
  // This tab's own tracks, kept here because a room LiveKit drops forgets
  // them: a rejoin hands the shared screen on and stops the rest, and an
  // unpublish while connected (Stop sharing, from Hearth or the browser's
  // bar) stops that track, as the room no longer does (Kept, below).
  room.on(RoomEvent.LocalTrackPublished, (pub: LocalTrackPublication) => {
    if (!mine() || !pub.track) return
    own.set(pub.source, pub.track.mediaStreamTrack)
    localChanged()
  })
  // A room going down unpublishes everything while it still says it is
  // connected, which is not the person turning things off: only a track
  // that ended (the browser's Stop sharing, a device gone for good) is
  // dropped here. Hearth's own Stop sharing stops its track itself.
  room.on(RoomEvent.LocalTrackUnpublished, (pub: LocalTrackPublication) => {
    if (!mine() || pub.track?.mediaStreamTrack.readyState !== 'ended') return
    // A previous share can finish unpublishing after a new one started.
    if ((pub.source === Track.Source.ScreenShare || pub.source === Track.Source.ScreenShareAudio) &&
        own.get(pub.source) !== pub.track.mediaStreamTrack) return
    own.delete(pub.source)
    if (pub.source !== Track.Source.ScreenShare) return
    set({ screen: false })
    // The browser's Stop sharing can end the picture alone, including
    // before LiveKit has a publication for its sound.
    own.get(Track.Source.ScreenShareAudio)?.stop()
    own.delete(Track.Source.ScreenShareAudio)
    const sound = room.localParticipant.getTrackPublication(Track.Source.ScreenShareAudio)?.track
    if (sound) {
      sound.mediaStreamTrack.stop()
      void room.localParticipant.unpublishTrack(sound).catch(() => {})
    }
  })
  room.on(RoomEvent.ConnectionQualityChanged, (q: ConnectionQuality, p: Participant) => {
    if (!mine()) return
    if (p.isLocal) set({ weak: q === ConnectionQuality.Poor || q === ConnectionQuality.Lost })
    else redraw()
  })
  watchMedia(room, mine)
  room.on(RoomEvent.AudioPlaybackStatusChanged, () => playbackChanged(room))
  room.on(RoomEvent.ParticipantEncryptionStatusChanged, (on: boolean, p?: Participant) => {
    if (mine() && (!p || p === room.localParticipant)) set({ encrypted: on })
  })
  // LiveKit mending the connection by itself: said meanwhile.
  room.on(RoomEvent.Reconnecting, () => mine() && set({ reconnecting: true }))
  room.on(RoomEvent.SignalReconnecting, () => mine() && set({ reconnecting: true }))
  room.on(RoomEvent.Reconnected, () => {
    if (!mine()) return
    set({ reconnecting: false })
    localChanged()
  })
  room.on(RoomEvent.ParticipantConnected, () => {
    if (!mine()) return
    clearTimeout(noAnswer)
    clearTimeout(alone)
    set({ waitingFor: undefined })
  })
  // A direct chat's call is two people: when the other is gone and not
  // back soon, it is over here too (hanging up on their side ends it on
  // the server, and that event comes first; this is for a lost network,
  // a reload that does not come back, a closed tab).
  room.on(RoomEvent.ParticipantDisconnected, (p: RemoteParticipant) => {
    if (!mine() || room.remoteParticipants.size > 0 || !way?.direct || live?.phase !== 'in') return
    clearTimeout(alone)
    set({ waitingFor: p.name || p.identity })
    alone = setTimeout(() => {
      if (mine() && room.remoteParticipants.size === 0) void end('')
    }, GONE_FOR)
  })
  room.on(RoomEvent.Disconnected, (reason?: DisconnectReason) => {
    if (!mine()) return
    // The person joined from another device: the call goes on there, so
    // this one only closes. A hang-up from here would end a direct call
    // for both, on the device just moved to as well.
    if (reason === DisconnectReason.DUPLICATE_IDENTITY) return void end('', false)
    if (live?.phase === 'in' && !FINAL.has(reason)) void rejoin(room)
    // Anything else is the call closed (ended for everyone, the other
    // hung up) or the person taken out of it: said, never left to look like
    // a lost connection.
    else void end(reason === DisconnectReason.PARTICIPANT_REMOVED ? 'You were removed from the call' : 'Call ended')
  })
  room.on(RoomEvent.DataReceived, (payload: Uint8Array, p?: RemoteParticipant, _k?: unknown, topic?: string, _e?: unknown, from?: string) => {
    if (mine() && topic) data.get(topic)?.forEach((fn) => fn(payload, p?.identity ?? from ?? ''))
  })
  // The chat listens before connecting: a history handed over the moment
  // this tab arrives is not lost.
  if (way?.chat) {
    chat ??= await import('./chat')
    if (!mine()) return
    chat.attach(room, (unread) => { if (mine()) set({ unread }) })
  }
  if (keys) await room.setE2EEEnabled(true)
  if (!mine()) return
  // The microphone and camera open while LiveKit connects, side by side:
  // each is sent the moment both are there. A failed connection is
  // open's to report, not a device's.
  const connecting = room.connect(j.url, j.token)
  const up = connecting.then(mine, () => false)
  const devices = Promise.all((['mic', 'camera'] as const).map((d) => want[d] && applyDevice(room, d, up)))
  await connecting
  if (!mine()) return room.disconnect().catch(() => {})
  // In the call from here: a device still opening, or its permission
  // prompt, holds back neither the others' sound nor the controls.
  if (live?.phase === 'connecting') set({ phase: 'in', since: Date.now() })
  // Playback can wait on another press. Start it now, but let the
  // microphone and camera open and await their own permission prompts.
  void hearSound()
  await devices
  if (!mine()) return
  // Turned off and on again while connecting: open it now.
  if (want.mic) await applyDevice(room, 'mic')
  if (!mine()) return
  if (want.camera) await applyDevice(room, 'camera')
  if (!mine()) return
  if (kept.screen || kept.sound) await resumeShare(room, kept)
  if (!mine()) return
  opening = false
  syncLocal(room)
  if (live?.phase === 'in') rememberCall()
}

// syncLocal reads what this tab sends from LiveKit, so the controls show
// what is so (a device gone, a share stopped from the browser's bar).
// Only while connected: a room going down unpublishes everything, which
// is not the person turning things off (a rejoin brings them back).
function syncLocal(room: Room) {
  if (room.state !== ConnectionState.Connected) return
  const lp = room.localParticipant
  set({
    mic: want.mic && (changing.mic === room || lp.isMicrophoneEnabled),
    camera: want.camera && (changing.camera === room || lp.isCameraEnabled),
    screen: lp.isScreenShareEnabled,
  })
}

// rejoin joins the same call again after LiveKit gave up on the
// connection: a new token for the call (the server refuses one for a call
// that is over), a new room, the microphone and camera as they were and
// the shared screen's track handed over. It tries while the network is
// there, for up to REJOIN_FOR.
let rejoining: Way | null = null
async function rejoin(was: Room) {
  if (rejoining || !live || !way) return
  const by = way
  rejoining = by
  lk = null
  set({ reconnecting: true, muteAudio: false })
  const kept = await leaveRoom(was)
  const { screen, sound } = kept
  const until = Date.now() + REJOIN_FOR
  try {
    while (live && way === by && Date.now() < until) {
      if (!navigator.onLine) {
        await new Promise((r) => {
          addEventListener('online', r, { once: true })
          setTimeout(r, REJOIN_PAUSE * 2)
        })
        continue
      }
      try {
        const previous = live.call
        const { j, key } = await by.join(previous)
        if (!live || way !== by) {
          // Leave already released the old call. A meeting may have
          // restarted while this request was in flight.
          if (j.call.id !== previous?.id) await lateTicket(by, j.call)
          return
        }
        if (j.call.endedAt || by.hasCallEnded?.(j.call.id)) return void end('The call ended', false)
        receiveCall(j.call)
        // A meeting link can now lead to a different call. It needs a
        // fresh Join before any of the old call's devices are shared.
        if (previous && j.call.id !== previous.id) return void end('The call ended')
        await open(j, key, kept)
        if (way !== by) return
        if (lkRoom()?.state === ConnectionState.Connected) {
          // Back in the main room: breakouts.ts moves on from there.
          set({ reconnecting: false, part: 0 })
          return
        }
      } catch (e) {
        if (way !== by) return
        // The call ended meanwhile: nothing to come back to.
        if (e instanceof ApiError && (e.status === 404 || e.status === 410)) return void end('The call ended')
        // Removed by a host while away.
        if (e instanceof ApiError && e.code === 'talk_call_removed') return void end(e.message)
      }
      await new Promise((r) => setTimeout(r, REJOIN_PAUSE))
    }
    screen?.stop()
    sound?.stop()
    if (live && way === by) await end('Connection lost')
  } finally {
    if (rejoining === by) rejoining = null
  }
}

// leaveRoom leaves one of the call's LiveKit rooms on the way to another
// connection (a rejoin, a move): the shared screen's tracks stay (sharing
// again would need a press), everything else of the old room goes. It
// gives what the next connection takes.
async function leaveRoom(was: Room): Promise<Kept> {
  clearPlayback()
  const screen = own.get(Track.Source.ScreenShare)
  const sound = own.get(Track.Source.ScreenShareAudio)
  // Detach only this room's devices before awaiting disconnect. Keep
  // screen tracks reachable by Leave while waiting to reconnect.
  const devices = [...own.values()]
  own.delete(Track.Source.Microphone)
  own.delete(Track.Source.Camera)
  await was.disconnect(false).catch(() => {})
  // A track LiveKit restarted (its device went) is the publication's now,
  // not the one first published: both are stopped.
  const tracks = [...devices, ...[...was.localParticipant.trackPublications.values()].map((p) => p.track?.mediaStreamTrack)]
  for (const t of tracks) if (t && t !== screen && t !== sound) t.stop()
  return { screen, sound }
}

// moveTo takes this tab into another of the call's rooms (breakouts.ts:
// a breakout room, back to the main room, a host's visit) with the token
// Hearth gave for it; the key is the call's. The old room is left first
// (lk no longer names it, so its leaving is no end of the call here);
// a move that fails is mended as a lost connection is.
export async function moveTo(j: Joining, part: number) {
  const was = lk
  const by = way
  if (!was || !live || !by || live.phase !== 'in' || rejoining || live.call?.id !== j.call.id || j.call.endedAt) return
  if (j.call.keySeq > live.call.keySeq) receiveCall(j.call)
  lk = null
  set({ part, reconnecting: true, muteAudio: false })
  const kept = await leaveRoom(was)
  if (way !== by) return
  try {
    await open(j, null, kept)
    if (way === by) set({ reconnecting: false })
  } catch {
    if (way === by) void rejoin(lkRoom() ?? was)
  }
}

// relay sends one data message into each room a host has a ticket for
// (breakouts.ts: a broadcast), each through a hidden connection that
// publishes nothing else and leaves at once, under the call's key.
export async function relay(url: string, tokens: string[], topic: string, payload: Uint8Array<ArrayBuffer>) {
  const by = way
  const from = lk
  if (!by || !from || !live?.call) return
  while (by.talk && callKeyNow?.seq !== live.call.keySeq) {
    await loadKey(by, live.call)
    if (way !== by || lk !== from) return
  }
  const key = callKeyNow
  await Promise.all(tokens.map(async (t) => {
    const ring = key ? new CallKeys() : null
    if (key) ring?.set(key.key, key.n)
    const r = new Room({ encryption: ring ? { keyProvider: ring, worker: e2eeWorker() } : undefined })
    try {
      if (ring) await r.setE2EEEnabled(true)
      if (way !== by || lk !== from) return
      await r.connect(url, t, { autoSubscribe: false })
      if (way !== by || lk !== from) return
      if (callKeyNow && callKeyNow !== key) ring?.set(callKeyNow.key, callKeyNow.n)
      await r.localParticipant.publishData(payload, { reliable: true, topic })
      // The message leaves the data channel's buffer before the room goes.
      await new Promise((ok) => setTimeout(ok, 600))
    } finally {
      await r.disconnect()
    }
  }))
}

// onEvent is a call event while this chunk is loaded: a new key, a member
// asked to make one, or the one called saying no.
export async function onEvent(ev: TalkEvent) {
  const c = ev.call
  if (!live || !way || !c || live.call?.id !== c.id) return
  const by = way
  const current = receiveCall(c)
  // The other party can decline before our media key arrives.
  if (c.endedAt) return end('Call ended')
  if (ev.declined && ev.declined !== me() && !lk?.remoteParticipants.size && way.direct) return end('Declined')
  if (!lk) return
  if (by.talk && callKeyNow?.seq !== current.keySeq) {
    const room = lk
    try {
      await loadKey(by, current)
    } catch {
      // Rejoining asks for the latest ticket and retries a missed notice.
      if (lk === room && live?.phase === 'in') void rejoin(room)
      return
    }
    if (lk !== room) return
  }
  if (ev.rekey && by.talk && lowestHere()) await rekey(c, by, by.talk)
}

// lowestHere: of those in the call now, this person has the lowest id, so
// it is this device that seals the new key.
function lowestHere(): boolean {
  if (!lk) return false
  // By LiveKit's names: in a chat between servers those are its host's.
  const mine = Number(lk.localParticipant.identity)
  return [...lk.remoteParticipants.values()].every((p: RemoteParticipant) => Number(p.identity) > mine)
}

async function rekey(c: Call, by: Way, talk: Talk) {
  try {
    const n = ((callKeyNow?.n ?? 0) + 1) % 16
    const notice = await talk.sendCallNotice(c.room, c.startSeq, { notice: 'callkey', n })
    if (way !== by) return
    // Let the worker associate our notice with its sequence. Only use
    // the key the server accepted, as another member can be first.
    await talk.callKey(c.room, notice.seq, c.startSeq, notice.client)
    if (way !== by || (live?.call?.keySeq ?? 0) >= notice.seq) return
    const call = await api<Call>('POST', `/talk/rooms/${c.room}/calls/${c.id}/key`, { seq: notice.seq })
    if (way === by) await onEvent({ t: 'call', room: c.room, call })
  } catch {
    // Someone else's device made it first, or the chat's keys moved on
    // meanwhile: the next event brings the newer key.
  }
}

// leaveOnHide tells the server the page went (a closed tab, a reload,
// iOS taking Safari's page away), and keeps the call in the tab's memory
// from this moment, so a reload comes back into it.
// pageGone: the page is going away; LiveKit then disconnects by itself,
// and end must neither hang up nor forget the call (leaveOnHide said what
// there is to say).
let pageGone = false
// A page kept by the browser and shown again (the back button) is a page
// again; its call ended as it went (LiveKit left), so nothing is left to
// say, but the next call hangs up as usual.
addEventListener('pageshow', (e) => {
  if (e.persisted) pageGone = false
})
function leaveOnHide() {
  const c = live?.call
  if (!way) return
  pageGone = true
  entering = null
  if (live?.phase === 'in') rememberCall()
  if (c) void way.leave(c, true)
  // Retire requests that have no ticket or key yet as well as an open
  // room. The page leave above preserves the reload grace period.
  void end('', false)
}

function rememberCall() {
  const c = live?.call
  if (!c || !way || live?.phase !== 'in') return
  remember({ way: way.resume, call: c.id, room: c.room, video: live.video, at: Date.now(),
    mic: want.mic && live.mic && changing.mic !== lk, camera: want.camera && live.camera && changing.camera !== lk })
}

// The controls.
type Device = 'mic' | 'camera'
const changing: Partial<Record<Device, Room>> = {}
const sourceOf = (device: Device) => device === 'mic' ? Track.Source.Microphone : Track.Source.Camera

// adopt makes the call's own of a track opened before it, as if the call
// had opened it: a later restart keeps its device.
function adopt(source: Track.Source) {
  const t = given.get(source)
  given.delete(source)
  if (t?.readyState !== 'live') return
  const c = { ...t.getConstraints(), deviceId: t.getSettings().deviceId }
  const track = t.kind === 'audio' ? new LocalAudioTrack(t, c, false) : new LocalVideoTrack(t, c, false)
  track.source = source
  return track
}

// cover puts the background the person chose behind them, before their
// camera is sent (background/sending.ts, fetched only when there is one).
const cover = async (track?: LocalTrack) => {
  if (picks().background && track?.kind === Track.Kind.Video) await (await import('./background/sending')).cover(track)
}

// Only one device request at a time for each source and room. A prompt
// can outlive Leave or a press of Mute. Check again before publishing.
async function applyDevice(room: Room, device: Device, up?: Promise<boolean>) {
  if (changing[device] === room) return
  changing[device] = room
  const lp = room.localParticipant
  const source = sourceOf(device)
  try {
    while (lk === room) {
      const on = want[device]
      // A front-camera preference can compete with the chosen rear camera.
      const facingMode = chosen.has('videoinput') ? undefined : live?.facing
      const existing = lp.getTrackPublication(source)
      if (on && !existing) {
        const track = adopt(source) ?? (await lp.createTracks(device === 'mic' ? { audio: true, video: false } : { audio: false, video: { facingMode } }))[0]
        if (!track) throw new Error('No device')
        if (lk !== room || !want[device]) return track.stop()
        own.set(source, track.mediaStreamTrack)
        // Switching devices replaces the capture inside this publication.
        // On disconnect the publication can be gone before leaveRoom.
        const now = () => {
          if (lk !== room) return track.stop()
          own.set(source, track.mediaStreamTrack)
        }
        track.on(TrackEvent.Restarted, now)
        track.on(TrackEvent.TrackProcessorUpdate, now)
        await cover(track)
        // Opened while connecting: sent once connected, if still wanted.
        if ((up && !(await up)) || lk !== room || !want[device]) return track.stop()
        try {
          await lp.publishTrack(track, { source })
        } catch (e) {
          track.stop()
          throw e
        }
        if (lk !== room) return track.stop()
      } else if (existing) {
        if (on) await cover(existing.track)
        const pub = device === 'mic' ? await lp.setMicrophoneEnabled(on) : await lp.setCameraEnabled(on, { facingMode })
        if (lk !== room) return pub?.track?.stop()
      }
      if (want[device] === on) {
        // A quick off and on while publishTrack was waiting may have
        // disabled this track even though the last choice is on.
        const track = lp.getTrackPublication(source)?.track
        if (on && track && !track.isMuted) track.mediaStreamTrack.enabled = true
        break
      }
    }
  } catch {
    if (lk !== room) return
    // A denied or failed activation must not retry on a reconnect.
    want[device] = false
    lp.getTrackPublication(source)?.track?.stop()
    set({ [device]: false })
    rememberCall()
  } finally {
    if (changing[device] === room) delete changing[device]
  }
}

async function toggleDevice(device: Device) {
  if (!live || !way) return
  const on = !live[device]
  if (on && barred.includes(device)) return
  want[device] = on
  const room = lk
  // Cut capture immediately, including while a publication is pending.
  if (!on) {
    const source = sourceOf(device)
    letGo(source)
    const track = room?.localParticipant.getTrackPublication(source)?.track?.mediaStreamTrack ?? own.get(source)
    if (track) track.enabled = false
  }
  set({ [device]: on })
  if (!on) rememberCall()
  if (!room || room.state === ConnectionState.Disconnected || room.state === ConnectionState.Connecting) return
  await applyDevice(room, device)
  if (lk === room && on) rememberCall()
}

export const toggleMic = () => toggleDevice('mic')
export const toggleCamera = () => toggleDevice('camera')

// flipCamera turns a phone's camera between front and back.
export async function flipCamera() {
  if (!lk || !live) return
  const facing = live.facing === 'user' ? 'environment' : 'user'
  const room = lk
  const pub = room.localParticipant.getTrackPublication(Track.Source.Camera)
  if (!(pub?.track instanceof LocalVideoTrack)) return
  try {
    await pub.track.restartTrack({ facingMode: facing })
    if (lk !== room) return
    chosen.delete('videoinput')
    choosing.delete('videoinput')
    set({ facing })
  } catch { /* keep the previous choice */ }
}

// toggleScreen shares the screen, with its sound where the browser gives
// it (shareOptions), or stops both. The tracks are made here rather than
// by LiveKit's setScreenShareEnabled, so the sound is published as sound
// (SOUND), not with the microphone's settings.
let sharing: Room | null = null
export async function toggleScreen() {
  if (live?.screen) {
    // The picture can already be visible while its sound is starting.
    // Always cut capture immediately, even while publication is pending.
    const room = lk
    for (const source of [Track.Source.ScreenShare, Track.Source.ScreenShareAudio]) {
      own.get(source)?.stop()
      own.delete(source)
    }
    set({ screen: false })
    await room?.localParticipant.setScreenShareEnabled(false).catch(() => {})
    return
  }
  if (!lk || !live || sharing === lk || barred.includes('screen')) return
  const room = lk
  sharing = room
  const lp = room.localParticipant
  try {
    let tracks: LocalTrack[] = []
    try {
      // The picker; a person closing it is a refusal here.
      tracks = await lp.createScreenTracks(shareOptions())
      const picture = tracks.find((t) => t.source === Track.Source.ScreenShare)
      if (!picture || lk !== room) throw new Error('no picture')
      await lp.publishTrack(picture, SCREEN)
      if (lk !== room || picture.mediaStreamTrack.readyState !== 'live' || !lp.isScreenShareEnabled) throw new Error('share stopped')
      set({ screen: true })
    } catch {
      for (const t of tracks) t.stop()
      if (lk === room) set({ screen: false })
      return
    }
    // A sound that cannot be published leaves the picture shared.
    const sound = tracks.find((t) => t.source === Track.Source.ScreenShareAudio)
    if (sound) {
      const track = sound.mediaStreamTrack
      own.set(Track.Source.ScreenShareAudio, track)
      const posted = await lp.publishTrack(sound, SOUND).catch(() => undefined)
      if (lk === room && (!posted || track.readyState !== 'live' || !lp.isScreenShareEnabled)) {
        sound.stop()
        if (own.get(Track.Source.ScreenShareAudio) === track) own.delete(Track.Source.ScreenShareAudio)
        if (posted) await lp.unpublishTrack(sound).catch(() => {})
      }
    }
  } finally {
    if (sharing === room) sharing = null
  }
}

export async function toggleHand() {
  if (!lk || !live) return
  const on = !live.hand
  const room = lk
  await room.localParticipant.setAttributes({ hand: on ? '1' : '' }).then(() => {
    if (lk === room) set({ hand: on })
  }, () => {})
}

export const toggleGrid = () => set({ grid: !live?.grid })
export const setPage = (page: number) => set({ page })
export { mainOf }

// A tile is a person's camera, or the screen they share.
export type Tile = { key: string; p: Participant; screen: boolean }

// tiles are what the call shows: everyone's camera, oneself last, and
// each screen shared.
export function tiles(): Tile[] {
  if (!lk) return []
  return [...lk.remoteParticipants.values(), lk.localParticipant].flatMap((p) => {
    const camera = { key: `${p.identity}/c`, p, screen: false }
    const screen = p.getTrackPublication(Track.Source.ScreenShare)
    // Muted: a host stopped it, and an older app has not let go of it yet.
    return screen?.track && !screen.isMuted ? [camera, { key: `${p.identity}/s`, p, screen: true }] : [camera]
  })
}

// order: the grid's tiles by key in their last order (stage.ts, arrange),
// kept with the call rather than the view, so minimising the call and
// opening it again keeps everyone's place and the page.
let order: string[] = []

// gridPage is the grid's page of tiles: `size` a page (LiveKit sends no
// picture for a tile not drawn, so a large meeting costs one page), the
// one speaking always on the first.
export function gridPage<T extends Parameters<typeof arrange>[1][number]>(tiles: T[], size: number) {
  const all = arrange(order, tiles, size)
  order = all.map((t) => t.key)
  const pages = Math.ceil(all.length / size)
  const at = Math.min(live?.page ?? 0, pages - 1)
  return { shown: all.slice(at * size, (at + 1) * size), at, pages }
}

// Some browsers leave startAudio pending until a press. Offer the sound
// button after a second, still accepting a later success. A new press,
// a playback event or leaving retires the previous attempt.
let playback: { timer: ReturnType<typeof setTimeout> } | undefined
function clearPlayback() {
  clearTimeout(playback?.timer)
  playback = undefined
}

function playbackChanged(room: Room, muted = !room.canPlaybackAudio) {
  if (lk !== room) return
  clearPlayback()
  if (live?.muteAudio !== muted) set({ muteAudio: muted })
}

export async function hearSound() {
  const room = lk
  if (!room) return
  clearPlayback()
  const attempt = { timer: setTimeout(() => {
    if (playback === attempt && lk === room) set({ muteAudio: true })
  }, 1000) }
  playback = attempt
  let muted = true
  try {
    await room.startAudio()
    muted = !room.canPlaybackAudio
  } catch { /* a fresh press can try again */ }
  if (playback === attempt) playbackChanged(room, muted)
}

export async function useDevice(kind: MediaDeviceKind, id: string) {
  const room = lk
  if (!room) return
  const change = room.switchActiveDevice(kind, id).catch(() => false)
  choosing.set(kind, change)
  const ok = await change
  if (choosing.get(kind) !== change) return
  choosing.delete(kind)
  if (lk !== room) return
  if (ok) {
    if (id && id !== 'default') chosen.set(kind, id)
    else chosen.delete(kind)
  }
  redraw()
  return ok
}

// A hidden tab may wait indefinitely to list devices. Rejoin promptly
// with browser defaults if enumeration is blocked or the headset is gone.
async function availableChoices(): Promise<Partial<Record<MediaDeviceKind, string>>> {
  const requested = [...chosen]
  let timer: ReturnType<typeof setTimeout> | undefined
  try {
    const devices = await Promise.race([
      navigator.mediaDevices.enumerateDevices(),
      new Promise<MediaDeviceInfo[]>((resolve) => { timer = setTimeout(() => resolve([]), 350) }),
    ])
    return Object.fromEntries(requested.filter(([kind, id]) =>
      // An input without a name is not told apart yet: no leave was given.
      devices.some((d) => d.kind === kind && (d.deviceId === id || (!d.deviceId && kind !== 'audiooutput')))))
  } catch {
    return {}
  } finally {
    clearTimeout(timer)
  }
}

export const devices = (kind: MediaDeviceKind) => Room.getLocalDevices(kind, false)

export function hangUp() {
  entering = null
  return end('')
}

// end leaves the call, says why for a moment when there is a reason, and
// takes the layer down. However it ends (Hang up, no answer, declined,
// the other gone, LiveKit dropping us), the server is told at once
// (leave): the call is over the moment nobody is in it, and the chat
// shows its line from the answer, not from LiveKit's timeout twenty
// seconds later, which left Join on screen after the call. Not (tell
// false) when the call only moved to the person's other device.
// The server hears it before LiveKit does (up to LEAVE_WAIT): in a direct
// call the other side then gets the call over (Call ended) first, not
// LiveKit's word that this side went, which had it wait for this one to
// come back (Maintainer, 2026-12-13).
const LEAVE_WAIT = 2_000
let ending: Promise<void> | null = null
// stay is how long the note shows before the call's screen goes.
function end(note: string, tell = true, stay = 2500): Promise<void> {
  // Retire this attempt synchronously. A late rejection cannot end its
  // successor, even during the wait for the server to acknowledge Leave.
  if (ending) return ending
  const by = way
  way = null
  rejoining = null
  chosen.clear()
  choosing.clear()
  // The retired room also holds device IDs in its options and participant.
  if (Reflect.get(globalThis, 'hearthCall')) Reflect.deleteProperty(globalThis, 'hearthCall')
  callKeyNow = null
  readingKey = null
  ending = finish(by, note, tell, stay).finally(() => { ending = null })
  return ending
}

async function finish(by: Way | null, note: string, tell: boolean, stay: number) {
  clearTimeout(noAnswer)
  clearTimeout(alone)
  clearPlayback()
  const room = lk
  lk = null
  keys = null
  removeEventListener('pagehide', leaveOnHide)
  settleLeaves()
  const c = live?.call
  setLayer({ inCall: 0 })
  for (const t of [...own.values(), ...given.values()]) t.stop()
  given.clear()
  own.clear()
  if (!pageGone) {
    remember(null)
    // A call the server ended (its event) needs no word back.
    if (tell && c && !c.endedAt) await Promise.race([by?.leave(c, false), new Promise((r) => setTimeout(r, LEAVE_WAIT))])
  }
  if (room && room.state !== ConnectionState.Disconnected) await room.disconnect().catch(() => {})
  if (!live) return
  if (note) {
    set({ phase: 'over', note, reconnecting: false, stalled: false, waitingFor: undefined, muteAudio: false })
    const was = live
    setTimeout(() => {
      if (live === was) close()
    }, stay)
  } else close()
}

function close() {
  live = null
  order = []
  way = null
  chat?.reset()
  for (const l of listeners) l()
  setLayer({ live: false })
}
