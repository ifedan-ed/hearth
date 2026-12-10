// The streaming helpers, the hold-back (ready.ts), the reveal's pace
// (pace.ts) and the live turn's reveal (live.ts), as a chunk of their own, so the Copilot's first use stays
// as light as before (docs/performance.md, "Copilot answers as they are
// written"): it is fetched when a conversation is shown, once the page
// is idle, with a chat being opened (which waits for it), and at the
// latest when a question is sent, long before the first word can
// arrive. Until it has come, an answer is drawn as it arrives, as before.
import { createElement } from 'react'
import type { Block } from '../activity'
import type { ActivityProps } from '../Activity'
import type { ConfirmProps } from '../views/Confirm'
import type { ChatItem, ChatSource, ToolStep, TurnEvent } from '../capi'
import { applyLive, type Live, type Turn } from '../thread'
import type { ChatStore } from '../store'

type Helpers = typeof import('./helpers')
let helpers: Helpers | null = null
let loading: Promise<unknown> | null = null

/** loadStream fetches the helpers (once). */
export function loadStream(): Promise<unknown> {
  loading ??= import('./helpers').then((m) => { helpers = m }, () => { loading = null })
  return loading
}

/**
 * watchChat follows a store's open chat for turns made on other devices
 * (watch.ts), once the helpers are here; it returns the end of the watch.
 */
export function watchChat(store: ChatStore): () => void {
  return helpers ? helpers.watch(store) : () => {}
}

/** readyText is the part of an answer being written that is ready to draw. */
export function readyText(text: string): string {
  return helpers ? helpers.readyMarkdown(text) : text
}

/**
 * numbered is an answer's text with its citations numbered in reading
 * order (citeorder.ts), and the sources it cites under those numbers.
 * Opening a chat waits for the helpers (store.ts) and a question fetches
 * them long before its answer cites anything, so only a failed fetch
 * leaves the marks as text, never with numbers that later change.
 */
export function numbered(text: string, sources: Map<number, ChatSource>): { text: string; shown: ChatSource[] } {
  return helpers ? helpers.numbered(text, sources) : { text, shown: [] }
}

/**
 * references is an answer's sources as text, for its copy (citeorder.ts);
 * empty in the rare case numbered left the marks as text too.
 */
export function references(shown: ChatSource[], origin: string): string {
  return helpers ? helpers.references(shown, origin) : ''
}

/** withEvent applies a stream event to the live turn (live.ts); words unpaced until the helpers are here. */
export function withEvent(l: Live, e: TurnEvent): Live {
  return helpers ? helpers.withEvent(l, e) : applyLive(l, e)
}

/** advance is one frame of the reveal (live.ts). */
export function advance(l: Live, dt: number, now: number): { live: Live; more: boolean } {
  return helpers ? helpers.advance(l, dt, now) : { live: { ...l, reveal: undefined }, more: false }
}

/** revealed is the live turn as drawn (live.ts). */
export function revealed(l: Live): Turn {
  return helpers && l.reveal ? helpers.revealed(l) : l.turn
}

/**
 * blocksOf is a turn's items as drawn (activity.ts): runs of thoughts and
 * steps apart from the words. Until the helpers are here (only a new
 * chat's first moments), every item stands alone, as before.
 */
export function blocksOf(items: ChatItem[]): Block[] {
  return helpers ? helpers.blocksOf(items) : items.map((it) => ({ kind: 'item', it }))
}

// drawn is one of the helpers' components, drawn once they are here
// (they always are for a chat opened: it waits for them).
function drawn<P extends object>(name: 'Activity' | 'StepsMenu' | 'Step' | 'Confirm') {
  return (p: P) => (helpers ? createElement(helpers[name] as (p: P) => ReturnType<typeof createElement>, p) : null)
}

/** ActivityView draws a run of activity (Activity.tsx); only blocksOf makes them. */
export const ActivityView = drawn<ActivityProps>('Activity')
/** StepsMenu is the answer's ⋯ while its steps are hidden (Activity.tsx). */
export const StepsMenu = drawn<{ turn: Turn }>('StepsMenu')
/** StepView is a step that stands on its own (a result with a view: views/Step.tsx). */
export const StepView = drawn<{ step: ToolStep }>('Step')
/** ConfirmView is a proposed action's card (views/Confirm.tsx). */
export const ConfirmView = drawn<ConfirmProps>('Confirm')
