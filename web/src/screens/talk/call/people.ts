// What a host has of the people in the call (internal/talk moderation.go;
// docs/decisions.md, "Talk's calls: moderation"): what the others may use,
// who may all the same, who was removed, and how long each has spoken.
// Hearth and LiveKit enforce it; this asks, and reads it again when Hearth
// says on the data channel that another host changed it. Part of the call's
// extras (Extras.tsx), followed by a host, and by everyone on the server that
// carries a call with people of other servers: only a host gets an answer.
import { RoomEvent, type Participant } from 'livekit-client'
import type { Schemas } from '../../../api/client'
import { askCall } from './breakouts'
import * as live from './live'
import { eachRoom } from './rooms'
import { Spoke } from './spoke'

export type Moderation = Schemas['TalkModeration']
export type Act = Schemas['TalkHostAct']

let state: { mod: Moderation | null } = { mod: null }
let call = 0
export let spoke = new Spoke()
const listeners = new Set<() => void>()

export const getPeople = () => state
export function subscribe(l: () => void) {
  listeners.add(l)
  return () => {
    listeners.delete(l)
  }
}

function set(mod: Moderation | null) {
  state = { mod }
  for (const l of listeners) l()
}

// follow starts with the call this tab is in, once for each. What was
// spoken before a move to another room stays counted.
export function follow() {
  const c = live.getLive()?.call?.id ?? 0
  if (!c || c === call) return
  call = c
  spoke = new Spoke()
  set(null)
  const off = live.onData('hearth.moderation', () => void refresh())
  eachRoom((room) => {
    const speaking = (who: Participant[]) => spoke.now(who.map((p) => p.identity), Date.now())
    room.on(RoomEvent.ActiveSpeakersChanged, speaking)
    // Whoever speaks already: LiveKit says only what changes.
    speaking(room.activeSpeakers)
    return () => {
      room.off(RoomEvent.ActiveSpeakersChanged, speaking)
      speaking([])
    }
  }, () => {
    off()
    if (call === c) call = 0
  })
  void refresh()
}

const refresh = () => ask('GET').catch(() => {})

/** act does one thing as the host. */
export const act = (a: Act) => ask('POST', a)

async function ask(method: string, body?: Act) {
  const of = call
  const mod = await askCall<Moderation>(method, '/moderation', body)
  if (of === call && mod.version >= (state.mod?.version ?? 0)) set(mod)
}
