// A chat as the browser holds it: the branch shown, as turns (a question
// and the run answering it), plus the turn being written now. Everything
// here is pure, so the tests drive it directly (thread.test.ts); store.ts
// runs it against the server.
//
// Why turns and not the server's flat list of items: every control of the
// new chat belongs to a turn (a question's versions and its arrows, the
// answers to it and theirs, regenerate, edit, branch from here), and a
// long chat arrives in windows of turns (S3a: turns, before, more). A
// settled turn is never changed in place: a change makes a new object, so
// the thread's drawing (Thread.tsx) skips every turn whose object is the
// same, and the turn being written lives apart (Live) so a streamed word
// re-renders that turn alone, never the whole thread.
import type { Pace } from './stream/pace'
import type { Chat, ChatInfo, ChatItem, ChatSource, ChatTurn, RunInfo, TurnEvent } from './capi'

/** Turn is one question on the branch shown and the run shown for it. */
export type Turn = {
  // key: the question's message id, or a negative number while it is new
  // and the server has not named it yet.
  key: number
  question: ChatItem
  // items: the run's answers, steps and proposed actions, in order.
  items: ChatItem[]
  // meta: the choices around it (versions, runs, attachments); null for a
  // new turn until the server's "run" event.
  meta: ChatTurn | null
}

/** Thread is the settled part of a chat. */
export type Thread = {
  info: ChatInfo | null
  turns: Turn[]
  sources: ChatSource[]
  // more: older turns of this branch are on the server, not here yet.
  more: boolean
  // busy: an answer is being written somewhere (this tab or another).
  busy: boolean
  // owner: whose it is (a chat shared by link).
  owner?: string
}

/**
 * Live is the turn being written: it replaces the thread's turns from
 * index cut on (an edit or a regenerated answer replaces a turn and what
 * followed it; a new question appends), so the screen draws
 * turns.slice(0, cut), then this one.
 */
export type Live = {
  cut: number
  turn: Turn
  // done: the stream has ended (the settled turn is being fetched);
  // error: why it ended badly.
  done: boolean
  error: string
  // firstMs: when the first word came, as the server timed it.
  firstMs?: number
  // reveal: how much of the answer being written (item id) is shown;
  // none: all of it (store.ts paces it, stream/pace.ts).
  reveal?: { id: string; pace: Pace }
}

export const emptyThread: Thread = { info: null, turns: [], sources: [], more: false, busy: false }

/**
 * turnsOf groups a window's items into turns: each question starts one,
 * and the run's items follow it. meta[i] is the i-th question's choices
 * (the server sends them in the same order).
 */
export function turnsOf(items: ChatItem[], meta: ChatTurn[]): Turn[] {
  const out: Turn[] = []
  for (const it of items) {
    if (it.kind === 'user') {
      const m = meta[out.length] ?? null
      out.push({ key: m?.message ?? Number(it.id), question: it, items: [], meta: m })
    } else if (out.length > 0) {
      out[out.length - 1].items.push(it)
    }
  }
  return out
}

/** fromChat is a chat window from the server as a thread. */
export function fromChat(c: Chat): Thread {
  const { items, turns, sources, more, busy, owner, ...info } = c
  return { info, turns: turnsOf(items, turns), sources, more, busy, owner }
}

/**
 * withOlder puts an older window (the turns before the first one shown)
 * in front. Turns already here win: the window was asked for before the
 * person could change them, but keys are compared to be sure.
 */
export function withOlder(t: Thread, older: Chat): Thread {
  const have = new Set(t.turns.map((x) => x.key))
  const add = turnsOf(older.items, older.turns).filter((x) => !have.has(x.key))
  return { ...t, turns: [...add, ...t.turns], more: older.more, sources: mergeSources(t.sources, older.sources) }
}

/**
 * settle ends a live turn: the thread's turns before the cut, then the
 * settled turns the server sent for the end of the branch (a window of
 * the newest turns, which may overlap the ones kept: the server's copy
 * wins, as it carries the new versions and runs).
 */
export function settle(t: Thread, cut: number, tail: Chat): Thread {
  const fresh = turnsOf(tail.items, tail.turns)
  const keys = new Set(fresh.map((x) => x.key))
  const kept = t.turns.slice(0, cut).filter((x) => !keys.has(x.key))
  const { items: _i, turns: _t, sources, more: _m, busy, owner: _o, ...info } = tail
  return { info, turns: [...kept, ...fresh], sources: mergeSources(t.sources, sources), more: t.more, busy }
}

function mergeSources(a: ChatSource[], b: ChatSource[]): ChatSource[] {
  if (b.length === 0) return a
  const byN = new Map(a.map((s) => [s.n, s]))
  for (const s of b) byN.set(s.n, s)
  return [...byN.values()].sort((x, y) => x.n - y.n)
}

let made = 0

/** asWorking is an answer whose words turned out to be working: they join its reasoning. */
export function asWorking(a: ChatItem): ChatItem {
  const r = (a.reasoning ?? '').trimEnd()
  return { ...a, reasoning: r ? `${r}\n\n${a.text}` : a.text, text: '' }
}

/** startLive is a new live turn: the question as typed, nothing answered yet. */
export function startLive(cut: number, text: string, question?: ChatItem): Live {
  const key = -++made
  return { cut, done: false, error: '', turn: { key, question: question ?? { kind: 'user', id: String(key), text }, items: [], meta: null } }
}

// A run's first figures, as the "run" event gives them.
function metaOf(r: RunInfo, prev: ChatTurn | null): ChatTurn {
  return {
    message: r.prompt,
    run: r.id,
    // A new question's versions and its other answers come with the
    // settled turn; until then, what is known.
    versions: prev?.versions ?? [r.prompt],
    runs: [...(prev?.runs.filter((x) => x.id !== r.id) ?? []), r],
    attachments: prev?.attachments ?? [],
  }
}

/**
 * applyLive is the live turn after one event of its stream. Events about
 * the chat (its id and title) and sources are the store's; this is the
 * turn's own: words, reasoning, steps, actions, its end.
 */
export function applyLive(l: Live, e: TurnEvent): Live {
  const items = l.turn.items
  const last = items[items.length - 1]
  // Words go into the answer being written, or start one (after a tool
  // step the model writes a new answer).
  const write = (patch: (a: ChatItem) => ChatItem): Live => {
    const writing = last?.kind === 'answer' && last.id.startsWith('live-')
    const next = writing ? [...items.slice(0, -1), patch(last)] : [...items, patch({ kind: 'answer', id: `live-${++made}`, text: '', model: l.turn.meta?.runs.at(-1)?.model })]
    return { ...l, turn: { ...l.turn, items: next } }
  }
  const put = (it: ChatItem, same: (x: ChatItem) => boolean): Live => {
    const at = items.findIndex(same)
    if (at >= 0) return { ...l, turn: { ...l.turn, items: items.map((x, i) => (i === at ? it : x)) } }
    // A step or action after words: those words were working ("I'll read
    // the file first"), never the answer (Maintainer, 2026-12-02); they join
    // the reasoning, shown only in the Summary, as the server stores the
    // chat (internal/copilot chats.go, working).
    const prior = last?.kind === 'answer' && last.text ? [...items.slice(0, -1), asWorking(last)] : items
    return { ...l, turn: { ...l.turn, items: [...prior, it] } }
  }
  switch (e.type) {
    case 'run': {
      const r = e.run!
      const meta = metaOf(r, l.turn.meta)
      // A new question gets its id; an answer again keeps its question.
      const question = l.turn.key < 0 ? { ...l.turn.question, id: String(r.prompt) } : l.turn.question
      return { ...l, turn: { ...l.turn, question, meta } }
    }
    case 'reasoning':
      return write((a) => ({ ...a, reasoning: (a.reasoning ?? '') + (e.text ?? '') }))
    case 'text':
      return write((a) => ({ ...a, text: (a.text ?? '') + (e.text ?? '') }))
    case 'step': {
      const s = e.step!
      return put({ kind: 'step', id: s.id, step: s }, (x) => x.kind === 'step' && x.step?.id === s.id)
    }
    case 'action': {
      const a = e.action!
      return put({ kind: 'action', id: String(a.id), action: a }, (x) => x.kind === 'action' && x.action?.id === a.id)
    }
    case 'done':
      return { ...l, done: true, firstMs: e.firstMs ?? l.firstMs }
    case 'error':
      return { ...l, done: true, error: e.error ?? 'Something went wrong' }
  }
  return l
}


/** withSource is the thread's sources with one more (or one changed). */
export function withSource(sources: ChatSource[], s: ChatSource): ChatSource[] {
  return mergeSources(sources, [s])
}

/** waiting says whether a turn has an action waiting for the person. */
export function waiting(t: Turn): boolean {
  return t.items.some((it) => it.kind === 'action' && it.action?.state === 'pending')
}

/**
 * Position is "2 of 3": where a turn's shown version (or answer) is among
 * its siblings, and the neighbours the arrows go to.
 */
export type Position = { at: number; of: number; prev?: number; next?: number }

function position(ids: number[], id: number): Position | null {
  if (ids.length < 2) return null
  const i = ids.indexOf(id)
  if (i < 0) return null
  return { at: i + 1, of: ids.length, prev: ids[i - 1], next: ids[i + 1] }
}

/** versionsOf is where a turn's question is among its versions (edits). */
export function versionsOf(t: Turn): Position | null {
  return t.meta ? position(t.meta.versions, t.meta.message) : null
}

/** answersOf is where a turn's answer is among the runs answering it. */
export function answersOf(t: Turn): Position | null {
  return t.meta ? position(t.meta.runs.map((r) => r.id), t.meta.run) : null
}

/** shownRun is the run a turn shows, with its figures. */
export function shownRun(t: Turn): RunInfo | undefined {
  return t.meta?.runs.find((r) => r.id === t.meta!.run)
}
