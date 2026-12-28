// What a host turned off for this person (internal/talk/moderation.go). For
// as long as they may not use something LiveKit's server refuses it: here it
// is turned off as if they had pressed the button, so its device closes and
// a reconnection does not bring it back, and the call says so (Extras.tsx).
// A host's Mute alone they may undo. Part of the call's extras, followed for
// as long as the call goes on, also while it is small.
import { RoomEvent, Track, type LocalTrackPublication } from 'livekit-client'
import * as live from './live'
import { eachRoom } from './rooms'

type Source = 'mic' | 'camera' | 'screen'
const NAMES = { mic: 'microphone', camera: 'camera', screen: 'screen sharing' }
const LIVEKIT = { mic: Track.Source.Microphone, camera: Track.Source.Camera, screen: Track.Source.ScreenShare }
const TURN = { mic: live.toggleMic, camera: live.toggleCamera, screen: live.toggleScreen }
const SOURCES = Object.keys(NAMES) as Source[]

// How long a Mute that may be undone is said.
const SAID_FOR = 6_000

let line = ''
let call = 0
const listeners = new Set<() => void>()

/** getHeld is what to say of it, '' for nothing. */
export const getHeld = () => line
export function subscribe(l: () => void) {
  listeners.add(l)
  return () => {
    listeners.delete(l)
  }
}

function say(next: string) {
  line = next
  for (const l of listeners) l()
}

/** lineOf says which are turned off: "The host turned off your camera and screen sharing". */
export const lineOf = (off: Source[]) => off.length === 0 ? ''
  : `The host turned off your ${off.map((s) => NAMES[s]).join(', ').replace(/, ([^,]*)$/, ' and $1')}`

/** notAllowed: which of them someone with this LiveKit permission may not
 *  send. No sources named is all of them. */
export function notAllowed(p?: { canPublish: boolean; canPublishSources: number[] }): Source[] {
  if (!p) return []
  return SOURCES.filter((s) => !p.canPublish || (p.canPublishSources.length > 0 && !p.canPublishSources.includes(Track.sourceToProto(LIVEKIT[s]))))
}

const turnOff = (s: Source) => { if (live.getLive()?.[s]) void TURN[s]() }

// follow starts with the call this tab is in, once for each.
export function follow() {
  const c = live.getLive()?.call?.id ?? 0
  if (!c || c === call) return
  call = c
  let held: Source[] = []
  let timer: ReturnType<typeof setTimeout> | undefined
  const muted = live.onData('hearth.muted', (payload, from) => {
    // From Hearth itself only, never from somebody in the call.
    if (from) return
    const s = SOURCES.find((x) => new TextDecoder().decode(payload) === `{"source":"${x}"}`)
    if (!s) return
    turnOff(s)
    say(lineOf([...new Set([...held, s])]))
    clearTimeout(timer)
    timer = setTimeout(() => say(lineOf(held)), SAID_FOR)
  })
  eachRoom((room) => {
    const me = room.localParticipant
    const look = () => {
      held = notAllowed(me.permissions)
      live.bar(held)
      held.forEach(turnOff)
      if (lineOf(held) !== line) say(lineOf(held))
    }
    // LiveKit took the track away: its device is closed too.
    const gone = (pub: LocalTrackPublication) => {
      if (held.some((s) => LIVEKIT[s] === pub.source)) pub.track?.stop()
    }
    room.on(RoomEvent.ParticipantPermissionsChanged, look).on(RoomEvent.Connected, look).on(RoomEvent.LocalTrackUnpublished, gone)
    look()
    return () => {
      room.off(RoomEvent.ParticipantPermissionsChanged, look).off(RoomEvent.Connected, look).off(RoomEvent.LocalTrackUnpublished, gone)
    }
  }, () => {
    muted()
    clearTimeout(timer)
    if (call === c) call = 0
    live.bar([])
    say('')
  })
}
