// Live co-editing of a page: a Yjs document kept in step with the other
// tabs through Hearth (internal/notes/collab.go). Local edits are sent as
// Yjs updates (batched, one request in flight at a time); the server
// numbers them and passes each to the other tabs on Hearth's one event
// stream; a tab that notices a gap in the numbers asks for what it missed.
// Yjs merges updates in any order and ignores repeats, so a late or
// doubled update does no harm.
//
// seq is the highest number up to which this tab has every update: what
// a save says it folded into the state it sends.
import * as Y from 'yjs'
import { ApiError } from '../../api/client'
import { on } from '../../lib/events'
import { fromB64, napi, type Viewer } from './napi'

type Hooks = {
  // reload: the page changed in a way only a fresh load can show (the
  // file was edited outside, or the state was started again).
  reload: () => void
  viewers: (v: Viewer[]) => void
  // changed: a local edit was made (the screen schedules a save).
  changed: () => void
}

export class NoteSync {
  readonly doc: Y.Doc
  seq: number
  private applied = new Set<number>()
  private pending: Uint8Array[] = []
  private sending = false
  private closed = false
  private retry: ReturnType<typeof setTimeout> | null = null
  private gapTimer: ReturnType<typeof setTimeout> | null = null
  private beat: ReturnType<typeof setInterval> | null = null
  private offs: (() => void)[] = []

  constructor(private readonly id: string, private readonly canEdit: boolean, state: Uint8Array | null, seq: number, private readonly hooks: Hooks) {
    this.doc = new Y.Doc()
    if (state) Y.applyUpdate(this.doc, state, 'remote')
    this.seq = seq
    this.doc.on('update', (u: Uint8Array, origin: unknown) => {
      if (origin === 'remote' || this.closed) return
      if (!this.canEdit) return
      this.pending.push(u)
      void this.flush()
      this.hooks.changed()
    })
    this.offs.push(on('notes.update', (d: { page: string; seq: number; data: string }) => {
      if (d.page !== this.id) return
      Y.applyUpdate(this.doc, fromB64(d.data), 'remote')
      this.mark(d.seq)
    }))
    this.offs.push(on('notes.reset', (d: { page: string }) => { if (d.page === this.id) this.hooks.reload() }))
    this.offs.push(on('notes.presence', (d: { page: string; viewers: Viewer[] }) => { if (d.page === this.id) this.hooks.viewers(d.viewers) }))
    // The event stream reconnected: anything sent meanwhile is fetched.
    this.offs.push(on('hello', () => void this.catchUp()))
    void this.join()
    this.beat = setInterval(() => void this.join(), 30000)
    void this.catchUp()
  }

  private async join() {
    try {
      this.hooks.viewers(await napi.join(this.id))
    } catch {
      /* presence is a nicety */
    }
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

  // catchUp fetches every update after seq.
  async catchUp() {
    if (this.closed) return
    try {
      const r = await napi.updatesAfter(this.id, this.seq)
      for (const u of r.updates) {
        Y.applyUpdate(this.doc, fromB64(u.data), 'remote')
        this.mark(u.seq)
      }
    } catch (e) {
      // Folded into a newer state than ours, or started again: reload,
      // unless the page was left meanwhile (its reload is not wanted).
      if (e instanceof ApiError && e.status === 409 && !this.closed) this.hooks.reload()
    }
  }

  private async flush() {
    if (this.sending || this.closed || this.pending.length === 0) return
    this.sending = true
    const batch = Y.mergeUpdates(this.pending.splice(0))
    try {
      const r = await napi.push(this.id, batch)
      this.mark(r.seq)
    } catch (e) {
      if (e instanceof ApiError && e.status === 409) {
        if (!this.closed) this.hooks.reload()
        return
      }
      // Kept for the next try (a dropped connection): in two seconds, or
      // with the next edit, never at once. Asking again at once sent
      // thousands of requests a second for as long as the network was gone.
      this.pending.unshift(batch)
      if (this.retry) clearTimeout(this.retry)
      this.retry = setTimeout(() => void this.flush(), 2000)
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

  // idle: every local edit has reached the server.
  idle(): boolean {
    return !this.sending && this.pending.length === 0
  }

  close() {
    this.closed = true
    this.offs.forEach((f) => f())
    if (this.beat) clearInterval(this.beat)
    if (this.gapTimer) clearTimeout(this.gapTimer)
    if (this.retry) clearTimeout(this.retry)
    void napi.leave(this.id).catch(() => {})
    this.doc.destroy()
  }
}
