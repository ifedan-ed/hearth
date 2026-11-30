// The Typst source editor: CodeMirror 6 with Typst highlighting
// (lang.ts), line numbers, undo, search-free and small. It keeps its own
// text: a key press reaches CodeMirror and onText (which tells the
// preview and the save), and nothing in React renders for it. Errors from
// the compiler are underlined at their place, marked in the gutter, and
// listed below with a jump to each.
//
// Loaded only when a person edits a .typ file (TypstFile's lazy import):
// viewing needs none of it.
//
// It lives in a shadow root of its own. CodeMirror writes its styles at
// run time; in a document it does so with a <style> element, which the
// page's policy refuses (style-src 'self', no inline styles), and the
// editor came up unstyled. In a shadow root it uses a constructed
// stylesheet instead, which the policy allows; Hearth's own rules for the
// editor (sheet, below) go in the same way, and the colour tokens reach
// it because custom properties inherit into a shadow tree.
import { defaultKeymap, history, historyKeymap, indentWithTab } from '@codemirror/commands'
import { HighlightStyle, syntaxHighlighting } from '@codemirror/language'
import { EditorState, StateEffect, StateField } from '@codemirror/state'
import { Decoration, EditorView, drawSelection, highlightActiveLine, keymap, lineNumbers, type DecorationSet } from '@codemirror/view'
import { tags as t } from '@lezer/highlight'
import { lazy, Suspense, useEffect, useMemo, useRef, useState } from 'react'
import { Compartment, type Extension } from '@codemirror/state'
import type { HintSources } from './hints'
import { Avatar } from '../../../ui/ui'
import type { Live, Editor as LiveEditor } from './live'
import { typst } from './lang'
import type { Diagnostic } from './protocol'

// Colours from Hearth's tokens: the editor follows light and dark.
const style = HighlightStyle.define([
  { tag: t.heading, fontWeight: '600', color: 'var(--text)' },
  { tag: t.keyword, color: 'var(--ty-keyword)' },
  { tag: [t.string, t.special(t.string)], color: 'var(--ty-string)' },
  { tag: t.number, color: 'var(--ty-number)' },
  { tag: t.comment, color: 'var(--text-muted)', fontStyle: 'italic' },
  { tag: [t.function(t.variableName), t.function(t.name)], color: 'var(--ty-function)' },
  { tag: t.strong, fontWeight: '700' },
  { tag: t.emphasis, fontStyle: 'italic' },
  { tag: t.monospace, color: 'var(--ty-raw)' },
  { tag: [t.link, t.labelName], color: 'var(--primary)' },
  { tag: t.escape, color: 'var(--text-muted)' },
])

// Diagnostics as decorations, replaced as a whole after each compile.
const setDiags = StateEffect.define<Diagnostic[]>()
const diagField = StateField.define<DecorationSet>({
  create: () => Decoration.none,
  update(deco, tr) {
    deco = deco.map(tr.changes)
    for (const e of tr.effects) if (e.is(setDiags)) deco = decorate(tr.state, e.value)
    return deco
  },
  provide: (f) => EditorView.decorations.from(f),
})

// at is a 1-based line and column as an offset in the document, clamped.
function at(state: EditorState, line: number, col: number): number {
  const l = state.doc.line(Math.min(Math.max(1, line), state.doc.lines))
  return Math.min(l.from + Math.max(0, col - 1), l.to)
}

function decorate(state: EditorState, ds: Diagnostic[]): DecorationSet {
  const marks: { from: number; to: number; d: Diagnostic }[] = []
  for (const d of ds) {
    const from = at(state, d.line, d.column)
    let to = at(state, d.endLine, d.endColumn)
    if (to <= from) to = Math.min(from + 1, state.doc.length)
    marks.push({ from, to, d })
  }
  const lines = new Set<number>()
  const ranges = []
  for (const m of marks) {
    const line = state.doc.lineAt(m.from)
    if (!lines.has(line.from)) {
      lines.add(line.from)
      ranges.push(Decoration.line({ class: `ty-line-${m.d.severity}` }).range(line.from))
    }
    ranges.push(Decoration.mark({ class: `ty-mark-${m.d.severity}`, attributes: { title: m.d.message } }).range(m.from, m.to))
  }
  // Sorted by the set itself (line marks and underlines interleave).
  return Decoration.set(ranges, true)
}

// Tools (outline, fonts, adding a file): a chunk of their own.
const Tools = lazy(() => import('./Tools'))

// help holds the completion and hover help once loaded.
const help = new Compartment()

// sheet is Hearth's look for the editor (inside its shadow root).
let sheet: CSSStyleSheet | null = null
function editorSheet(): CSSStyleSheet {
  if (sheet) return sheet
  sheet = new CSSStyleSheet()
  sheet.replaceSync(`
    :host { display: flex; flex: 1; min-width: 0; min-height: 0; }
    .host { display: flex; flex: 1; min-width: 0; min-height: 0; }
    .cm-editor { flex: 1; min-width: 0; height: 100%; background: var(--surface); color: var(--text); }
    .cm-editor.cm-focused { outline: none; }
    .cm-scroller { font: .875rem/1.6 ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; overscroll-behavior: contain; }
    .cm-content { padding: 16px 0 48px; caret-color: var(--text); }
    /* Under .cm-editor: CodeMirror's own light theme names these with two
       classes (its theme's class and the part), so a rule with one lost
       and the gutter stayed light grey in dark mode. */
    .cm-editor .cm-gutters { background: var(--surface); color: var(--muted); border-right: 1px solid var(--border); }
    .cm-editor .cm-activeLine, .cm-editor .cm-activeLineGutter { background: var(--surface-2); }
    .cm-editor .cm-selectionBackground, .cm-editor.cm-focused .cm-selectionBackground { background: var(--accent-soft) !important; }
    .cm-editor .cm-cursor { border-left-color: var(--text); }
    .ty-line-error { background: var(--danger-soft); }
    .ty-line-warning { background: var(--warn-soft); }
    .ty-mark-error { text-decoration: underline wavy var(--danger); text-underline-offset: 3px; }
    .ty-mark-warning { text-decoration: underline wavy var(--warn); text-underline-offset: 3px; }
    /* Others' carets and selections (co-editing, live.ts): a colour per
       person from Hearth's palette. */
    .ty-live-0 { --c: var(--accent); } .ty-live-1 { --c: var(--ok); } .ty-live-2 { --c: var(--warn); }
    .ty-live-3 { --c: var(--danger); } .ty-live-4 { --c: #8e44ad; } .ty-live-5 { --c: #00838f; }
    .ty-live-sel { background: color-mix(in srgb, var(--c) 22%, transparent); }
    .ty-live-caret { position: relative; border-left: 2px solid var(--c); margin-left: -1px; margin-right: -1px; }
    .ty-live-name { position: absolute; left: -2px; bottom: 100%; padding: 0 4px; border-radius: 3px 3px 3px 0; background: var(--c); color: #fff;
      font: 600 11px/16px system-ui, sans-serif; white-space: nowrap; pointer-events: none; user-select: none; }
    /* Hover help and completion (hints.ts), on Hearth's surfaces. */
    .cm-tooltip { background: var(--surface-raised, var(--surface)); color: var(--text); border: 1px solid var(--border-dark); border-radius: 8px; box-shadow: var(--shadow-16); }
    .ty-hint { max-width: 420px; padding: 8px 10px; font: .85rem/1.45 system-ui, sans-serif; }
    .ty-hint p { margin: 4px 0 0; }
    .ty-hint-kind { margin-left: 8px; color: var(--muted); font-size: .75rem; }
    .ty-hint-params { color: var(--muted); font-family: ui-monospace, monospace; font-size: .78rem; }
    .cm-tooltip-autocomplete ul li[aria-selected] { background: var(--accent-soft); color: var(--text); }
    .cm-completionInfo { padding: 8px 10px; max-width: 360px; font: .85rem/1.45 system-ui, sans-serif; }
    /* Touch screens: 16 px text, so iOS never zooms in when the editor
       takes focus (docs/design.md, "Phone"). */
    @media (pointer: coarse) { .cm-scroller { font-size: 16px; } }
  `)
  return sheet
}

// loadCite loads the citation dialog (Cite.tsx) for the screen, from this
// chunk, which the editing screen has already loaded.
export const loadCite = () => import('./Cite')

export type EditorHandle = {
  goto: (line: number, col: number) => void
  // insert puts text at the caret (replacing a selection) and keeps the
  // focus; append adds it at the end of the document.
  insert: (text: string) => void
  append: (text: string) => void
  text: () => string
  // reveal selects the first place the text (or its start) is written
  // and scrolls to it (a click in the pages, textmap.ts).
  reveal: (text: string) => void
}

export default function Editor({ initial, onText, diagnostics, autoFocus, handle, extension, sources, onCaret }: {
  initial: string; onText: (text: string) => void; diagnostics: Diagnostic[]; autoFocus: boolean; handle: React.RefObject<EditorHandle | null>
  // extension: more of the editor's setup (co-editing, live.ts).
  extension?: Extension
  // sources: what completion offers beyond typst's library (hints.ts).
  sources?: HintSources
  // onCaret: the line the caret is on, when it settles (to show it in
  // the pages).
  onCaret?: (line: string) => void
}) {
  const host = useRef<HTMLDivElement>(null)
  const view = useRef<EditorView | null>(null)
  const report = useRef(onText)
  report.current = onText
  const caret = useRef(onCaret)
  caret.current = onCaret

  useEffect(() => {
    let caretTimer: ReturnType<typeof setTimeout> | undefined
    const shadow = host.current!.shadowRoot ?? host.current!.attachShadow({ mode: 'open' })
    shadow.adoptedStyleSheets = [editorSheet()]
    const inner = document.createElement('div')
    inner.className = 'host'
    shadow.replaceChildren(inner)
    const v = new EditorView({
      parent: inner,
      root: shadow,
      state: EditorState.create({
        doc: initial,
        extensions: [
          lineNumbers(), history(), drawSelection(), highlightActiveLine(), EditorView.lineWrapping,
          keymap.of([...defaultKeymap, ...historyKeymap, indentWithTab]),
          typst, syntaxHighlighting(style), diagField,
          EditorState.tabSize.of(2),
          EditorView.contentAttributes.of({ 'aria-label': 'Typst source', spellcheck: 'true', autocapitalize: 'off' }),
          EditorView.updateListener.of((u) => {
            if (u.docChanged) report.current(u.state.doc.toString())
            if (u.selectionSet && caret.current) {
              clearTimeout(caretTimer)
              caretTimer = setTimeout(() => caret.current?.(u.state.doc.lineAt(u.state.selection.main.head).text), 250)
            }
          }),
          extension ?? [],
          help.of([]),
        ],
      }),
    })
    view.current = v
    if (autoFocus) v.focus()
    // Completion and hover help: a chunk of their own, added once the
    // editor is on screen (hints.ts).
    if (sources) void import('./hints').then((m) => { if (view.current === v) v.dispatch({ effects: help.reconfigure(m.hints(sources)) }) })
    handle.current = {
      goto: (line, col) => {
        const pos = at(v.state, line, col)
        v.dispatch({ selection: { anchor: pos }, effects: EditorView.scrollIntoView(pos, { y: 'center' }) })
        v.focus()
      },
      insert: (text) => {
        v.dispatch(v.state.replaceSelection(text))
        v.focus()
      },
      append: (text) => {
        const end = v.state.doc.length
        v.dispatch({ changes: { from: end, insert: text } })
      },
      text: () => v.state.doc.toString(),
      reveal: (text) => {
        const doc = v.state.doc.toString()
        // The run may be set differently from its source (smart quotes,
        // a hyphen at a line's end): the longest start of it found wins.
        const words = text.split(' ')
        for (let n = words.length; n > 0; n--) {
          const at = doc.indexOf(words.slice(0, n).join(' '))
          if (at >= 0 && (n > 1 || words[0].length > 3)) {
            const end = at + words.slice(0, n).join(' ').length
            v.dispatch({ selection: { anchor: at, head: end }, effects: EditorView.scrollIntoView(at, { y: 'center' }) })
            v.focus()
            return
          }
        }
      },
    }
    return () => {
      v.destroy()
      view.current = null
      handle.current = null
    }
    // The editor is made once per file: initial is its first text only.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  useEffect(() => {
    view.current?.dispatch({ effects: setDiags.of(diagnostics) })
  }, [diagnostics])

  return <div ref={host} className="ty-editor" />
}

// LivePane is the editor of a co-edited document (live.ts): it opens the
// live session, starts CodeMirror from the session's text with the
// co-editing extension, shows who else is there and whether the server
// has the text, and starts again from a merge when the session was
// renewed while this tab was away. Typing goes to the server, which
// writes the file; there is no Save.
export function LivePane({ file, folder, onText, diagnostics, autoFocus, handle, onCaret }: {
  file: number; folder: string; onText: (text: string) => void; diagnostics: Diagnostic[]; autoFocus: boolean; handle: React.RefObject<EditorHandle | null>
  onCaret?: (line: string) => void
}) {
  // What completion offers beyond the library: the kept bibliographies'
  // keys (asked once a minute at most) and the folder's files.
  const sources = useMemo<HintSources>(() => {
    let keys: { at: number; list: Promise<string[]> } | null = null
    return {
      keys: () => {
        if (!keys || Date.now() - keys.at > 60_000) {
          keys = { at: Date.now(), list: import('./Cite').then((m) => m.bibApi.refresh(file)).then((bs) => bs.flatMap((b) => Object.values(b.keys))) }
        }
        return keys.list
      },
      files: async (dir) => {
        const { filesApi } = await import('../fapi')
        const r = await filesApi.list(folder.replace(/\/$/, '') + (dir ? '/' + dir : ''))
        return (r.children ?? []).map((c) => ({ name: c.name, dir: c.isDir }))
      },
    }
  }, [file, folder])
  const [session, setSession] = useState<{ live: Live; epoch: string; version: number; text: string } | null>(null)
  const [others, setOthers] = useState<LiveEditor[]>([])
  const [state, setState] = useState<'saved' | 'sending' | 'offline'>('saved')
  const [error, setError] = useState('')
  const report = useRef(onText)
  report.current = onText
  useEffect(() => {
    let gone = false
    let l: Live | null = null
    // The co-editing code is a chunk of its own, fetched with the editor.
    void import('./live').then((m) => {
      if (gone) return
      const live: Live = new m.Live(file, {
        reset: (s) => {
          if (gone) return
          setSession({ live, epoch: s.epoch, version: s.version, text: s.text })
          report.current(s.text)
        },
        editors: (e) => { if (!gone) setOthers(e) },
        // Only a change of state renders (React keeps an equal value).
        state: (st) => { if (!gone) setState(st) },
      })
      l = live
      live.join().then((s) => {
        if (gone) return
        setSession({ live, epoch: s.epoch, version: s.version, text: s.text })
        report.current(s.text)
      }, (e: unknown) => { if (!gone) setError(e instanceof Error ? e.message : 'The document could not be opened for editing') })
    })
    return () => {
      gone = true
      l?.close()
    }
  }, [file])
  if (error) return <p className="error-text" role="alert">{error}</p>
  if (!session) return null
  const people = [...new Map(others.map((o) => [o.userId, o])).values()]
  return (
    <div className="ty-live">
      <div className="ty-live-bar">
        <span className="ty-live-state" role="status">{state === 'saved' ? 'Saved' : state === 'sending' ? 'Saving' : 'Offline'}</span>
        <Suspense fallback={null}><Tools handle={handle} folder={folder} /></Suspense>
        <span className="ty-live-people" aria-label="Editing now">
          {people.map((p) => <span key={p.userId} className={`ty-live-person ty-live-${p.userId % 6}`} title={p.name}><Avatar name={p.name} size={24} /></span>)}
        </span>
      </div>
      <Editor key={session.epoch + ':' + session.version} initial={session.text} onText={onText} diagnostics={diagnostics} autoFocus={autoFocus} handle={handle} sources={sources} onCaret={onCaret}
        extension={session.live.extension({ epoch: session.epoch, version: session.version, text: session.text, editors: [] })} />
    </div>
  )
}
