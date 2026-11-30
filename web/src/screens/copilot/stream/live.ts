// The live turn's reveal (store.ts runs it, Thread.tsx draws it), in the
// streaming chunk (helpers.ts): a stream event applied with its reveal,
// one frame's step, and the turn as drawn.
import type { TurnEvent } from '../capi'
import { applyLive, type Live, type Turn } from '../thread'
import { step } from './pace'

/**
 * withEvent applies a stream event to the live turn and its reveal: words
 * go into the buffer of the answer being written (a new answer's reveal
 * starts at nothing; words after everything was shown start where the
 * shown text ends); anything else but reasoning shows all.
 */
export function withEvent(l: Live, e: TurnEvent): Live {
  const next = applyLive(l, e)
  if (e.type === 'reasoning') return next
  if (e.type !== 'text') return next.reveal ? { ...next, reveal: undefined } : next
  const items = next.turn.items
  const it = items[items.length - 1]
  if (l.reveal?.id === it.id) return next
  const before = l.turn.items.find((x) => x.id === it.id)?.text ?? ''
  return { ...next, reveal: { id: it.id, pace: { shown: before.length, owed: 0, at: -Infinity } } }
}

/**
 * advance is one frame (dt ms long, ending at now) of the reveal: the
 * live turn after it (the same object when nothing was revealed), and
 * whether more is buffered.
 */
export function advance(l: Live, dt: number, now: number): { live: Live; more: boolean } {
  const r = l.reveal
  if (!r) return { live: l, more: false }
  const text = l.turn.items.find((it) => it.id === r.id)?.text ?? ''
  const pace = step(text, r.pace, dt, now)
  const more = pace.shown < text.length
  return { live: pace === r.pace ? l : { ...l, reveal: { id: r.id, pace } }, more }
}

/**
 * revealed is the live turn as drawn: the answer being written cut to
 * what its reveal has shown (the same turn when all of it is shown).
 */
export function revealed(l: Live): Turn {
  const r = l.reveal
  if (!r) return l.turn
  const items = l.turn.items
  const at = items.findIndex((it) => it.id === r.id)
  const text = at >= 0 ? items[at].text ?? '' : ''
  if (at < 0 || r.pace.shown >= text.length) return l.turn
  const cut = { ...items[at], text: text.slice(0, r.pace.shown) }
  return { ...l.turn, items: items.map((it, i) => (i === at ? cut : it)) }
}
