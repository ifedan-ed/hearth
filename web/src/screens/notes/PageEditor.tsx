// One open page: its title, the editor (Tiptap on ProseMirror, kept in
// step with other editors through Yjs), the toolbar, ink and sketches,
// Dictate, backlinks and who else has the page open.
//
// Speed: the editor redraws only what a keystroke changes (Tiptap's
// default; the toolbar reads its state through useEditorState, so a
// keystroke does not redraw the screen). Saving waits for a pause in
// typing (1.5 s) and runs beside it; co-editing updates go out in
// batches, one request at a time.
import { lazy, Suspense, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent } from 'react'
import { getSchema, type Editor } from '@tiptap/core'
import { EditorContent, useEditor, useEditorState } from '@tiptap/react'
import Collaboration from '@tiptap/extension-collaboration'
import { prosemirrorJSONToYDoc } from '@tiptap/y-tiptap'
import * as Y from 'yjs'
import { ApiError } from '../../api/client'
import { on } from '../../lib/events'
import { openMailto } from '../../lib/mailtoLinks'
import { Link, navigate } from '../../lib/router'
import { useLinkedFile } from '../files/useLinkedFile'
import { DictateButton } from '../../ui/dictate/Dictate'
import { NavToggle } from '../../ui/layout'
import { Icon, type IconName } from '../../ui/icons'
import { Avatar, Button, Dialog, Loading, toast } from '../../ui/ui'
import { NoteSync } from './collab'
import { EditorTarget } from '../../ui/dictate/editor'
import { extensionsFor, type PageCtx } from './extensions'
import { emptyInkFile, newInkWidth } from './ink'
import { TableBar } from './TableBar'
import { inTable } from './tableops'
import { napi, resolvePath, type DocJSON, type Page, type PageRef, type Viewer } from './napi'
import SketchEditor from './SketchLoader'
import { currentBoot } from '../../lib/boot'
import { holdPage } from '../../lib/stale'

// Photos from the person's own Immich, inserted as pictures (when connected).
const ImmichPicker = lazy(() => import('../immich/Picker').then((m) => ({ default: m.ImmichPicker })))

const SAVE_AFTER = 1500

// The schema alone (for turning the loaded document into a Yjs state).
let schemaCache: ReturnType<typeof getSchema> | null = null
const schema = () => (schemaCache ??= getSchema(extensionsFor(null)))

type Props = {
  page: Page
  // me: the person's own id (their own tabs are not shown as others).
  me: number
  reload: () => void
  // onRenamed: the page's title or file moved (the list follows).
  onRenamed: (p: Page) => void
  onMenu: (e: React.MouseEvent) => void
  back?: () => void
  // fullWidth: the page fills the pane (the page's menu, Full width).
  fullWidth: boolean
  // heading: a diary's day, written out; it stands for the title, which is
  // the date and stays it.
  heading?: string
}

// Ready is the page with its co-editing set up (or not, for a reader of a
// page nobody has opened to edit yet).
type Ready = { sync: NoteSync | null }

export function PageEditor({ page, me, reload, onRenamed, onMenu, back, fullWidth, heading }: Props) {
  const [ready, setReady] = useState<Ready | null>(null)
  const [viewers, setViewers] = useState<Viewer[]>([])
  // The presence heartbeat answers every 30 s with who is here; the same
  // people again must not redraw the page (a new list re-rendered the
  // whole editor, its drawings included, in the middle of typing).
  const showViewers = useCallback((next: Viewer[]) => setViewers((cur) => sameViewers(cur, next) ? cur : next), [])
  // The body's save scheduler, called when co-editing sees a local edit.
  const saver = useRef<() => void>(() => {})
  // Start co-editing: the stored state, or (the first editor) one made
  // from the file's document and offered to the server; a tab that lost
  // that race loads the page again.
  useEffect(() => {
    let live = true
    let sync: NoteSync | null = null
    const go = async () => {
      let state: Uint8Array | null = page.ystate ? Uint8Array.from(atob(page.ystate), (c) => c.charCodeAt(0)) : null
      if (!state && page.canEdit) {
        const ydoc = prosemirrorJSONToYDoc(schema(), page.doc, 'default')
        state = Y.encodeStateAsUpdate(ydoc)
        ydoc.destroy()
        try {
          await napi.initY(page.id, state, page.etag)
        } catch (e) {
          if (live) reload()
          if (!(e instanceof ApiError)) toast('The page could not be opened for editing')
          return
        }
      }
      if (!live) return
      if (state) {
        sync = new NoteSync(page.id, page.canEdit, state, page.yseq, { reload, viewers: showViewers, changed: () => saver.current() })
      }
      setReady({ sync })
    }
    void go()
    return () => {
      live = false
      sync?.close()
    }
    // A new load of the page (a reload) starts again.
  }, [page.id, page.etag, page.ystate, page.yseq, page.canEdit, reload])

  // A reader without co-editing state follows saves by loading again.
  useEffect(() => {
    if (!ready || ready.sync) return
    return on('notes.saved', (d: { page: string }) => { if (d.page === page.id) reload() })
  }, [ready, page.id, reload])

  if (!ready) return <div className="note-page"><Loading /></div>
  return <PageBody key={page.id + (ready.sync ? ':y' : ':s')} page={page} me={me} sync={ready.sync} viewers={viewers.filter((v) => v.userId !== me)} saver={saver}
    reload={reload} onRenamed={onRenamed} onMenu={onMenu} back={back} fullWidth={fullWidth} heading={heading} />
}

function PageBody({ page, sync, viewers, saver, reload, onRenamed, onMenu, back, fullWidth, heading }: Props & { sync: NoteSync | null; viewers: Viewer[]; saver: React.RefObject<() => void> }) {
  const ctx = useRef<PageCtx>({ id: page.id, path: page.path, canEdit: page.canEdit, upload: async (f, name) => (await napi.addFile(page.id, f, name)).src })
  ctx.current.path = page.path
  const [title, setTitle] = useState(page.title)
  const [status, setStatusState] = useState<'saved' | 'saving' | 'unsaved'>('saved')
  // Every keystroke marks the page unsaved; setting the state it already
  // has can still make React render the page once more (its editor's
  // drawings and toolbar included) in the middle of typing, which Notes'
  // typing budget caught. So the state is set only when it changes.
  const statusRef = useRef(status)
  const setStatus = useCallback((s: 'saved' | 'saving' | 'unsaved') => {
    if (statusRef.current === s) return
    statusRef.current = s
    setStatusState(s)
  }, [])
  const [linkOpen, setLinkOpen] = useState(false)
  const linked = useLinkedFile()
  const [sketchNew, setSketchNew] = useState(false)
  const [immich, setImmich] = useState(false)
  const bodyRef = useRef<HTMLDivElement>(null)
  const pictureInput = useRef<HTMLInputElement>(null)
  // Where field-sizing is missing (older Safari), the title's height
  // follows its text here instead.
  const titleBox = useRef<HTMLTextAreaElement>(null)
  useLayoutEffect(() => {
    const el = titleBox.current
    if (!el || CSS.supports('field-sizing', 'content')) return
    el.style.height = 'auto'
    el.style.height = `${el.scrollHeight}px`
  }, [title])

  const extensions = useMemo(() => extensionsFor(ctx.current, sync ? [Collaboration.configure({ document: sync.doc, field: 'default' })] : []), [sync])
  const editor = useEditor({
    extensions,
    editable: page.canEdit,
    injectCSS: false,
    // Pasted text is read as Markdown by the server or not at all
    // (extensions.ts, pasteRead): Tiptap's own rules for pasted marks
    // would read "_" and "*" in text the server found to be plain words.
    enablePasteRules: false,
    // Always a document, never a string: Tiptap reads strings as HTML,
    // which the page's Trusted Types policy refuses. With co-editing the
    // Yjs state replaces it.
    content: sync ? { type: 'doc', content: [{ type: 'paragraph' }] } : (page.doc as DocJSON),
    shouldRerenderOnTransaction: false,
    editorProps: {
      attributes: { class: 'note-body', role: 'textbox', 'aria-multiline': 'true', 'aria-label': 'Page text', spellcheck: 'true' },
      // A link to another page opens it; other links open in a new tab.
      handleClick: (_view, _pos, e) => {
        const a = (e.target as HTMLElement).closest('a')
        const href = a?.getAttribute('href') ?? ''
        if (!a) return false
        if (a.classList.contains('note-attachment')) {
          const path = new URL(a.href).searchParams.get('path')
          if (!path) return false
          e.preventDefault()
          void linked.open(path)
          return true
        }
        if (href.startsWith('note:')) {
          e.preventDefault()
          navigate('/notes/p/' + href.slice(5))
          return true
        }
        if (href.startsWith('wiki:')) {
          // A link by name: the server says which page it names now.
          e.preventDefault()
          // Loaded on the first click: following links by name is not
          // part of opening a page.
          void import('./links').then(({ resolvePage, wikiTarget }) => resolvePage(page.id, wikiTarget(href.slice(5)))).then((id) => {
            if (id) navigate('/notes/p/' + id)
            else toast('No page of that name yet')
          }, () => toast('That page could not be opened'))
          return true
        }
        if (/^mailto:/i.test(href) && (e.ctrlKey || e.metaKey || !page.canEdit)) {
          // Hearth's composer, as everywhere (lib/mailtoLinks.ts).
          openMailto(href, e.ctrlKey || e.metaKey)
          return true
        }
        if (/^https?:/.test(href) && (e.ctrlKey || e.metaKey || !page.canEdit)) {
          window.open(href, '_blank', 'noopener')
          return true
        }
        return false
      },
    },
  }, [extensions])

  // Saving: a pause in typing, then the document (and the co-editing
  // state it came from) goes to the server, which writes the file.
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const inFlight = useRef<Promise<void> | null>(null)
  const save = useCallback(async () => {
    if (!editor || editor.isDestroyed || !page.canEdit) return
    setStatus('saving')
    const doc = editor.getJSON() as DocJSON
    const y = sync?.state()
    try {
      await napi.save(page.id, doc, y?.state, y?.seq)
      setStatus('saved')
    } catch (e) {
      if (e instanceof ApiError && e.code === 'changed') {
        toast('The page was changed elsewhere; it has been reloaded')
        reload()
        return
      }
      setStatus('unsaved')
      toast(e instanceof ApiError ? e.message : 'The page could not be saved')
      // No network: saved when it is back, not only with the next edit.
      if (!(e instanceof ApiError)) window.addEventListener('online', () => saver.current(), { once: true })
    }
  }, [editor, page.id, page.canEdit, sync, reload])
  const schedule = useCallback(() => {
    setStatus('unsaved')
    if (timer.current) clearTimeout(timer.current)
    timer.current = setTimeout(() => {
      inFlight.current = (inFlight.current ?? Promise.resolve()).then(save)
    }, SAVE_AFTER)
  }, [save])
  saver.current = schedule
  useEffect(() => {
    if (!editor || sync) return
    // Without co-editing (never for an editor today; kept for safety),
    // local changes still save.
    const f = ({ transaction }: { transaction: { docChanged: boolean } }) => { if (transaction.docChanged) schedule() }
    editor.on('update', f)
    return () => { editor.off('update', f) }
  }, [editor, sync, schedule])
  // Leaving the page saves what is waiting.
  useEffect(() => () => {
    if (timer.current) {
      clearTimeout(timer.current)
      void save()
    }
  }, [save])
  // Until it is saved the page is held (lib/stale.ts): the browser asks
  // before the page goes, and the app's own load for a newer build waits.
  useEffect(() => holdPage(() => !!timer.current || (!!sync && !sync.idle()), true), [sync])

  const rename = async () => {
    const t = title.trim()
    if (!t || t === page.title) { setTitle(page.title); return }
    try {
      const p = await napi.change(page.id, { title: t })
      ctx.current.path = p.path
      onRenamed(p)
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'Could not rename the page')
      setTitle(page.title)
    }
  }
  const titleKey = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.key === 'Enter') {
      e.preventDefault()
      // Focus moves at once (Tiptap's focus waits a frame, and a key typed
      // straight after Enter landed in the title).
      if (!editor) return
      editor.view.focus()
      editor.commands.focus('start')
    }
  }

  const addInk = async () => {
    if (!editor) return
    try {
      // As wide as the text column it goes into (ink.ts, "Coordinates").
      const file = emptyInkFile(newInkWidth(editor.view.dom.clientWidth))
      const src = await ctx.current.upload(new Blob([file], { type: 'image/svg+xml' }), 'ink.ink.svg')
      insertBlock(editor, { type: 'ink', attrs: { src } })
    } catch {
      toast('Could not add a drawing')
    }
  }
  const addPictures = (files: FileList | File[] | null) => {
    if (!editor || !files) return
    for (const f of Array.from(files)) {
      void ctx.current.upload(f, f.name).then((src) => {
        const node = f.type.startsWith('image/') ? { type: 'image', attrs: { src, alt: f.name } } : { type: 'attachment', attrs: { src, name: f.name } }
        insertBlock(editor, node)
      }, () => toast(`${f.name} could not be added`))
    }
  }

  return (
    <article className={`note-page${fullWidth ? ' full-width' : ''}`} aria-label={heading ?? page.title}>
      <div className="note-top">
        <span className="note-navtoggle"><NavToggle /></span>
        {back && <button className="icon-btn note-back" aria-label="Back to the pages" onClick={back}><Icon name="back" /></button>}
        <span className="note-where">{page.notebook.name}{!heading && ` › ${page.section.name}`}</span>
        <span className="grow" />
        <span className={`note-status ${status}`} aria-live="polite" data-status={status}>{page.canEdit ? (status === 'saved' ? 'Saved' : status === 'saving' ? 'Saving…' : 'Editing') : 'Read only'}</span>
        <span className="note-viewers" role="group" aria-label="Also here">
          {viewers.filter((v, i, all) => all.findIndex((x) => x.userId === v.userId) === i).map((v) => <span key={v.tab} title={v.name}><Avatar name={v.name} size={26} /></span>)}
        </span>
        <button className="icon-btn" aria-label="Page actions" onClick={onMenu}><Icon name="more" /></button>
      </div>
      {editor && page.canEdit && (
        <Toolbar editor={editor} onLink={() => setLinkOpen(true)} onPicture={() => pictureInput.current?.click()} onImmich={currentBoot()?.immich ? () => setImmich(true) : undefined} onInk={() => void addInk()} onSketch={() => setSketchNew(true)}
          dictate={<DictateButton target={bodyRef} makeTarget={() => new EditorTarget(editor)} />} />
      )}
      <input ref={pictureInput} type="file" multiple hidden onChange={(e) => { addPictures(e.target.files); e.target.value = '' }} />
      <div className="note-scroll">
        <div className="note-sheet">
          {heading ? <h2 className="note-title">{heading}</h2> : <>
            {/* A title wraps rather than being cut off on a phone (a
                long one): one line of text, grown to fit by
                field-sizing, a line break typed or pasted taken out. */}
            <textarea ref={titleBox} className="note-title" rows={1} value={title} onChange={(e) => setTitle(e.target.value.replace(/[\r\n]+/g, ' '))} onBlur={() => void rename()} onKeyDown={titleKey}
              readOnly={!page.canEdit} aria-label="Page title" placeholder="Page title" maxLength={200} />
            <div className="note-date">{new Date(page.created).toLocaleString(undefined, { weekday: 'long', day: 'numeric', month: 'long', year: 'numeric', hour: '2-digit', minute: '2-digit' })}</div>
          </>}
          <div ref={bodyRef}><EditorContent editor={editor} /></div>
          <Backlinks refs={page.backlinks} />
        </div>
      </div>
      {immich && <Suspense fallback={null}><ImmichPicker action="Insert" onClose={() => setImmich(false)} onPick={(files) => { setImmich(false); addPictures(files) }} /></Suspense>}
      {linked.viewer}
      {linkOpen && editor && <LinkDialog editor={editor} self={page.id} onClose={() => setLinkOpen(false)} />}
      {sketchNew && editor && (
        <SketchEditor create={async (png) => {
          const r = await napi.addFile(page.id, png, 'sketch.excalidraw.png')
          insertBlock(editor, { type: 'sketch', attrs: { src: r.src } })
          return resolvePath(ctx.current.path, r.src)
        }} onClose={() => setSketchNew(false)} />
      )}
    </article>
  )
}

// insertBlock puts a block (a picture, ink, a sketch) after the selection,
// never in place of it: a selected picture stays.
function insertBlock(editor: Editor, node: DocJSON) {
  editor.chain().focus().insertContentAt(editor.state.selection.to, node).run()
}

type Btn = { icon: IconName; label: string; run: () => void; active?: boolean; key?: string }

function Toolbar({ editor, onLink, onPicture, onImmich, onInk, onSketch, dictate }: { editor: Editor; onLink: () => void; onPicture: () => void; onImmich?: () => void; onInk: () => void; onSketch: () => void; dictate: React.ReactNode }) {
  const s = useEditorState({
    editor,
    selector: ({ editor: e }) => ({
      bold: e.isActive('bold'), italic: e.isActive('italic'), underline: e.isActive('underline'), strike: e.isActive('strike'), highlight: e.isActive('highlight'),
      bullet: e.isActive('bulletList'), ordered: e.isActive('orderedList'), task: e.isActive('taskList'), quote: e.isActive('blockquote'), code: e.isActive('codeBlock'),
      level: ([1, 2, 3] as const).find((l) => e.isActive('heading', { level: l })) ?? 0,
      table: inTable(e.state),
    }),
  })
  const c = () => editor.chain().focus()
  const groups: Btn[][] = [
    [
      { icon: 'undo', label: 'Undo', run: () => c().undo().run(), key: 'Ctrl+Z' },
      { icon: 'redo', label: 'Redo', run: () => c().redo().run(), key: 'Ctrl+Shift+Z' },
    ],
    [
      { icon: 'bold', label: 'Bold', run: () => c().toggleBold().run(), active: s.bold, key: 'Ctrl+B' },
      { icon: 'italic', label: 'Italic', run: () => c().toggleItalic().run(), active: s.italic, key: 'Ctrl+I' },
      { icon: 'underline', label: 'Underline', run: () => c().toggleUnderline().run(), active: s.underline, key: 'Ctrl+U' },
      { icon: 'strike', label: 'Strikethrough', run: () => c().toggleStrike().run(), active: s.strike },
      { icon: 'highlight', label: 'Highlight', run: () => c().toggleHighlight().run(), active: s.highlight },
    ],
    [
      { icon: 'list', label: 'Bulleted list', run: () => c().toggleBulletList().run(), active: s.bullet },
      { icon: 'listOrdered', label: 'Numbered list', run: () => c().toggleOrderedList().run(), active: s.ordered },
      { icon: 'checklist', label: 'To-do list', run: () => c().toggleTaskList().run(), active: s.task },
      { icon: 'quote', label: 'Quote', run: () => c().toggleBlockquote().run(), active: s.quote },
      { icon: 'codeBlock', label: 'Code', run: () => c().toggleCodeBlock().run(), active: s.code },
      { icon: 'table', label: 'Table', run: () => c().insertTable({ rows: 3, cols: 3, withHeaderRow: true }).run() },
    ],
    [
      { icon: 'link', label: 'Link to a page', run: onLink },
      { icon: 'picture', label: 'Picture or file', run: onPicture },
      ...(onImmich ? [{ icon: 'photos' as const, label: 'From Immich', run: onImmich }] : []),
      { icon: 'ink', label: 'Ink (draw with a pen)', run: onInk },
      { icon: 'sketch', label: 'Sketch', run: onSketch },
    ],
  ]
  // The bars stick together under the header; the table's shows only
  // while the caret is in a table.
  return (
    <div className="note-bars">
      <div className="note-toolbar" role="toolbar" aria-label="Formatting">
        <select aria-label="Style" value={s.level} onChange={(e) => {
          const l = Number(e.target.value)
          if (l === 0) c().setParagraph().run()
          else c().setHeading({ level: l as 1 | 2 | 3 }).run()
          // The list keeps the focus after a pick; typing goes on in the page.
          requestAnimationFrame(() => editor.commands.focus())
        }}>
          <option value={0}>Normal</option>
          <option value={1}>Heading 1</option>
          <option value={2}>Heading 2</option>
          <option value={3}>Heading 3</option>
        </select>
        {groups.map((g, i) => (
          <span key={i} className="note-tool-group">
            {g.map((b) => (
              <button key={b.label} type="button" className={`icon-btn${b.active ? ' on' : ''}`} aria-label={b.label} aria-pressed={b.active ?? undefined}
                title={b.key ? `${b.label} (${b.key})` : b.label} onMouseDown={(e) => e.preventDefault()} onClick={b.run}>
                <Icon name={b.icon} size={20} />
              </button>
            ))}
          </span>
        ))}
        <span className="note-tool-group">{dictate}</span>
      </div>
      {s.table && <TableBar editor={editor} />}
    </div>
  )
}

// LinkDialog finds a page and links to it: the selection becomes the
// link, or the page's title is written as one. The link is made by the
// page's id; the server writes it into the file by name ([[Page]], the
// shortest name that is unique where it is), so the name is always one
// that resolves.
function LinkDialog({ editor, self, onClose }: { editor: Editor; self: string; onClose: () => void }) {
  const [q, setQ] = useState('')
  const [hits, setHits] = useState<PageRef[]>([])
  useEffect(() => {
    let live = true
    const t = setTimeout(() => {
      const run = q.trim() ? napi.search(q) : napi.recent()
      void run.then((r) => { if (live) setHits(r.filter((x) => x.id !== self)) }, () => {})
    }, 150)
    return () => { live = false; clearTimeout(t) }
  }, [q, self])
  const pick = (r: PageRef) => {
    const href = 'note:' + r.id
    const { empty } = editor.state.selection
    if (empty) editor.chain().focus().insertContent({ type: 'text', text: r.title, marks: [{ type: 'link', attrs: { href } }] }).insertContent({ type: 'text', text: ' ' }).run()
    else editor.chain().focus().setLink({ href }).run()
    onClose()
  }
  return (
    <Dialog open title="Link to a page" onClose={onClose}>
      <input className="input" autoFocus placeholder="Search pages" aria-label="Search pages" value={q} onChange={(e) => setQ(e.target.value)} />
      <ul className="note-link-hits">
        {hits.map((h) => (
          <li key={h.id}><button type="button" onClick={() => pick(h)}><strong>{h.title}</strong><span className="muted">{h.notebook} › {h.section}</span></button></li>
        ))}
        {hits.length === 0 && <li className="muted">No pages found</li>}
      </ul>
      <div className="actions"><Button onClick={onClose}>Cancel</Button></div>
    </Dialog>
  )
}

function Backlinks({ refs }: { refs: PageRef[] }) {
  if (!refs.length) return null
  return (
    <section className="note-backlinks" aria-label="Linked from">
      <h2><Icon name="backlink" size={18} /> Linked from</h2>
      <ul>
        {refs.map((r) => <li key={r.id}><Link href={`/notes/p/${r.id}`}>{r.title}</Link> <span className="muted">{r.notebook} › {r.section}</span></li>)}
      </ul>
    </section>
  )
}

// sameViewers: the same tabs of the same people, in the same order.
function sameViewers(a: Viewer[], b: Viewer[]) {
  return a.length === b.length && a.every((v, i) => v.tab === b[i].tab && v.userId === b[i].userId && v.name === b[i].name)
}
