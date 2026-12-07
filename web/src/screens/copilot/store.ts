// One conversation against the server: opening a chat by windows,
// older turns as the person scrolls up, sending (a new question, an
// edit, a question after an earlier answer), answering again, moving
// between versions and answers, stopping, deciding actions. The full
// screen and the panel each hold one (useChatStore).
//
// Why a store with subscriptions rather than React state: a streamed word
// must re-render the turn being written and nothing else. The thread and
// the live turn are separate snapshots (useSyncExternalStore compares
// each by identity), and words arriving within one frame are drawn in
// one commit: a fast model sends many words a frame, and drawing each
// would redo the live turn's Markdown that many times for nothing.
//
// The answer's words are not drawn as they arrive but revealed at a
// steady pace (stream/pace.ts), a word or more each frame, by the same
// frame that draws: one commit a frame at most, and none once the
// buffer is drained. A step, an action, the end or a stop shows all.
import { useEffect, useRef, useState, useSyncExternalStore } from 'react'
import { ApiError } from '../../api/client'
import { capi, streamTurn, type ChatInfo, type TurnEvent } from './capi'
import { on as onEvent, onCatchUp } from '../../lib/events'
import { advance, loadStream, withEvent } from './stream'
import { emptyThread, fromChat, settle, startLive, withOlder, withSource, type Live, type Thread, type Turn } from './thread'
import type { OpenedFile } from '../../shell/modules'

// FIRST is how many turns a chat opens with: enough to fill a tall
// screen, few enough that the newest screenful is drawn at once (a chat
// of 500 messages opened in 118 to 442 ms when every turn was drawn).
// OLDER is how many more come each time the person reaches the top.
export const FIRST = 10
export const OLDER = 20
// After a dropped stream, a turn still running on the server is read
// again every WAIT ms, for at most DROPPED_FOR ms (a turn's rounds stop
// starting after two minutes on the server; its wrap-up follows).
const WAIT = 1500
const DROPPED_FOR = 180_000

/** State is everything a conversation's screen draws. */
export type State = {
  thread: Thread
  live: Live | null
  // loading: the chat is being opened; failed: it could not be (retry).
  loading: boolean
  failed: string
  // older: older turns are being fetched.
  older: boolean
  // error: why the last thing done failed (shown under the thread).
  error: string
}

/** Send is what the composer sends. */
export type Send = {
  text: string
  model?: string
  // pictures: the image model may make pictures for it (the composer's
  // switch); left out, the person's setting.
  pictures?: boolean
  attachments?: number[]
  // after: the index of the turn whose answer this question follows
  // (branch from here); the end of the chat when left out, sent as the
  // answer last seen, which the server puts after any newer answer of
  // that branch (asked meanwhile on another device) instead of beside it.
  after?: number
  // edit: send as a new version of this turn's question (its index).
  edit?: number
  // page: what the person has open ("Files, folder /Projects").
  page?: string
  // folder: a new chat's folder (its project's instructions and files
  // are told from the first question); ignored in a chat that exists.
  folder?: number
  // open: the book or PDF open beside the panel (the reader, the PDF
  // workspace), which the Copilot's book tools then work on.
  open?: OpenedFile
}

/** Where is what the person has open as they ask: the page in words, and the file. */
export type Where = { page: string; open?: OpenedFile }

type Listener = () => void
type Schedule = (fn: () => void) => void
type Clock = () => number

const frame: Schedule = (fn) => requestAnimationFrame(() => fn())
const now: Clock = () => performance.now()
// FRAME is the frame length assumed when a reveal starts (ms).
const FRAME = 16

export class ChatStore {
  private s: State = { thread: emptyThread, live: null, loading: false, failed: '', older: false, error: '' }
  private listeners = new Set<Listener>()
  // queued: a frame is asked for; last: when the last frame ran, while
  // a reveal goes on (0: none).
  private queued = false
  // dirty: the state changed since the last drawing.
  private dirty = false
  private last = 0
  private abort: AbortController | null = null
  // mine: the runs this store streamed; their live events are its own.
  private mine = new Set<number>()
  private opened = 0
  // shared: the link's token, for a chat someone shared.
  private shared = ''
  // A new question's chat once the server names it (the address follows).
  onChat: (c: ChatInfo) => void = () => {}

  constructor(private readonly schedule: Schedule = frame, private readonly clock: Clock = now) {}

  get state(): State {
    return this.s
  }

  subscribe = (fn: Listener) => {
    this.listeners.add(fn)
    return () => { this.listeners.delete(fn) }
  }

  private set(patch: Partial<State>, now = true) {
    this.s = { ...this.s, ...patch }
    if (now) this.emit()
    else {
      this.dirty = true
      this.queue()
    }
  }

  // queue asks for a frame: the words and sources of one frame are drawn
  // together.
  private queue() {
    if (this.queued) return
    this.queued = true
    this.schedule(() => this.frame())
  }

  // frame reveals the next words of the answer being written, then draws;
  // while more are buffered it asks for the next frame.
  private frame() {
    this.queued = false
    const l = this.s.live
    if (l?.reveal) {
      const t = this.clock()
      const { live, more } = advance(l, this.last ? t - this.last : FRAME, t)
      if (live !== l) {
        this.s = { ...this.s, live }
        this.dirty = this.dirty || live.reveal?.pace.shown !== l.reveal.pace.shown
      }
      this.last = more ? t : 0
      if (more) this.queue()
    }
    // Drawn only when something changed: a frame that revealed nothing
    // (waiting out GAP) makes no commit.
    if (this.dirty) {
      this.dirty = false
      this.emit()
    }
  }

  private emit() {
    this.dirty = false
    for (const fn of this.listeners) fn()
  }

  get id(): number | null {
    return this.s.thread.info?.id ?? null
  }

  /** open shows a chat (null: a new one), its newest turns first. */
  async open(id: number | null) {
    if (id !== null && id === this.id && !this.s.failed) return
    this.abort?.abort()
    const n = ++this.opened
    if (id === null) {
      this.set({ thread: emptyThread, live: null, loading: false, failed: '', error: '', older: false })
      return
    }
    this.set({ thread: { ...emptyThread, info: { id } as ChatInfo }, live: null, loading: true, failed: '', error: '', older: false })
    try {
      // The helpers with it: its answers' citations are numbered by them
      // (stream/index.ts, numbered), so they are drawn once, as they stay.
      const [c] = await Promise.all([capi.chat(id, { turns: FIRST }), loadStream()])
      if (n === this.opened) this.set({ thread: fromChat(c), loading: false })
    } catch (e) {
      if (n === this.opened) this.set({ loading: false, failed: message(e, 'The chat could not be opened') })
    }
  }

  /** openShared shows a chat someone shared by link (read only). */
  async openShared(token: string) {
    this.shared = token
    const n = ++this.opened
    this.set({ thread: emptyThread, live: null, loading: true, failed: '' })
    try {
      const [c] = await Promise.all([capi.shared(token, { turns: FIRST }), loadStream()])
      if (n === this.opened) this.set({ thread: fromChat(c), loading: false })
    } catch (e) {
      if (n === this.opened) this.set({ loading: false, failed: message(e, 'The chat could not be opened') })
    }
  }

  /** older fetches the turns above the first one shown. */
  async loadOlder() {
    const t = this.s.thread
    if (!t.more || this.s.older || !t.info || t.turns.length === 0) return
    const n = this.opened
    this.set({ older: true })
    try {
      const w = { turns: OLDER, before: t.turns[0].key }
      const c = await (this.shared ? capi.shared(this.shared, w) : capi.chat(t.info.id, w))
      if (n === this.opened) this.set({ thread: withOlder(this.s.thread, c), older: false })
    } catch (e) {
      if (n === this.opened) this.set({ older: false, error: message(e, 'Older messages could not be loaded') })
    }
  }

  /**
   * send sends a question and streams its answer. It resolves with ''
   * once the server has taken the question, or with why it did not (the
   * composer then gives the words back).
   */
  async send(q: Send): Promise<string> {
    const t = this.s.thread
    const turns = t.turns
    let cut = turns.length
    // Fields left undefined are left out of the request (JSON drops them);
    // an empty model, page, open file or list of attachments is the server's default.
    const { text, model, pictures, attachments, page, open } = q
    const body: Record<string, unknown> = { chat: t.info?.id ?? 0, text, key: crypto.randomUUID(), model, pictures, attachments, page, open,
      folder: t.info ? undefined : q.folder }
    let seen = 0
    if (q.edit !== undefined) {
      cut = q.edit
      body.edit = turns[q.edit].key
    } else {
      const after = q.after ?? turns.length - 1
      cut = after + 1
      const run = turns[after]?.meta?.run
      if (run && q.after !== undefined) body.after = run
      else if (run) body.seen = seen = run
    }
    return this.stream('/copilot/send', body, startLive(cut, q.text), seen)
  }

  /** again answers a turn's question again (with another model if named). */
  again(index: number, model?: string): Promise<string> {
    const turn = this.s.thread.turns[index]
    if (!turn || !this.id) return Promise.resolve('')
    const live = startLive(index, '', turn.question)
    live.turn = { ...live.turn, key: turn.key, meta: turn.meta }
    return this.stream(`/copilot/chats/${this.id}/regenerate`, { message: turn.key, ...(model ? { model } : {}) }, live)
  }

  /**
   * cont goes on with an answer that ended before it had finished (at
   * the step limit, its time, stopped, cut off or failed): the server
   * carries the run on from what it stored, under the same turn.
   */
  cont(index: number): Promise<string> {
    const turn = this.s.thread.turns[index]
    const run = turn?.meta?.run
    if (!turn || !run || !this.id) return Promise.resolve('')
    const live: Live = { cut: index, done: false, error: '', turn }
    return this.stream(`/copilot/chats/${this.id}/runs/${run}/continue`, {}, live)
  }

  /** decide confirms or declines a proposed action; the turn goes on. */
  decide(index: number, action: number, yes: boolean): Promise<string> {
    const turn = this.s.thread.turns[index]
    if (!turn || !this.id) return Promise.resolve('')
    const live: Live = { cut: index, done: false, error: '', turn }
    return this.stream(`/copilot/chats/${this.id}/actions/${action}`, { run: yes }, live)
  }

  private async stream(path: string, body: unknown, live: Live, seen = 0): Promise<string> {
    // The hold-back, if the idle fetch has not brought it yet.
    void loadStream()
    const ctl = new AbortController()
    this.abort = ctl
    const n = this.opened
    this.set({ live, error: '', thread: { ...this.s.thread, busy: true } })
    let taken = false
    // moved: the question went after newer answers than this screen
    // showed (asked on another device); the chat is read again at the end.
    let moved = false
    const on = (e: TurnEvent) => {
      if (n !== this.opened) return
      if (e.type === 'run' && e.run?.id) this.mine.add(e.run.id)
      if (e.type === 'run' && seen && e.follows && e.follows !== seen) moved = true
      if (e.type === 'chat' && e.chat) {
        const fresh = !this.s.thread.info?.createdAt
        this.set({ thread: { ...this.s.thread, info: e.chat } })
        if (fresh) this.onChat(e.chat)
        return
      }
      if (e.type === 'source' && e.source) {
        this.set({ thread: { ...this.s.thread, sources: withSource(this.s.thread.sources, e.source) } }, false)
        return
      }
      if (e.type === 'run' || (e.type === 'done' && e.repeat)) taken = true
      if (e.type === 'done' && e.repeat) return
      const next = withEvent(this.s.live ?? live, e)
      // Words under a reveal are only buffered: the reveal's frame draws
      // them when it shows them (frame), so their arrival draws nothing.
      // Marked dirty too, the next frame committed even when the reveal
      // was waiting out GAP and showed nothing new: about one wasted
      // commit a word (copilot-speed.spec.ts, "commits while 400 words
      // stream"). Thoughts, and words with no reveal (its helpers not
      // here yet), are drawn on the next frame as they come.
      if (e.type === 'text' && next.reveal) {
        this.s = { ...this.s, live: next }
        this.queue()
      } else this.set({ live: next }, e.type !== 'text' && e.type !== 'reasoning')
    }
    // dropped: the stream failed after the server took the turn (Safari
    // drops a long stream: the phone locked, the network changed). The
    // server keeps going or has finished, and stores everything, so the
    // saved chat is what is shown, with no error unless it cannot be
    // read either.
    let dropped = ''
    try {
      await streamTurn(path, body, on, ctl.signal)
    } catch (e) {
      if (n !== this.opened) return ''
      const why = message(e, 'The Copilot could not be reached')
      if (!taken) {
        // Never taken: the question is gone from the thread, its words go
        // back to the composer.
        this.set({ live: null, error: why, thread: { ...this.s.thread, busy: false } })
        return why
      }
      dropped = why
      this.set({ live: this.s.live && { ...this.s.live, done: true, reveal: undefined } })
    } finally {
      if (this.abort === ctl) this.abort = null
    }
    if (n === this.opened) await this.finish(live.cut, dropped, moved)
    return ''
  }

  // finish replaces the live turn with the settled one from the server
  // (its ids, versions and runs), keeping the live one on screen until it
  // arrives, so nothing flickers. After a dropped stream (dropped: why)
  // the turn may still be running on the server: the chat is read again
  // every WAIT ms while it is busy, for up to DROPPED_FOR ms, and the
  // drop's reason is shown only if the chat cannot be read at all.
  private async finish(cut: number, dropped = '', moved = false) {
    const id = this.id
    const n = this.opened
    if (!id) {
      this.set({ live: null, error: dropped, thread: { ...this.s.thread, busy: false } })
      return
    }
    try {
      let tail = await capi.chat(id, { turns: 1 })
      for (let waited = 0; dropped && tail.busy && waited < DROPPED_FOR && n === this.opened; waited += WAIT) {
        await new Promise((r) => setTimeout(r, WAIT))
        tail = await capi.chat(id, { turns: 1 })
      }
      if (n !== this.opened) return
      const error = this.s.live?.error ?? ''
      if (moved) {
        // The turns asked elsewhere come in above the new one.
        const c = await capi.chat(id, { turns: Math.max(FIRST, cut + 1) })
        if (n === this.opened) this.set({ thread: fromChat(c), live: null, error })
        return
      }
      this.set({ thread: settle(this.s.thread, cut, tail), live: null, error })
    } catch (e) {
      if (n === this.opened) this.set({ live: this.s.live && { ...this.s.live, done: true, reveal: undefined }, thread: { ...this.s.thread, busy: false }, error: dropped || message(e, 'The chat could not be updated') })
    }
  }

  /**
   * stop ends the answer being written, from this tab or another: the
   * server keeps what was written. The stream then ends by itself; if it
   * does not within a few seconds (the network), it is let go.
   */
  async stop() {
    const id = this.id
    if (!id) {
      this.abort?.abort()
      return
    }
    const ctl = this.abort
    await capi.stop(id).catch(() => {})
    if (!ctl) {
      // Written elsewhere: what was written is fetched again.
      const c = await capi.chat(id, { turns: FIRST }).catch(() => null)
      if (c && id === this.id) this.set({ thread: fromChat(c) })
      return
    }
    setTimeout(() => { if (this.abort === ctl) ctl.abort() }, 3000)
  }

  /**
   * show moves a turn to another version of its question (message) or
   * another answer (run); the server keeps that choice, and the branch
   * below follows it.
   */
  async show(to: { message: number } | { run: number }) {
    const id = this.id
    if (!id) return
    const n = this.opened
    try {
      const c = await capi.branch(id, to, FIRST)
      if (n === this.opened) this.set({ thread: fromChat(c), error: '' })
    } catch (e) {
      if (n === this.opened) this.set({ error: message(e, 'That version could not be shown') })
    }
  }

  /** renamed takes a new title (or pin, folder) from the history. */
  renamed(c: ChatInfo) {
    if (c.id === this.id) this.set({ thread: { ...this.s.thread, info: { ...this.s.thread.info!, ...c } } })
  }

  dismiss() {
    this.set({ error: '' })
  }

  /**
   * watch follows the open chat's turns made on the person's other
   * devices and tabs (the live event copilot_chat, as a turn starts and
   * once it has ended), and after the event stream was down: the chat is
   * read again, unless this screen is writing the turn itself. It
   * returns the end of the watch.
   */
  watch(): () => void {
    const again = () => { void this.refresh() }
    const offChat = onEvent('copilot_chat', (d: { chat?: number; run?: number }) => {
      if (d.chat === this.id && !(d.run && this.mine.has(d.run))) again()
    })
    const offCatch = onCatchUp(again)
    return () => { offChat(); offCatch() }
  }

  // refresh reads the open chat again (as many turns as are shown), when
  // nothing here is being written or opened.
  private async refresh() {
    const id = this.id
    if (!id || this.shared || this.abort || this.s.loading || this.s.live) return
    const n = this.opened
    try {
      const c = await capi.chat(id, { turns: Math.max(FIRST, this.s.thread.turns.length) })
      if (n === this.opened && id === this.id && !this.abort && !this.s.live) this.set({ thread: fromChat(c) })
    } catch {
      // The next event or the next open reads it.
    }
  }

  /** close lets the stream go (the screen is leaving; the server goes on). */
  close() {
    this.opened++
    this.abort?.abort()
  }
}


function message(e: unknown, otherwise: string): string {
  return e instanceof ApiError ? e.message : otherwise
}

/** useChatStore keeps one store for a component's life. */
export function useChatStore(): ChatStore {
  const [store] = useState(() => new ChatStore())
  useEffect(() => {
    const unwatch = store.watch()
    return () => { unwatch(); store.close() }
  }, [store])
  return store
}

/** useStore reads one part of a store's state; it re-renders only when that part changes. */
export function useStore<T>(store: ChatStore, pick: (s: State) => T): T {
  const p = useRef(pick)
  p.current = pick
  return useSyncExternalStore(store.subscribe, () => p.current(store.state))
}

export type { Turn }
