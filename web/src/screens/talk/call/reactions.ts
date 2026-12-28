// Reactions in a call: an emoji shown for a moment over the tile of whoever
// sent it (Reactions.tsx). They go between the browsers in the room over
// LiveKit's data channel, under the call's key where it has one, and are
// kept nowhere. A program that does not know the topic passes them over.
import * as live from './live'

const TOPIC = 'hearth.react'

// EMOJI is all there is to choose from, and all that is taken from others.
export const EMOJI = [['👍', 'Thumbs up'], ['👏', 'Clapping'], ['❤️', 'Heart'], ['😂', 'Laughing'], ['😮', 'Surprised'], ['🎉', 'Celebrating']] as const

const SHOWN_FOR = 4_000

// Shown is somebody's last reaction, by who sent it as LiveKit names them.
export type Shown = { who: string; emoji: string; n: number }

let shown: Shown[] = []
let n = 0
const listeners = new Set<() => void>()

export const getShown = () => shown
export function subscribe(l: () => void) {
  listeners.add(l)
  return () => {
    listeners.delete(l)
  }
}

function set(next: Shown[]) {
  shown = next
  for (const l of listeners) l()
}

// show puts a reaction over a person's tile, in place of their last.
function show(who: string, emoji: string) {
  const s = { who, emoji, n: ++n }
  set([...shown.filter((x) => x.who !== who), s])
  setTimeout(() => shown.includes(s) && set(shown.filter((x) => x !== s)), SHOWN_FOR)
}

/** hear shows the others' reactions, until the function it gives is called. */
export const hear = () => live.onData(TOPIC, (payload, from) => {
  const emoji = new TextDecoder().decode(payload)
  if (from && EMOJI.some(([e]) => e === emoji)) show(from, emoji)
})

export function react(emoji: string) {
  const me = live.lkRoom()?.localParticipant
  if (!me) return
  show(me.identity, emoji)
  void me.publishData(new TextEncoder().encode(emoji), { reliable: true, topic: TOPIC }).catch(() => {})
}
