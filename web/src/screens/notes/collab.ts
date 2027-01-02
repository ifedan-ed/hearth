// Live co-editing of a page: a Yjs document kept in step with the other
// tabs through Hearth (internal/notes/collab.go). Local edits are sent as
// Yjs updates (batched, one request in flight at a time); the server
// numbers them and passes each to every tab on Hearth's one event
// stream; a tab that notices a gap in the numbers asks for what it missed.
// Yjs merges updates in any order and ignores repeats, so a late or
// doubled update does no harm.
//
// seq is the highest number up to which this tab has every update: what
// a save says it folded into the state it sends.
//
// A page that is left still sends what was typed on it, and tries again
// until the server has it: nothing typed is lost to a connection that was
// gone at that moment.
import * as Y from 'yjs'
import { ApiError } from '../../api/client'
import { on } from '../../lib/events'
import { holdPage } from '../../lib/stale'
import { fromB64, napi, type DocJSON, type Viewer } from './napi'

type Hooks = {
  // reload: the page changed in a way only a fresh load can show (the
  // file was edited outside, or the state was started again). lost: words
  // on it were in no saved file yet.
  reload: (lost?: boolean) => void
  viewers: (v: Viewer[]) => void
  // changed: a local edit was made, or others' words wait for a save that
  // does not come (the screen schedules a save).
  changed: () => void
}

// RETRY_MS is how long after a try that did not get through the next is.
const RETRY_MS = 2000

// Words on a page are in its file this long after they were typed at the
// latest, however steadily somebody types; an editor that holds words nobody
// saved by OTHERS_AFTER (their tab is gone) saves them itself.
export const SAVED_BY = 10_000
export const OTHERS_AFTER = 12_000

// mayPass: the same request may get through later (no connection, Hearth
// restarting); anything else is the server's refusal.
export const mayPass = (e: unknown) => !(e instanceof ApiError) || e.status >= 500 || e.status === 429

// left is what pages that were left still have to save, by page, one
// after another.
const left = new Map<string, Promise<void>>()

export class NoteSync {
  readonly doc: Y.Doc
  seq: number
  // from: how far each writer had come in the text this tab opened.
  private readonly from: Map<number, number>
  private applied = new Set<number>()
  private pending: Uint8Array[] = []
  private sending = false
  private closed = false
  private retry: ReturnType<typeof setTimeout> | null = null
  private gapTimer: ReturnType<typeof setTimeout> | null = null
  private unsaved: ReturnType<typeof setTimeout> | null = null
  private beat: ReturnType<typeof setInterval> | null = null
  private offs: (() => void)[] = []

  constructor(private readonly id: string, private readonly canEdit: boolean, state: Uint8Array | null, seq: number, private readonly hooks: Hooks) {
    this.doc = new Y.Doc()
    if (state) Y.applyUpdate(this.doc, state, 'remote')
    this.from = Y.decodeStateVector(Y.encodeStateVector(this.doc))
    this.seq = seq
    this.doc.on('update', (u: Uint8Array, origin: unknown) => {
      if (origin === 'remote' || this.closed) return
      if (!this.canEdit) return
      this.pending.push(u)
      void this.flush()
      this.waits()
      this.hooks.changed()
    })
    this.offs.push(on('notes.update', (d: { page: string; seq: number; data: string }) => {
      if (d.page !== this.id) return
      Y.applyUpdate(this.doc, fromB64(d.data), 'remote')
      this.mark(d.seq)
      this.waits()
    }))
    this.offs.push(on('notes.saved', (d: { page: string }) => { if (d.page === this.id) this.waits(false) }))
    this.offs.push(on('notes.reset', (d: { page: string }) => { if (d.page === this.id) this.hooks.reload(!!this.unsaved) }))
    this.offs.push(on('notes.presence', (d: { page: string; viewers: Viewer[]; left?: boolean }) => {
      if (d.page !== this.id) return
      // Left in another tab of this browser, which took this one off too.
      if (d.left) void this.join().then(() => this.catchUp())
      else this.hooks.viewers(d.viewers)
    }))
    // The event stream reconnected: anything sent meanwhile is fetched.
    this.offs.push(on('hello', () => void this.catchUp()))
    void this.join()
    this.beat = setInterval(() => void this.join(), 30000)
    void this.catchUp(true)
    // Opened again while what was typed before is still on its way: it is
    // taken in when it has arrived.
    void left.get(id)?.then(() => this.catchUp())
  }

  private async join() {
    try {
      this.hooks.viewers(await napi.join(this.id))
    } catch {
      /* presence is a nicety */
    }
  }

  // waits: words came, from here or others, that are in no saved file yet,
  // or (false) now are.
  private waits(some = true) {
    if (!some && this.unsaved) clearTimeout(this.unsaved)
    if (!some) this.unsaved = null
    else if (!this.closed && this.canEdit) this.unsaved ??= setTimeout(() => {
      this.unsaved = null
      this.hooks.changed()
    }, OTHERS_AFTER)
  }

  // mark records an update as applied and moves seq over any run of
  // numbers now complete; a hole left open for a second is fetched.
  private mark(n: number) {
    if (n <= this.seq) return
    this.applied.add(n)
    while (this.applied.has(this.seq + 1)) {
      this.applied.delete(this.seq + 1)
      this.seq++
    }
    if (this.applied.size > 0 && !this.gapTimer) {
      this.gapTimer = setTimeout(() => {
        this.gapTimer = null
        if (this.applied.size > 0) void this.catchUp()
      }, 1000)
    }
  }

  // catchUp fetches every update after seq. Those found as the page opens
  // are in no saved file yet, and who typed them may be gone: they are
  // saved from here.
  async catchUp(opening = false) {
    if (this.closed) return
    try {
      const some = await this.takeMissed().catch((e) => this.takeState(e))
      if (opening && some && this.canEdit && !this.closed) this.hooks.changed()
    } catch (e) {
      // The text was started again: reload, unless the page was left
      // meanwhile (its reload is not wanted).
      if (e instanceof ApiError && e.status === 409 && !this.closed) this.hooks.reload()
    }
  }

  // takeState takes in the newer state that holds what this tab missed (e:
  // the answer that says so), under the hands of who types here. A text
  // started again from its file is another one, not to be mixed with this.
  private async takeState(e: unknown) {
    if (!(e instanceof ApiError) || e.code !== 'not_ready' || this.closed) throw e
    const p = await napi.page(this.id)
    const state = p.ystate ? fromB64(p.ystate) : null
    const has = state ? Y.decodeStateVector(Y.encodeStateVectorFromUpdate(state)) : null
    if (!state || [...this.from].some(([who, n]) => (has!.get(who) ?? 0) < n)) throw e
    Y.applyUpdate(this.doc, state, 'remote')
    this.seq = Math.max(this.seq, p.yseq)
    this.applied.clear()
    return this.takeMissed()
  }

  private async takeMissed(doc = this.doc) {
    const r = await napi.updatesAfter(this.id, this.seq)
    for (const u of r.updates) {
      Y.applyUpdate(doc, fromB64(u.data), 'remote')
      this.mark(u.seq)
    }
    if (r.updates.length) this.waits()
    return r.updates.length > 0
  }

  // flush sends what was typed, also once the page was left.
  private async flush() {
    if (this.sending || this.pending.length === 0) return
    this.sending = true
    const batch = Y.mergeUpdates(this.pending.splice(0))
    try {
      const r = await napi.push(this.id, batch)
      this.mark(r.seq)
    } catch (e) {
      if (e instanceof ApiError && e.status === 409) {
        if (!this.closed) this.hooks.reload()
        else this.pending = []
        return
      }
      // Left, and refused (the page was deleted, or is not to be written
      // any more): asking again would change nothing.
      if (this.closed && !mayPass(e)) {
        this.pending = []
        return
      }
      // Kept for the next try (a dropped connection): in two seconds, or
      // with the next edit, never at once. Asking again at once sent
      // thousands of requests a second for as long as the network was gone.
      this.pending.unshift(batch)
      if (this.retry) clearTimeout(this.retry)
      this.retry = setTimeout(() => void this.flush(), RETRY_MS)
      return
    } finally {
      this.sending = false
    }
    if (this.pending.length) void this.flush()
  }

  // state is the whole document as one update, with the seq it covers.
  state(): { state: Uint8Array; seq: number } {
    return { state: Y.encodeStateAsUpdate(this.doc), seq: this.seq }
  }

  // passed waits a moment for what other tabs wrote and answers whether
  // this one has more than seq now.
  async passed(seq: number): Promise<boolean> {
    if (this.seq <= seq) await new Promise((ok) => setTimeout(ok, 1000))
    return this.seq > seq
  }

  // idle: every local edit has reached the server.
  idle(): boolean {
    return !this.sending && this.pending.length === 0
  }

  // isClosed: the page was left.
  get isClosed(): boolean {
    return this.closed
  }

  // saveLater saves a page that was left and whose last save did not get
  // through, once the server answers again: what was typed first, then,
  // with what others wrote meanwhile, the page's text (`text` reads it
  // from the document). Resolves false when the server refused it: the
  // page was saved by somebody else or changed meanwhile, or is gone.
  // Until then the browser asks before the tab is closed.
  saveLater(text: (doc: Y.Doc) => DocJSON): Promise<boolean> {
    const release = holdPage(() => true, true)
    const go = async () => {
      for (;;) {
        await new Promise((ok) => setTimeout(ok, RETRY_MS))
        if (!this.idle()) continue
        try {
          let doc = this.doc
          await this.takeMissed().catch(async (e) => {
            if (!(e instanceof ApiError) || e.code !== 'not_ready') throw e
            // Another tab's save holds what is missing: the page as it is
            // now, with what was typed here among its updates.
            const p = await napi.page(this.id)
            doc = new Y.Doc()
            if (p.ystate) Y.applyUpdate(doc, fromB64(p.ystate))
            this.seq = p.yseq
            await this.takeMissed(doc)
            // (Words of a text that was started again fit nowhere.)
            if (doc.store.pendingStructs) throw e
          })
          await napi.save(this.id, text(doc), Y.encodeStateAsUpdate(doc), this.seq)
          return true
        } catch (e) {
          if (!mayPass(e)) return false
        }
      }
    }
    const before = left.get(this.id) ?? Promise.resolve()
    const saved = before.then(go).finally(release)
    const over = saved.then(() => { if (left.get(this.id) === over) left.delete(this.id) })
    left.set(this.id, over)
    return saved
  }

  close() {
    this.closed = true
    this.offs.forEach((f) => f())
    if (this.beat) clearInterval(this.beat)
    this.waits(false)
    if (this.gapTimer) clearTimeout(this.gapTimer)
    // What is still to be sent goes on (flush).
    void napi.leave(this.id).catch(() => {})
    this.doc.destroy()
  }
}
