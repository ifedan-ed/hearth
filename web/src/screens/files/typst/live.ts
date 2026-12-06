// Co-editing a .typ file (docs/typst-v2.md, step 4; the server is
// internal/typstlive). CodeMirror's own collaboration model: the server
// holds the text and numbers every change; this editor sends its changes
// made against the version it has, fetches what others sent (told by the
// event stream, or when the server says it is behind), and the library
// rebases its own unsent changes over them. Nothing is lost offline:
// unsent changes stay in the editor and go when the network is back; if
// the session ended meanwhile (everyone left and the file was written),
// the editor's text is merged into the file's as text by the server
// (rejoin) and the editor starts again from the merge.
//
// Others' carets and selections are drawn in the text (a coloured bar
// with the person's name, and a tint over the selection), carried from
// the version they were sent at through the changes since.
import { collab, getClientID, getSyncedVersion, receiveUpdates, sendableUpdates } from '@codemirror/collab'
import { ChangeSet, EditorState, StateEffect, StateField, Text, type Extension } from '@codemirror/state'
import { Decoration, EditorView, ViewPlugin, WidgetType, type DecorationSet, type ViewUpdate } from '@codemirror/view'
import { api, ApiError } from '../../../api/client'
import { on } from '../../../lib/events'

type Session = { epoch: string; version: number; text: string; editors: Editor[] }
type Update = { version: number; clientId: string; changes: unknown }
export type Editor = { clientId: string; userId: number; name: string; version: number; sel?: { anchor: number; head: number } }

const base = (file: number) => `/typst/live/${file}`

// Hooks are what the screen learns from the session.
export type LiveHooks = {
  // reset: start the editor again from this session (after a rejoin).
  reset: (s: Session) => void
  // editors: who is in the document (for the bar).
  editors: (e: Editor[]) => void
  // state: saved (the server wrote the file), sending, offline.
  state: (s: 'saved' | 'sending' | 'offline') => void
}

// A colour per person: six classes (ty-live-0 to 5) in the editor's own
// stylesheet (Editor.tsx), never a style attribute (the page's policy
// refuses inline styles).
export const colourOf = (userId: number) => `ty-live-${userId % 6}`

class Caret extends WidgetType {
  constructor(readonly name: string, readonly colour: string) { super() }
  eq(o: Caret) { return o.name === this.name && o.colour === this.colour }
  toDOM() {
    const el = document.createElement('span')
    el.className = `ty-live-caret ${this.colour}`
    el.setAttribute('aria-hidden', 'true')
    const label = document.createElement('span')
    label.className = 'ty-live-name'
    label.textContent = this.name
    el.append(label)
    return el
  }
}

// Others' selections, in this editor's current positions.
const setRemote = StateEffect.define<{ editors: Editor[]; me: string }>()
type Remote = { clientId: string; userId: number; name: string; anchor: number; head: number }

export class Live {
  readonly clientId = crypto.randomUUID()
  private view: EditorView | null = null
  private sending = false
  // The pull under way, and whether news of a newer version came while it
  // ran (see pull).
  private pulling: Promise<void> | null = null
  private pullAgain = false
  private offs: (() => void)[] = []
  private beat: ReturnType<typeof setInterval> | null = null
  private presenceTimer: ReturnType<typeof setTimeout> | null = null
  // The text at the synced version: what a rejoin merges against.
  private confirmed: Text = Text.empty
  // The changes after each recent version, for carrying others' carets
  // from the version they were sent at.
  private history: { version: number; changes: ChangeSet }[] = []
  private editors: Editor[] = []
  epoch = ''

  constructor(private readonly file: number, private readonly hooks: LiveHooks) {}

  // join opens the session (the server starts it from the file).
  async join(): Promise<Session> {
    const s = await api<Session>('POST', base(this.file) + '/join', { clientId: this.clientId })
    this.begin(s)
    this.offs.push(on('typst.live', (d: { file: number; epoch: string; version: number }) => {
      if (d.file === this.file && this.view && d.version > getSyncedVersion(this.view.state)) void this.pull()
    }))
    this.offs.push(on('typst.presence', (d: { file: number; editors: Editor[] }) => { if (d.file === this.file) this.setEditors(d.editors) }))
    this.offs.push(on('typst.saved', (d: { file: number }) => { if (d.file === this.file && !this.view?.state.field(pendingField, false)) this.hooks.state('saved') }))
    // The event stream reconnected, or the network came back: catch up.
    this.offs.push(on('hello', () => void this.pull().then(() => this.push())))
    const online = () => void this.pull().then(() => this.push())
    addEventListener('online', online)
    this.offs.push(() => removeEventListener('online', online))
    this.beat = setInterval(() => void this.presence(true), 30_000)
    return s
  }

  private begin(s: Session) {
    this.epoch = s.epoch
    this.confirmed = Text.of(s.text.split('\n'))
    this.history = []
    this.setEditors(s.editors)
  }

  // extension is what the editor needs, for a session's start.
  extension(s: Session): Extension {
    const live = this
    return [
      collab({ startVersion: s.version, clientID: this.clientId }),
      remoteField,
      pendingField,
      ViewPlugin.fromClass(class {
        constructor(view: EditorView) {
          live.view = view
          // Not during the editor's own setup (no dispatch inside an
          // update): the carets are drawn right after.
          queueMicrotask(() => live.paint())
        }
        update(u: ViewUpdate) {
          live.view = u.view
          if (u.docChanged || u.transactions.length) void live.push()
          if (u.selectionSet || u.docChanged) live.schedulePresence()
        }
        destroy() { if (live.view) live.view = null }
      }),
    ]
  }

  // push sends what the editor has not sent yet, one request at a time.
  async push(): Promise<void> {
    const view = this.view
    if (!view || this.sending) return
    const ups = sendableUpdates(view.state)
    if (!ups.length) return
    this.sending = true
    // "Saving" only when a send takes a while: a quick one changes
    // nothing on screen (typing stays free of re-renders).
    const slow = setTimeout(() => this.hooks.state('sending'), 1000)
    try {
      await api('POST', base(this.file) + '/push', {
        clientId: this.clientId, epoch: this.epoch, version: getSyncedVersion(view.state), changes: ups.map((u) => u.changes.toJSON()),
      })
      await this.pull()
    } catch (e) {
      if (e instanceof ApiError && e.code === 'live_behind') await this.pull()
      else if (e instanceof ApiError && e.code === 'live_epoch') await this.rejoin()
      else {
        // The network or the server is away: the changes stay, and go
        // when it is back ("online", the event stream's hello) or at the
        // next keystroke.
        this.hooks.state('offline')
        this.sending = false
        setTimeout(() => void this.push(), 3000)
        return
      }
    } finally {
      clearTimeout(slow)
      this.sending = false
    }
    if (this.view && sendableUpdates(this.view.state).length) void this.push()
  }

  // pull fetches and applies the changes after the synced version. One
  // request at a time; a call while one runs is never dropped: the
  // running one goes again when it ends (its answer may predate the
  // change that prompted the call) and the caller waits for both. A
  // dropped call lost the last keystrokes of a co-editor until the next
  // change: the "typst.live" news of them came while the editor was
  // still applying its previous pull (WebKit, typing in two windows at
  // once), and nothing asked again.
  pull(): Promise<void> {
    if (this.pulling) {
      this.pullAgain = true
      return this.pulling
    }
    if (!this.view) return Promise.resolve()
    this.pulling = (async () => {
      try {
        do {
          this.pullAgain = false
          await this.pullOnce()
        } while (this.pullAgain && this.view)
      } finally {
        this.pulling = null
      }
    })()
    return this.pulling
  }

  private async pullOnce(): Promise<void> {
    const view = this.view
    if (!view) return
    try {
      const after = getSyncedVersion(view.state)
      const r = await api<{ updates: Update[] }>('GET', `${base(this.file)}/updates?epoch=${encodeURIComponent(this.epoch)}&after=${after}`)
      if (!r.updates.length || !this.view) return
      const ups = r.updates.map((u) => ({ changes: ChangeSet.fromJSON(u.changes), clientID: u.clientId }))
      let v = after
      for (const u of ups) {
        this.confirmed = u.changes.apply(this.confirmed)
        this.history.push({ version: v, changes: u.changes })
        v++
      }
      if (this.history.length > 500) this.history.splice(0, this.history.length - 500)
      this.view.dispatch(receiveUpdates(this.view.state, ups))
      this.paint()
      // A page of the server's limit: there is more.
      if (r.updates.length >= 5000) this.pullAgain = true
    } catch (e) {
      if (e instanceof ApiError && e.code === 'live_epoch') await this.rejoin()
      else this.hooks.state('offline')
    }
  }

  // rejoin: the session ended while this editor was away; its text is
  // merged into the file's by the server and the editor starts again.
  private async rejoin() {
    const view = this.view
    if (!view) return
    const s = await api<Session>('POST', base(this.file) + '/rejoin', {
      clientId: this.clientId, base: this.confirmed.toString(), text: view.state.doc.toString(),
    })
    this.begin(s)
    this.hooks.reset(s)
  }

  schedulePresence() {
    if (this.presenceTimer) return
    this.presenceTimer = setTimeout(() => {
      this.presenceTimer = null
      void this.presence(false)
    }, 150)
  }

  // presence says where the caret is, in the synced version's positions
  // (this editor's unsent changes taken back out).
  private async presence(beat: boolean) {
    const view = this.view
    if (!view) return
    let { anchor, head } = view.state.selection.main
    for (const u of sendableUpdates(view.state).slice().reverse()) {
      const inv = u.changes.invertedDesc
      anchor = inv.mapPos(anchor)
      head = inv.mapPos(head)
    }
    try {
      const r = await api<{ editors: Editor[] }>('POST', base(this.file) + '/presence', {
        clientId: this.clientId, version: getSyncedVersion(view.state), sel: beat ? undefined : { anchor, head },
      })
      this.setEditors(r.editors)
    } catch {
      // A missed caret is shown at the next move.
    }
  }

  private who = ''
  private setEditors(eds: Editor[]) {
    this.editors = eds
    // The screen hears only of people coming and going, not of every
    // caret move (typing must not render the screen).
    const others = eds.filter((e) => e.clientId !== this.clientId)
    const who = others.map((e) => e.clientId + ':' + e.name).sort().join()
    if (who !== this.who) {
      this.who = who
      this.hooks.editors(others)
    }
    this.paint()
  }

  // paint draws the others' carets, carried to this editor's positions.
  private paint() {
    const view = this.view
    if (!view) return
    view.dispatch({ effects: setRemote.of({ editors: this.editors.map((e) => this.carry(e, view.state)), me: this.clientId }) })
  }

  // carry maps an editor's selection from its version to this document.
  private carry(e: Editor, state: EditorState): Editor {
    if (!e.sel) return e
    let { anchor, head } = e.sel
    for (const h of this.history) {
      if (h.version < e.version) continue
      anchor = h.changes.mapPos(anchor, 1)
      head = h.changes.mapPos(head, 1)
    }
    for (const u of sendableUpdates(state)) {
      anchor = u.changes.mapPos(anchor, 1)
      head = u.changes.mapPos(head, 1)
    }
    const len = state.doc.length
    return { ...e, sel: { anchor: Math.min(anchor, len), head: Math.min(head, len) } }
  }

  close() {
    for (const off of this.offs) off()
    if (this.beat) clearInterval(this.beat)
    void this.push().finally(() => api('POST', base(this.file) + '/leave', { clientId: this.clientId }).catch(() => undefined))
  }
}

// pendingField says whether this editor has unsent changes.
const pendingField = StateField.define<boolean>({
  create: () => false,
  update: (_v, tr) => sendableUpdates(tr.state).length > 0,
})

// remoteField holds the others' carets and selections as decorations.
const remoteField = StateField.define<DecorationSet>({
  create: () => Decoration.none,
  update(deco, tr) {
    deco = deco.map(tr.changes)
    for (const e of tr.effects) {
      if (!e.is(setRemote)) continue
      const ranges = []
      for (const ed of e.value.editors) {
        if (ed.clientId === e.value.me || !ed.sel) continue
        const r: Remote = { clientId: ed.clientId, userId: ed.userId, name: ed.name, anchor: ed.sel.anchor, head: ed.sel.head }
        const colour = colourOf(r.userId)
        const from = Math.min(r.anchor, r.head), to = Math.max(r.anchor, r.head)
        if (to > from) ranges.push(Decoration.mark({ class: `ty-live-sel ${colour}` }).range(from, to))
        ranges.push(Decoration.widget({ widget: new Caret(r.name, colour), side: 1 }).range(r.head))
      }
      deco = Decoration.set(ranges, true)
    }
    return deco
  },
  provide: (f) => EditorView.decorations.from(f),
})

// clientOf is the editor's collab client id (tests).
export const clientOf = (s: EditorState) => getClientID(s)
