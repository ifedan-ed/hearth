// The PDF workspace (/pdf/<file id>): the document drawn by pdf.js, and
// every tool around it. Comments, highlights, drawings, text boxes,
// pictures and form values are made in the browser by pdf.js's editors and
// saved as the file's next version (Save); everything else (pages, text
// and picture edits, form fields, redaction, OCR, compression, export,
// comparison) runs on the server (internal/pdfops), which answers with
// the new version, and the document is drawn again where one was.
import { offered } from '../../lib/boot'
import { inApp } from '../../lib/inApp'
import { lazy, Suspense, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type MouseEvent as ReactMouseEvent, type ReactNode } from 'react'
import { arrival, goBack, Link, navigate } from '../../lib/router'
import { useBackLabel } from '../../shell/back'
import { keptPage } from './keptPage'
import { on, onCatchUp } from '../../lib/events'
import { lazyScreen, type ScreenProps } from '../../shell/modules'
import { Icon, type IconName } from '../../ui/icons'
import { NoAccess } from '../../shell/noaccess'
import { ask, Button, Dialog, ErrorText, Field, IconButton, Loading, toast } from '../../ui/ui'
import { PhoneNote } from '../../ui/rarer'
import { download, filesApi, urls } from '../files/fapi'
import { parent, routeOf } from '../files/paths'
import { SendFile } from '../files/SendFile'
import { ApiError } from '../../api/client'
import type { Needs } from './needs'
import { pdfApi, type Agreed, type PDFDoc, type PDFInfo, type PDFOp, type PDFUndo } from './api'
import { appended, beyondLatin } from './appended'
import { Overlay, type Shape } from './Overlay'
import { MAX_SCALE, MIN_SCALE } from './scale'
import { editorButtons, EditorType, lockForm, makeSurface, openPdf, pageAt, visibleCentre, type Box, type Doc, type Surface } from './viewer'
import { useStamp } from './StampTool'
import type { Engine } from './textedit/engine'
import type { BlockSave } from './textedit/TextLayer'
import type { TextBlock } from './textedit/model'
import { reveal, useEditMode, type EditMode } from './EditMode'
import { PhoneTools, type PhoneItem } from './PhoneTools'
import { RowMenu } from '../../ui/rowmenu'
import { holdFields, mark, review, ruleSet, watch, type RuleSet } from './fill'
import { onFormField } from './widgets'
import { useMedia, usePhone } from '../../lib/media'
import './pdf.css'
import { holdPage } from '../../lib/stale'
import { useTitle } from '../../lib/title'
import { requestHref } from '../signing/request'
import { useLeaveGuard } from '../../ui/leave'
import type { PdfOutlineEntry } from '../../ui/outline/pdf'

const PagesPanel = lazyScreen(() => import('./PagesPanel'))
const RedactPanel = lazyScreen(() => import('./RedactPanel'))
const FormsPanel = lazyScreen(() => import('./FormsPanel'))
const EditPanel = lazyScreen(() => import('./EditPanel'))
const ToolsPanel = lazyScreen(() => import('./ToolsPanel'))
const DocumentPanel = lazyScreen(() => import('./DocumentPanel'))
const ContentsPanel = lazyScreen(() => import('./ContentsPanel'))
const Locked = lazy(() => import('./Locked'))
const Print = lazy(() => import('./print/Print').then((m) => ({ default: m.Print })))
// Fill & Sign: loaded only when the PDF asks for something.
const FillSign = lazy(() => import('./FillSign'))
// The in-place text editor and its engine load when text editing starts.
const TextLayer = lazy(() => import('./textedit/TextLayer').then((m) => ({ default: m.TextLayer })))
const loadEngine = () => import('./textedit/engine').then((m) => m.makeEngine())

// An undoable change: how to go back (the server's undo of that version),
// how to do it again (the same changes, with what the person agreed to
// the first time; or, for a Save, the bytes pdf.js added), and the version
// it made, which must still be the file's for the undo to apply. Every
// server edit is one (text edited in place, pictures, pages, fields,
// marks), and so is a Save of what pdf.js's editors and the form hold.
type Step = { undo: PDFUndo; redo: PDFOp[] | Appended; agreed: Agreed; after: string }
// Appended is a Save's redo: the bytes added after the file's first at,
// and whether the server draws letters in them (beyondLatin).
type Appended = { tail: Uint8Array; at: number; letters: boolean }

// typedLetters says whether what doc holds unsaved has such letters.
const typedLetters = (doc: Doc) =>
  beyondLatin((doc.annotationStorage.serializable as unknown as { map?: Map<string, unknown> }).map?.values())

// sayMissing names the letters a save could not draw.
const sayMissing = (d: PDFDoc) => {
  if (d.missingLetters) toast(`No font here has these letters, so they show as "?": ${[...d.missingLetters].join(' ')}`, { label: 'OK', run: () => {} })
}

// Mode is what a click or drag on a page does. edit is the one Edit mode:
// a click on text edits it in place, on a picture selects it, on an
// empty spot adds text there (EditMode.tsx).
export type Mode =
  | 'select' | 'highlight' | 'ink' | 'freetext' // pdf.js's editors
  | 'comment' | 'stamp' | 'edit' | 'field' | 'redact' | 'crop' | 'marks' | 'fill' // the server's tools

// A scanned page can take a tick even if field detection is unavailable.
const noFields: Needs = { counts: { fill: 0, sign: 0 }, pages: 0, version: 0, fields: [], signatures: [], suggestions: [] }

const editorOf: Partial<Record<Mode, number>> = {
  highlight: EditorType.HIGHLIGHT, ink: EditorType.INK, freetext: EditorType.FREETEXT,
}

// The modes that draw a box rather than take a click.
const boxModes: Mode[] = ['redact', 'field', 'crop']

export type Panel = 'contents' | 'pages' | 'search' | 'edit' | 'forms' | 'redact' | 'document' | 'tools'

// What a panel is given.
export type PanelProps = {
  info: PDFInfo
  doc: Doc
  surface: Surface
  page: number
  mode: Mode
  setMode: (m: Mode) => void
  // apply runs a server change and draws the new version. fn is given
  // what the person agreed to when the server asked first (Question).
  apply: (fn: (etag: string, agreed: Agreed) => Promise<PDFDoc>) => Promise<boolean>
  // edit sends changes (pdfops PDFOp) as one step the toolbar's Undo
  // takes back: the marks, crops and document changes of the panels.
  edit: (ops: PDFOp[], signal?: AbortSignal) => Promise<boolean>
  reload: () => void
  // saved writes what the screen holds and has not saved before a tool
  // makes new files of the PDF, so they have it too; it answers the
  // version the file is at, or '' when it could not be saved.
  saved: () => Promise<string>
  openNext: (to: string) => void
  setShapes: (s: Shape[]) => void
  // drawn is the last box drawn in a box mode, for the panel that asked.
  drawn: { page: number; box: Box } | null
  onClose: () => void
  // The Edit mode's selection and actions (the Edit panel's).
  editMode: EditMode
  // phone: the panel is the sheet at the foot (no popovers on the page).
  phone: boolean
  // find: the panel was opened to make a form (Files, New, PDF form):
  // Prepare form looks for fields at once.
  find: boolean
  // Recognise text, run in the background: whether it waits or runs,
  // what the last one read (its notification), and how to queue one.
  ocr: { recognising: boolean; note: string; run: (force: boolean) => Promise<void> }
}

const tools: { id: Mode; icon: IconName; label: string }[] = [
  { id: 'select', icon: 'pointer', label: 'Select and fill in' },
  { id: 'highlight', icon: 'highlight', label: 'Highlight' },
  { id: 'ink', icon: 'ink', label: 'Draw' },
  { id: 'freetext', icon: 'freeText', label: 'Text box' },
  { id: 'stamp', icon: 'stamp', label: 'Stamp' },
  { id: 'comment', icon: 'comment', label: 'Comment' },
  { id: 'marks', icon: 'check', label: 'Tick or cross' },
]

// The kind of change each mode makes, by which the PDF's own security
// settings allow or refuse it (off and Refused, below); select makes none.
const modeKind: Partial<Record<Mode, Kind>> = {
  highlight: 'annotate', ink: 'annotate', freetext: 'annotate', comment: 'annotate', stamp: 'annotate',
  edit: 'edit', field: 'form', redact: 'content', marks: 'place', fill: 'fill',
}
// And each panel that is for changing the file (the others also read).
const panelKind: Partial<Record<Panel, Kind>> = { edit: 'edit', forms: 'form', redact: 'content' }

// moved tells the screen (Screen.tsx) that this workspace goes on at
// another address: Save as a copy.
export default function Workspace({ path, moved }: ScreenProps & { moved: (to: string) => void }) {
  const [info, setInfo] = useState<PDFInfo | null>(null)
  // The PDF on screen: the address's, or the copy it went on in.
  const id = info?.id ?? Number(path.split('/')[2])
  // file is the one changes are written to now, for what runs across
  // renders: a Save as a copy turns to the copy with its first write.
  const file = useRef(id)
  // copying: a Save as a copy under way, with the copy once it is made.
  const copying = useRef<{ made?: PDFDoc } | null>(null)
  const [error, setError] = useState<unknown>(null)
  const box = useRef<HTMLDivElement>(null)
  const [surface, setSurface] = useState<Surface | null>(null)
  const [doc, setDoc] = useState<Doc | null>(null)
  // The PDF's outline (its contents), read with each version drawn: a PDF
  // that has one gets Contents in the toolbar.
  const [outline, setOutline] = useState<PdfOutlineEntry[]>([])
  useEffect(() => {
    let live = true
    // (Fetched with the outline's code, not with this screen's: a module
    // this screen imports is named in the first page's preload map.)
    // Not read from a document replaced while the code came (two saves
    // in a row: the first one's document is closed by then).
    if (doc) void import('../../ui/outline/pdf').then((m) => (live ? m.readOutline(doc) : [])).then((o) => { if (live) setOutline(o) }, () => {})
    else setOutline([])
    return () => { live = false }
  }, [doc])
  // The page Back returns to after a link inside the PDF (0: none).
  const [backTo, setBackTo] = useState(0)
  useEffect(() => surface?.jumps.on(() => setBackTo(surface.jumps.last())), [surface])
  const [page, setPage] = useState(1)
  const [pages, setPages] = useState(0)
  const [zoom, setZoom] = useState(1)
  const [tick, setTick] = useState(0)
  const [mode, setModeState] = useState<Mode>('select')
  const trash = useRef<HTMLSpanElement>(null)
  const drawing = editorOf[mode] !== undefined
  useLayoutEffect(() => {
    const icon = trash.current?.querySelector('svg')
    const root = box.current?.querySelector<HTMLElement>('.pdfViewer')
    if (drawing && root && icon) return editorButtons(root, icon)
  }, [drawing])
  // ?prepare=1 (Files, New, PDF form) opens Prepare form at once, and
  // ?tool=images (Files, Make pictures on a PDF) that tool in More tools.
  const asked = new URLSearchParams(location.search)
  const prepareAsked = useRef(asked.get('prepare') === '1')
  const [panel, setPanel] = useState<Panel | null>(prepareAsked.current ? 'forms' : asked.has('tool') ? 'tools' : null)
  // dirty: pdf.js's editors or the form hold changes not yet saved; also
  // as a ref, for the handlers that outlive a render (apply, the keys).
  const [dirty, setDirtyState] = useState(false)
  const dirtyNow = useRef(false)
  const setDirty = (d: boolean) => { dirtyNow.current = d; setDirtyState(d) }
  const [saving, setSaving] = useState(false)
  const [busy, setBusy] = useState(false)
  const [shapes, setShapes] = useState<Shape[]>([])
  const [drawn, setDrawn] = useState<{ page: number; box: Box } | null>(null)
  const [drag, setDragState] = useState<{ page: number; x: number; y: number; box: Box } | null>(null)
  // The box being dragged, also as a ref: a quick tap's pointerup can come
  // before React has drawn its pointerdown (iPhone Safari), and the
  // handlers would still see no drag.
  const dragNow = useRef<typeof drag>(null)
  const setDrag = (d: typeof drag) => { dragNow.current = d; setDragState(d) }
  const [comment, setComment] = useState<{ page: number; point: [number, number] } | null>(null)
  const [engine, setEngine] = useState<Engine | null>(null)
  // Its worker holds the file's bytes: ended with the screen, also when it
  // starts only after that.
  const engineNow = useRef<Engine | null>(null)
  const gone = useRef(false)
  useEffect(() => {
    gone.current = false
    return () => { gone.current = true; engineNow.current?.close(); engineNow.current = null }
  }, [])
  // A block is open in the text layer (on a touch screen its bar is on
  // the keyboard), and whether it has changes to save.
  const [textOpen, setTextOpen] = useState(false)
  const [textChanged, setTextChanged] = useState(false)
  // A text box only reaches pdf.js's undo stack on blur. Back can
  // happen while it still has focus. Compare just this box with what
  // it held on focus, including line breaks, without measuring layout.
  const textBox = useRef<{ el: HTMLElement; initial: string } | null>(null)
  const [typing, setTyping] = useState(false)
  const contents = (el: HTMLElement) => el.textContent?.trim() ? el.innerHTML : ''
  const textOpenNow = useRef(false)
  // Changes to undo and redo, newest last; as refs too, so that a step
  // added a moment ago (a Save made first) is seen at once.
  const [undos, setUndoState] = useState<Step[]>([])
  const [redos, setRedoState] = useState<Step[]>([])
  const undosNow = useRef<Step[]>([])
  const redosNow = useRef<Step[]>([])
  const setUndos = (f: (u: Step[]) => Step[]) => { undosNow.current = f(undosNow.current); setUndoState(undosNow.current) }
  const setRedos = (f: (r: Step[]) => Step[]) => { redosNow.current = f(redosNow.current); setRedoState(redosNow.current) }
  // What pdf.js's own editors can undo and redo (marks drawn, not yet
  // saved): the newest things done, so Undo takes them back first.
  const marksNow = useRef({ undo: false, redo: false })
  const [marks, setMarks] = useState({ undo: false, redo: false })
  // What is not saved, as pdf.js tells it: values and finished marks in
  // its storage (stored), and steps of its editors it can undo (a mark
  // under way is stored only when finished). Undone to nothing, nothing
  // is left to save. (Not whether its layer holds editors: in a drawing
  // mode the file's own marks of that kind are editors too, and a file
  // just saved showed Save on.)
  const unsaved = useRef({ stored: false })
  const recount = () => setDirty(unsaved.current.stored || marksNow.current.undo)
  // forgetMarks: nothing unsaved and nothing of pdf.js's to undo (a new
  // version is on screen, or what was drawn was just saved).
  const forgetMarks = () => {
    unsaved.current = { stored: false }
    marksNow.current = { undo: false, redo: false }
    setMarks(marksNow.current)
    setDirty(false)
  }
  const [question, setQuestion] = useState<Question | null>(null)
  const [needs, setNeeds] = useState<Needs | null>(null)
  const [fillShapes, setFillShapes] = useState<Shape[]>([])
  const staged = fillShapes.some((s) => s.kind === 'placed')
  const finishFill = useRef<(() => Promise<boolean>) | null>(null)
  const filling = mode === 'fill' || mode === 'marks'
  // The page to show first: ?page=N (a search hit's page), else the first.
  // Come back to (from Sign, Request signatures, Read), it is the page
  // that was in view, kept for this tab.
  const restore = useRef(Math.max(1, (arrival() === 'pop' && keptPage(id)) || Number(new URLSearchParams(location.search).get('page')) || 1))
  // Once its pages are there: until then page is the first one's.
  useEffect(() => { if (surface?.viewer.pagesCount) keptPage(id, page) }, [id, page, surface])
  // The zoom and scroll a change was made at, for its new version
  // (pagesinit), and keepView, which notes them.
  const kept = useRef<{ scale: number; top: number; left: number } | null>(null)
  const keepView = () => {
    const v = box.current
    if (!surface || !v) return
    restore.current = surface.viewer.currentPageNumber
    kept.current = { scale: surface.viewer.currentScale, top: v.scrollTop, left: v.scrollLeft }
  }
  // Touch screens and phone-wide windows: the panels are sheets at the
  // foot and text is edited with the bar on the keyboard (TextLayer).
  const phone = useMemo(() => matchMedia('(max-width: 720px), (pointer: coarse)').matches, [])
  // Phone-wide: the one-row toolbar (PhoneTools); under 390 px its Save is
  // an icon tool (a button with words keeps a 16 px gutter, which the row
  // has no room for there).
  const narrow = usePhone()
  const tiny = useMedia('(max-width: 389px)')
  const cramped = useMedia('(max-width: 374px)')
  const roomy = useMedia('(min-width: 450px)')

  // The pdf.js viewer, made once for this screen.
  useEffect(() => {
    if (!box.current) return
    const s = makeSurface(box.current)
    // The view to come back to a second time (pagesloaded, below), until
    // the person moves the view themselves.
    let again: { top: number; left: number } | { page: number } | null = null
    s.bus.on('pagechanging', (e: { pageNumber: number }) => setPage(e.pageNumber))
    s.bus.on('scalechanging', (e: { scale: number }) => { setZoom(e.scale); setTick((t) => t + 1) })
    // Entering a drawing mode can finish after a redraw, by which
    // time someone may already be filling a field or editing a paragraph.
    s.bus.on('annotationeditormodechanged', (e: { mode: number }) => {
      if (e.mode !== EditorType.NONE && editorOf[modeNow.current] === undefined &&
          s.viewer.pdfDocument && (s.viewer.annotationEditorMode as unknown as number) === e.mode) {
        s.viewer.annotationEditorMode = { mode: EditorType.NONE }
      }
    })
    s.bus.on('pagesinit', () => {
      // A new version of the file being worked on comes back at the zoom
      // and the scroll it was left at (a saved paragraph used to throw a
      // zoomed phone back to the page's width and its top); a first
      // opening fits the window and goes to its page.
      const v = kept.current
      kept.current = null
      if (v) {
        s.viewer.currentScale = v.scale
        s.viewer.container.scrollTop = v.top
        s.viewer.container.scrollLeft = v.left
        again = { top: v.top, left: v.left }
      } else {
        again = { page: Math.min(restore.current, s.viewer.pagesCount) }
        s.viewer.currentScaleValue = innerWidth < 720 ? 'page-width' : 'auto'
        s.viewer.currentPageNumber = again.page
      }
      // pdf.js starts each document in no editing mode: a drawing tool
      // chosen before is put down, so the toolbar says what a press does
      // (Highlight stayed pressed after a Save and made nothing). Setting
      // pdf.js's mode again here raced its own switch, which waits for the
      // pages' layers, and a tool chosen next then drew nothing.
      if (editorOf[modeNow.current] !== undefined) {
        modeNow.current = 'select'
        setModeState('select')
      }
      setTick((t) => t + 1)
    })
    // The person's own moves (a wheel, a touch, a press, a key) between
    // pagesinit and pagesloaded: the view is then theirs.
    const theirs = () => { again = null }
    const moves = ['wheel', 'pointerdown', 'touchstart', 'keydown'] as const
    for (const m of moves) addEventListener(m, theirs, { capture: true, passive: true })
    // At pagesinit every page may still have the first page's size; pdf.js
    // reads the others' after it. A page of another size (one shown
    // turned in a book of upright pages) is then wider or further down
    // than the scroll could reach, and the view came back short of where
    // it was: the saved page jumped sideways. Once all sizes are known
    // (pagesloaded) the scroll is set again, unless the person moved the
    // view meanwhile. Not judged by where the scroll is: the pages' sizes
    // settling move it too, also when pagesinit already had them all
    // (2026-12-08: from 149 to 93 px in a third of the runs of pdf-book's
    // save test, and the page stood 56 px off).
    s.bus.on('pagesloaded', () => {
      const a = again
      again = null
      if (!a) return
      if ('page' in a) {
        if (s.viewer.currentPageNumber !== a.page) s.viewer.currentPageNumber = a.page
        return
      }
      const c = s.viewer.container
      c.scrollTop = a.top
      c.scrollLeft = a.left
      setTick((t) => t + 1)
    })
    s.bus.on('pagerendered', () => setTick((t) => t + 1))
    // An editor's drawing counts as a change as soon as there is
    // something to undo (pdf.js stores some only when they are finished).
    s.bus.on('editingstateschanged', (e: { details: { hasSomethingToUndo?: boolean; hasSomethingToRedo?: boolean; isEmpty?: boolean } }) => {
      const d = e.details
      if (d.hasSomethingToUndo !== undefined || d.hasSomethingToRedo !== undefined) {
        marksNow.current = { undo: d.hasSomethingToUndo ?? marksNow.current.undo, redo: d.hasSomethingToRedo ?? marksNow.current.redo }
        setMarks(marksNow.current)
      }
      recount()
    })
    const resized = () => setTick((t) => t + 1)
    addEventListener('resize', resized)
    // The pages' room changes without the window's (a bar above them
    // comes or goes: Fill & Sign's, after a change): pdf.js draws
    // what is in view only on a scroll, so it is told. Without this a
    // phone showed a new version's first page blank. Only a change of
    // height counts: a zoom brings or takes away the scroll bar, which
    // changes the width, and an update then made pdf.js draw the pages
    // at the new scale again while the form layer was being placed.
    let roomHeight = -1
    const room = new ResizeObserver((entries) => {
      // A panel opened or closed moves the pages sideways without a draw:
      // the boxes over them (a selected picture's) follow.
      setTick((t) => t + 1)
      const h = entries[entries.length - 1].contentRect.height
      if (h === roomHeight) return
      const first = roomHeight < 0
      roomHeight = h
      // The first report is the size the viewer was made at: nothing moved.
      if (!first && s.viewer.pdfDocument) s.viewer.update()
    })
    room.observe(box.current)
    setSurface(s)
    return () => {
      removeEventListener('resize', resized)
      for (const m of moves) removeEventListener(m, theirs, { capture: true })
      room.disconnect()
      s.setDocument(null)
    }
  }, [])

  const load = useCallback(async () => {
    try {
      setInfo(await pdfApi.open(id))
      setError(null)
    } catch (e) {
      setError(e)
    }
  }, [id])
  useEffect(() => { void load() }, [])
  useTitle(info?.name)

  // Where the document's bytes are: first from the file's own entry, asked
  // for beside the PDF's description, which the engine takes a moment to
  // make on a long file (0.4 s for 500 pages of pictures, 2 s on a slow
  // phone); the first page no longer waits for it. Then from each
  // description (a new version).
  const [src, setSrc] = useState<{ path: string; etag: string } | null>(null)
  useEffect(() => {
    let gone = false
    filesApi.byId(id).then((it) => { if (!gone) setSrc((cur) => cur ?? { path: it.path, etag: it.etag }) }, () => {})
    return () => { gone = true }
  }, [])
  // The version the document on screen was opened at (what a Save of it
  // is made from).
  const docETag = useRef<string | null>(null)
  useEffect(() => {
    // (A copy just made is what is on screen already: drawn anew, what is
    // not saved yet would be gone.)
    if (info && !info.locked && info.etag !== docETag.current) setSrc((cur) => (cur?.path === info.path && cur.etag === info.etag ? cur : { path: info.path, etag: info.etag }))
  }, [info?.path, info?.etag, info?.locked])

  // The document, opened again whenever its version changes.
  const locked = !!info?.locked
  useEffect(() => {
    if (!src || !surface) return
    if (locked) {
      surface.setDocument(null)
      setDoc(null)
      return
    }
    let gone = false
    let displayed = false
    const task = openPdf(urls.content(src.path) + '&v=' + encodeURIComponent(src.etag))
    task.promise.then((d) => {
      if (gone) return
      docETag.current = src.etag
      // pdf.js calls these when its editors or the form change the file.
      const store = d.annotationStorage as unknown as { onSetModified: () => void; onResetModified: () => void; resetModified: () => void; serializable: { map?: Map<string, unknown> } }
      // pdf.js counts its storage as changed when a drawing mode turns the
      // file's own marks of that kind into editors, unchanged: Save came
      // on, and leaving asked about unsaved changes, with nothing done.
      // Only what it would write counts; else it is set back, so the next
      // real change (a value typed) is heard.
      store.onSetModified = () => {
        if (!store.serializable.map?.size) { store.resetModified(); return }
        unsaved.current.stored = true
        recount()
      }
      store.onResetModified = () => { unsaved.current.stored = false; recount() }
      // A drawing mode is left before the document is replaced: a version
      // opened while pdf.js was still highlighting drew nothing with the
      // next tool chosen (its mode is put down for the new one anyway).
      if ((surface.viewer.annotationEditorMode as unknown as number) !== EditorType.NONE && surface.viewer.pdfDocument) {
        surface.viewer.annotationEditorMode = { mode: EditorType.NONE }
      }
      surface.setDocument(d)
      displayed = true
      setDoc(d)
      setPages(d.numPages)
      // A new version has new editors, with nothing of their own to undo.
      forgetMarks()
    }, (e) => {
      // A file that asks for a password, opened before its description
      // came: the description says so (Locked) and asks for it.
      if (!gone && (e as { name?: string }).name !== 'PasswordException') setError(e)
    })
    return () => {
      gone = true
      // Only a load that never reached the viewer is still ours to stop.
      if (!displayed) void task.destroy()
    }
  }, [src, locked, surface])

  // The form waits while a change is on its way to the file and back to
  // the screen (fill.ts, holdFields).
  const docNow = useRef<Doc | null>(null)
  docNow.current = doc
  const heldNow = useRef(false)
  heldNow.current = saving || busy || (!!doc && !!info && docETag.current !== info.etag)
  useEffect(() => (box.current ? holdFields(box.current, () => heldNow.current) : undefined), [])

  // A form the PDF's own security settings do not allow filling is shown,
  // not typed into: its inputs are switched off as pdf.js draws them.
  const noFill = !!reasonFor(info?.restricted, 'fill')
  useEffect(() => (surface && noFill ? lockForm(surface) : undefined), [surface, noFill])

  // The form's rules (fill.ts): read once the document is on screen and
  // again for each version, only for a PDF with fields; the filler then
  // keeps to them, and a field's fault is said in the strip.
  const [rules, setRules] = useState<RuleSet>(new Map())
  const [ruleNote, setRuleNote] = useState<{ name: string; message: string } | null>(null)
  useEffect(() => {
    setRuleNote(null)
    if (!doc || !info?.fields) { setRules(new Map()); return }
    let gone = false
    pdfApi.fields(id).then((r) => { if (!gone) setRules(ruleSet(r.fields as unknown as Parameters<typeof ruleSet>[0])) }, () => {})
    return () => { gone = true }
    // (Also as the description comes: the document may be on screen before
    // it, and the form then had no rules for as long as it was open.)
  }, [doc, !info?.fields])
  useEffect(() => {
    const root = box.current
    if (!root || !rules.size) return
    return watch(root, rules, (name, message) => setRuleNote((n) => (message ? { name, message } : n?.name === name ? null : n)))
  }, [rules])

  // What the PDF asks for (fields to fill, places to sign), asked for once
  // the document is on screen and again for each new version: never on
  // the way to the first page.
  useEffect(() => {
    if (!doc || !info) return
    let gone = false
    import('./needs').then((m) => m.needsApi.get(id)).then((n) => {
      if (gone) return
      setNeeds(n)
      setRecognising(!!n.recognising)
    }, () => {})
    return () => { gone = true }
  }, [doc, info?.etag])

  // Recognise text runs as a background job (internal/pdfneeds): the
  // request only queues it. While it waits or runs the screen says
  // "Recognising…"; its notification (a link to this PDF) brings the new
  // version, with the text layer, and says what was read. A tab that
  // missed the event (its stream was down) asks again on catching up.
  const [recognising, setRecognising] = useState(false)
  const [ocrNote, setOcrNote] = useState('')
  useEffect(() => {
    // The new version is drawn as a change's is (apply: in the queue of
    // changes, at the zoom and scroll it was left at), and what is not
    // saved yet is carried over to it. The current apply: these handlers
    // outlive the render that made them.
    const drawNew = () => void applyNow.current(async () => {
      const d = await pdfApi.open(id)
      const from = docNow.current
      return dirtyNow.current && from && d.etag !== docETag.current ? carry(id, from, d) : d
    }, undefined, {}, true)
    const off = on('notification', (n: { kind?: string; link?: string; subject?: string }) => {
      if (n.link !== `/pdf/${id}`) return
      setRecognising(false)
      setOcrNote(n.subject ?? '')
      drawNew()
    })
    const offCatch = onCatchUp(() => { if (recognisingNow.current) drawNew() })
    return () => { off(); offCatch() }
  }, [id])
  const recognisingNow = useRef(false)
  recognisingNow.current = recognising
  const applyNow = useRef<(fn: (etag: string, agreed: Agreed) => Promise<PDFDoc>, refuse?: (e: ApiError) => boolean, agreed?: Agreed, fresh?: boolean) => Promise<boolean>>(async () => false)
  // recognise queues Recognise text for the version on screen; a signed
  // PDF asks first, as an edit does (questions).
  const recognise = async (force: boolean, agreed: Agreed = {}): Promise<void> => {
    if (!latest.current) return
    try {
      await pdfApi.ocr(id, latest.current, force, agreed)
      setOcrNote('')
      setRecognising(true)
    } catch (e) {
      const more = e instanceof ApiError ? questions[e.code] : undefined
      if (!more) { setError(e); return }
      const yes = await new Promise<boolean>((resolve) => setQuestion({
        ...more, message: (e as ApiError).message, answer: (y) => { setQuestion(null); resolve(y) },
      }))
      if (yes) await recognise(force, { ...agreed, ...more.agree })
    }
  }

  // The text editor's way to save its block before the Edit mode ends,
  // and its blocks of a page.
  const finishText = useRef<(() => Promise<boolean>) | null>(null)
  const blocksOf = useRef<((page: number) => Promise<TextBlock[]>) | null>(null)
  const firstPress = useRef<{ page: number; p: [number, number] } | null>(null)
  // Whether the text layer is on the pages (and so takes presses itself).
  const textLayerOn = () => !!box.current?.querySelector('.pdf-textlayer')
  // setMode says false when the mode could not change (a block still has
  // a question to answer). Another tool ends the Edit mode, and the Edit
  // panel with it (it would show actions for a mode that is off).
  const setMode = async (m: Mode, saved = false): Promise<boolean> => {
    // A mode the PDF's own security settings refuse is never entered,
    // whichever way it was asked for (a button, a panel, a key).
    const refused = reasonFor(info?.restricted, modeKind[m])
    if (refused) { toast(refused); return false }
    if (filling && m !== mode && !saved) {
      if (busy || saving) return false
      if (staged && !(await ask('Discard the marks and signatures you have placed on this PDF?', 'Discard'))) return false
    }
    if (mode === 'edit' && m !== 'edit') {
      if (finishText.current && !(await finishText.current())) return false
      // Twice: a second text may be typed while the first is being saved.
      if (!(await editMode.commitText()) || !(await editMode.commitText())) return false
      setPanel((p) => (p === 'edit' ? null : p))
    }
    if (m === 'fill' || m === 'marks') {
      prepareAsked.current = false
      setPanel(null)
      setShapes([])
    }
    modeNow.current = m
    setModeState(m)
    if (m === 'edit' && !engine) void loadEngine().then((e) => {
      if (gone.current || engineNow.current) return e.close()
      engineNow.current = e
      setEngine(e)
    })
    setDrawn(null)
    if (!surface) return true
    const editor = editorOf[m] ?? EditorType.NONE
    if ((surface.viewer.annotationEditorMode as unknown as number) !== editor) enterEditing(surface, editor, m)
    return true
  }
  // enterEditing sets pdf.js's editing mode, and asks again while it has
  // not come. From no mode, pdf.js first draws again the pages in view
  // that hold marks it can edit (a saved highlight) and waits for each;
  // a page scrolled away meanwhile is never drawn, and the mode never
  // came (Draw chosen at the last page, then a drawing on the page above
  // it, drew nothing). Asked again, it waits for the pages in view now.
  const enterEditing = (sf: Surface, editor: number, m: Mode) => {
    let tries = 0
    let timer = 0
    const stop = () => { clearTimeout(timer); sf.bus.off('annotationeditormodechanged', came) }
    const came = (e: { mode: number }) => { if (e.mode === editor) stop() }
    const again = () => {
      if (modeNow.current !== m || !sf.viewer.pdfDocument || ++tries > 20) { stop(); return }
      sf.viewer.annotationEditorMode = { mode: editor }
      timer = window.setTimeout(again, 250)
    }
    sf.bus.on('annotationeditormodechanged', came)
    sf.viewer.annotationEditorMode = { mode: editor }
    timer = window.setTimeout(again, 250)
  }

  // apply runs a server change, then draws the new version where the
  // person was. Changes run one after another, each with the version the
  // one before it made (latest, not the version this render saw): a
  // second click while the page redrew used to send the old version and
  // be refused with "The file changed meanwhile".
  const latest = useRef<string | undefined>(undefined)
  if (info && latest.current === undefined) latest.current = info.etag
  useEffect(() => { if (info?.etag) latest.current = info.etag }, [info?.etag])
  // target makes the copy a Save as a copy goes on in, just before its
  // first write: byte for byte the version on screen, so every way of
  // saving then works on it as on the PDF itself. Nothing to do otherwise.
  const target = async () => {
    const c = copying.current
    if (!c || c.made) return
    // What pdf.js holds belongs to the version on screen; a change made a
    // moment ago may not be drawn yet.
    const from = (dirtyNow.current && docETag.current) || latest.current || ''
    let d: PDFDoc
    try {
      d = await pdfApi.copy(file.current, from)
    } catch (e) {
      // Somebody saved the PDF since: the copy is made of theirs, and given
      // the version on screen, which the changes belong to.
      if (!(e instanceof ApiError) || e.code !== 'precondition' || !docNow.current) throw e
      const theirs = await pdfApi.copy(file.current, (await pdfApi.open(file.current)).etag)
      d = { ...theirs, ...await pdfApi.save(theirs.id, theirs.etag, await docNow.current.getData()) }
    }
    c.made = d
    file.current = d.id
    latest.current = d.etag
    if (docETag.current === from) docETag.current = d.etag
    // The changes before it are the original's to undo.
    setUndos(() => [])
    setRedos(() => [])
  }
  // agrees puts the server's question and waits for the answer.
  const agrees = (e: ApiError) => new Promise<boolean>((resolve) => setQuestion({
    ...questions[e.code], message: e.message, answer: (y) => { setQuestion(null); resolve(y) },
  }))
  const queue = useRef<Promise<unknown>>(Promise.resolve())
  const changes = useRef(0)
  //
  // Before a change the file cannot take as it is, the server answers
  // with a question instead of saving: breaks_signatures (the PDF is
  // signed and the change makes its signatures invalid) or missing_glyphs
  // (a line's own font has no letters for some of the typed text). The
  // person is asked, and only on their yes is the change sent again with
  // that agreement; nothing was saved before.
  //
  // refuse, when given, takes the server's refusals the caller shows
  // itself (true: handled, no error banner).
  //
  // agreed is what the person already agreed to (a redo of a change they
  // were asked about).
  //
  // What pdf.js's editors and the form hold and is not saved yet (a
  // highlight, a drawing, a typed value) is saved first, as its own step:
  // the new version is drawn anew from the file, and it used to be lost
  // (a highlight made, then a comment: the highlight was gone). fresh:
  // the server made the new version itself (Recognise text), which a
  // save first could only be refused by.
  const apply = (fn: (etag: string, agreed: Agreed) => Promise<PDFDoc>, refuse?: (e: ApiError) => boolean, agreed: Agreed = {}, fresh = false): Promise<boolean> => {
    // run is one try; a yes to the server's question tries again in the
    // same turn of the queue (a new turn would wait for this one).
    const run = async (agreed: Agreed): Promise<boolean> => {
      if (!info || !latest.current) return false
      if (!fresh && dirtyNow.current && !(await saveNow.current({ quiet: true, ask: false }))) return false
      setBusy(true)
      try {
        await target()
        const d = await fn(latest.current, agreed)
        latest.current = d.etag
        setError(null)
        const n = ++changes.current
        keepView()
        setInfo((cur) => (cur ? { ...cur, ...d } : cur))
        // The full description, unless another change came first.
        void pdfApi.open(file.current).then((fresh) => { if (n === changes.current) setInfo(fresh) }, () => {})
        return true
      } catch (e) {
        // Stopped by the person (a tool's Cancel, which says so itself).
        if ((e as Error).name === 'AbortError') return false
        if (e instanceof ApiError && refuse?.(e)) return false
        const more = e instanceof ApiError ? questions[e.code] : undefined
        if (!more) {
          setError(e)
          return false
        }
        setBusy(false)
        return (await agrees(e as ApiError)) ? run({ ...agreed, ...more.agree }) : false
      } finally {
        setBusy(false)
      }
    }
    const next = queue.current.then(() => run(agreed), () => run(agreed))
    queue.current = next
    return next
  }
  applyNow.current = apply
  const saved = (): Promise<string> => {
    const run = async () => (!dirtyNow.current || !canEdit || (await saveNow.current({ quiet: true, ask: false })) ? latest.current ?? '' : '')
    const next = queue.current.then(run, run)
    queue.current = next
    return next
  }
  // The current save, for apply's runs (made by an earlier render).
  const saveNow = useRef<(o: SaveOptions) => Promise<boolean>>(async () => false)
  // change runs server edits as one undo step: the server answers an
  // edit saved as an incremental update with the way back (undo); one it
  // had to write in full ends what can be undone (an undo writes back
  // the bytes before an edit, which would drop it). redo: the step is
  // being done again, so what can be redone stays. refuse is apply's.
  const change = async (ops: PDFOp[], o: { redo?: boolean; agreed?: Agreed; refuse?: (e: ApiError) => boolean; signal?: AbortSignal } = {}): Promise<boolean> => {
    let made: { d: PDFDoc; agreed: Agreed; before: string } | null = null
    const ok = await apply(async (etag, agreed) => {
      const d = await pdfApi.edit(file.current, etag, ops, agreed, o.signal)
      made = { d, agreed, before: etag }
      return d
    }, o.refuse, o.agreed)
    const m = made as { d: PDFDoc; agreed: Agreed; before: string } | null
    if (ok && m) {
      const { d, agreed } = m
      // The same version back: nothing changed (a flatten with nothing to
      // flatten), and what can be undone stays.
      if (d.etag === m.before) return ok
      setUndos((u) => (d.undo ? [...u, { undo: d.undo, redo: ops, agreed, after: d.etag }] : []))
      if (!o.redo) setRedos(() => [])
    }
    return ok
  }
  const edit = (ops: PDFOp[], signal?: AbortSignal) => change(ops, { signal })

  // saveBlock saves a block from the in-place editor as one undo step.
  // A rewrite the server refused because it would move other text
  // (layout_changed: nothing was saved) comes back as its message, which
  // the editor shows at the block.
  const saveBlock = async (op: BlockSave): Promise<boolean | string> => {
    let refused = ''
    const ok = await change([op as PDFOp], { refuse: (e) => (e.code === 'layout_changed' ? ((refused = e.message || 'Not saved'), true) : false) })
    return refused || ok
  }
  // undo takes back the newest thing done. A mark drawn and not saved is
  // pdf.js's own to take back (its editors keep their steps); else the
  // last change saved, whose version before it the server writes back
  // byte for byte. A value typed into the form, which pdf.js cannot take
  // back, is saved first as a step and that step undone, so Redo brings
  // it again.
  // One at a time: a second press of the keys asked for the same step again.
  const undoing = useRef(false)
  const undo = async () => {
    if (undoing.current) return
    undoing.current = true
    try { await undoOne() } finally { undoing.current = false }
  }
  const undoOne = async () => {
    // New text not yet added is what an undo takes back first.
    if (editMode.newText) { editMode.setNewText(null); return }
    // An open block is finished first: in the version the undo makes it
    // could not be saved any more. Its change is then the newest step.
    if (modeNow.current === 'edit' && finishText.current && !(await finishText.current())) return
    if (marksNow.current.undo) { surface?.bus.dispatch('editingaction', { source: null, name: 'undo' }); return }
    if (dirtyNow.current && !(await save({ quiet: true, ask: false }))) return
    const s = undosNow.current[undosNow.current.length - 1]
    if (!s || latest.current !== s.after) return
    editMode.clear()
    let back = ''
    if (await apply(async (etag) => { const d = await pdfApi.undo(file.current, etag, s.undo); back = d.etag; return d })) {
      // The file is now byte for byte the version the step before made,
      // under a new version tag: that step's undo applies to it (a second
      // Undo was refused before, as the tags differed).
      setUndos((u) => {
        const rest = u.slice(0, -1)
        if (rest.length && back) rest[rest.length - 1] = { ...rest[rest.length - 1], after: back }
        return rest
      })
      setRedos((r) => [...r, s])
    }
  }
  const redo = async () => {
    if (marksNow.current.redo) { surface?.bus.dispatch('editingaction', { source: null, name: 'redo' }); return }
    const s = redosNow.current[redosNow.current.length - 1]
    if (!s || editMode.newText) return
    editMode.clear()
    setRedos((r) => r.slice(0, -1))
    let refused = ''
    const done = Array.isArray(s.redo)
      ? await change(s.redo, { redo: true, agreed: s.agreed, refuse: (e) => (e.code === 'layout_changed' ? ((refused = e.message || 'Not saved'), true) : false) })
      : await resave(s.redo)
    // Not redone: the step stays to try again, and a refusal is said (no
    // block is open to say it at).
    if (!done) {
      setRedos((r) => [...r, s])
      if (refused) setError(new ApiError(0, 'refused', refused))
    }
  }
  // resave adds a Save's bytes again (its redo), as an undoable step.
  const resave = async (a: Appended): Promise<boolean> => {
    let made: PDFDoc | null = null
    const ok = await apply(async (etag) => (made = await pdfApi.save(file.current, etag, a.tail, a.at, a.letters)))
    const d = made as PDFDoc | null
    if (ok && d?.undo) setUndos((u) => [...u, { undo: d.undo!, redo: a, agreed: {}, after: d.etag }])
    return ok
  }
  // The platform's undo keys, when no field has the focus (a field's own
  // undo comes first). Heard before pdf.js's own (which also listens on
  // the window, from capture) and kept from it: both used to act on one
  // press, pdf.js taking back a drawing and this the comment before it.
  useEffect(() => {
    const key = (e: KeyboardEvent) => {
      const mod = /Mac|iPhone|iPad/.test(navigator.platform) ? e.metaKey : e.ctrlKey
      const t = e.target as HTMLElement | null
      if (!mod || t?.closest('input, textarea, [contenteditable="true"]')) return
      const k = e.key.toLowerCase()
      const back = k === 'z' && !e.shiftKey
      if (!back && !((k === 'z' && e.shiftKey) || k === 'y')) return
      e.preventDefault()
      e.stopPropagation()
      void (back ? undo() : redo())
    }
    addEventListener('keydown', key, { capture: true })
    return () => removeEventListener('keydown', key, { capture: true })
  })

  // Save writes what pdf.js's editors and the form hold into the file, as
  // an undoable step: pdf.js writes an incremental update, and only the
  // bytes it added are sent (appended.ts). quiet: no toast (Fill & Sign
  // says Saved once, after its own change; a save made first before a
  // change or an undo says nothing). ask: empty required fields are asked
  // about (Save pressed; not a save made on the way to something else).
  // It says whether everything is saved.
  const save = async (o: SaveOptions = {}): Promise<boolean> => {
    if (!doc || !info) return false
    // A block open with changes is saved first (its own server step),
    // when Save is pressed (a save on the way to another change is made
    // in that change's turn, which the block's step would wait behind).
    if (o.ask !== false && textChanged && finishText.current && !(await finishText.current())) return false
    if (!dirtyNow.current) return true
    // The form's rules first: a wrong value is not saved (the first is
    // shown and taken to), empty required fields are asked about.
    if (rules.size) {
      const root = box.current
      const r = await review(doc, rules, root)
      if (r.wrong.length) {
        const first = r.wrong[0]
        if (root) for (const f of r.wrong) mark(root, f.name, f.message)
        setRuleNote({ name: first.name, message: first.message })
        surface?.viewer.scrollPageIntoView({ pageNumber: first.page })
        requestAnimationFrame(() => root?.querySelector<HTMLElement>(`.annotationLayer [name="${CSS.escape(first.name)}"]`)?.focus())
        toast(r.wrong.length === 1 ? 'Not saved: 1 field to correct' : `Not saved: ${r.wrong.length} fields to correct`)
        return false
      }
      if (r.missing.length && o.ask !== false) {
        const n = r.missing.length
        const names = r.missing.slice(0, 3).map((f) => f.name).join(', ') + (n > 3 ? ', …' : '')
        if (!(await ask(`${n === 1 ? '1 required field is' : `${n} required fields are`} empty: ${names}. Save anyway?`, 'Save', false))) return false
      }
    }
    setSaving(true)
    try {
      // pdf.js's drawing mode is left first, as a tool change does: a
      // drawing under way is finished and written with the rest.
      await leaveEditing()
      const letters = typedLetters(doc)
      const data = await doc.saveDocument()
      keepView()
      await target()
      // The version on screen (the one pdf.js's bytes are of): a file
      // changed meanwhile is refused, never overwritten.
      const at = docETag.current ?? info.etag
      const original = await doc.getData()
      const tail = appended(original, data)
      const send = (check: boolean) => pdfApi.save(file.current, at, tail ?? data, tail ? original.length : 0, letters, check)
      // A signed PDF: asked first when this makes a signature invalid.
      const d = await send(!!info.signed).catch(async (e) => {
        if (breaks(e) && (await agrees(e))) return send(false)
        throw e
      })
      latest.current = d.etag
      changes.current++ // a description asked for before this is old (apply)
      // What the editors held is in the file now (and its step is the
      // server's to undo).
      forgetMarks()
      // Undoable when only added to; a file pdf.js wrote anew ends what
      // can be undone (an undo writes back the bytes before a change).
      if (d.undo && tail) setUndos((u) => [...u, { undo: d.undo!, redo: { tail: tail.slice(), at: original.length, letters }, agreed: {}, after: d.etag }])
      else setUndos(() => [])
      setRedos(() => [])
      setInfo({ ...info, ...d })
      if (!o.quiet && !copying.current) toast('Saved')
      sayMissing(d)
      setError(null)
      return true
    } catch (e) {
      // pdf.js counts its changes as saved once it has written them; they
      // are not, and stay to be saved again.
      unsaved.current.stored = true
      recount()
      // Not saved: the tool chosen is on again.
      const editor = editorOf[modeNow.current]
      if (editor !== undefined && surface) surface.viewer.annotationEditorMode = { mode: editor }
      if (!breaks(e)) setError(e)
      return false
    } finally {
      setSaving(false)
    }
  }
  saveNow.current = save
  // leaveEditing puts pdf.js's editing mode to none and waits until it is.
  const leaveEditing = async () => {
    const v = surface?.viewer
    if (!v || (v.annotationEditorMode as unknown as number) === EditorType.NONE) return
    const done = new Promise<void>((resolve) => {
      const on = (e: { mode: number }) => { if (e.mode === EditorType.NONE) { surface!.bus.off('annotationeditormodechanged', on); resolve() } }
      surface!.bus.on('annotationeditormodechanged', on)
      setTimeout(() => { surface!.bus.off('annotationeditormodechanged', on); resolve() }, 1000)
    })
    v.annotationEditorMode = { mode: EditorType.NONE }
    await done
  }

  // Clicks and drags on pages, for the server's tools.
  const onPointerDown = (e: React.PointerEvent) => {
    // PDF.js places and focuses an empty text box on pointerup. A
    // finger's subsequent mouse press can focus its wrapper instead.
    // Keep the tap on the blank layer, and leave the normal blur of an
    // existing draft, selection and toolbar buttons to PDF.js.
    if (mode === 'freetext' && e.pointerType === 'touch' && e.isPrimary && e.button === 0 &&
        e.target instanceof Element && e.target.matches('.annotationEditorLayer.freetextEditing') &&
        !textBox.current?.el.textContent?.trim()) {
      e.preventDefault()
      return
    }
    // A press in the Edit mode before its text layer is there (its engine
    // and code load as the mode starts) is kept and acted on once it is:
    // the first click into text used to do nothing, and only a second one
    // edited. (A finger's, on its tap: the click below.)
    if (surface && mode === 'edit' && !textLayerOn()) {
      // (A press on one of the PDF's form fields is the field's: widgets.ts.)
      if (onFormField(e.target)) return
      const at = pageAt(surface.viewer, e)
      if (at && e.pointerType === 'mouse') firstPress.current = { page: at.page, p: [at.x, at.y] }
      return
    }
    if (!surface || !boxModes.includes(mode)) return
    const at = pageAt(surface.viewer, e)
    if (!at) return
    e.preventDefault()
    setDrag({ page: at.page, x: at.x, y: at.y, box: [at.x, at.y, at.x, at.y] })
  }
  const onPointerMove = (e: React.PointerEvent) => {
    const drag = dragNow.current
    if (!drag || !surface) return
    const at = pageAt(surface.viewer, e)
    if (!at || at.page !== drag.page) return
    setDrag({ ...drag, box: [Math.min(drag.x, at.x), Math.min(drag.y, at.y), Math.max(drag.x, at.x), Math.max(drag.y, at.y)] })
  }
  const onPointerUp = () => {
    const drag = dragNow.current
    if (!drag) return
    const b = drag.box
    setDrag(null)
    if (b[2] - b[0] < 4 || b[3] - b[1] < 4) {
      // A click, not a drag: in the Forms panel it places a field of its
      // kind's size there (FormsPanel sizes the point); a redaction or a
      // crop needs a box.
      if (mode === 'field') setDrawn({ page: drag.page, box: [drag.x, drag.y, drag.x, drag.y] })
      return
    }
    setDrawn({ page: drag.page, box: b })
  }
  const onClick = (e: React.MouseEvent) => {
    if (surface && mode === 'edit' && !textLayerOn() && !firstPress.current) {
      if (onFormField(e.target)) return
      const at = pageAt(surface.viewer, e)
      if (at) firstPress.current = { page: at.page, p: [at.x, at.y] }
      return
    }
    if (!surface || (mode !== 'comment' && mode !== 'stamp')) return
    const at = pageAt(surface.viewer, e)
    if (!at) return
    if (mode === 'stamp') stamp.press(at.page, at.x, at.y)
    else setComment({ page: at.page, point: [at.x, at.y] })
  }

  // The Stamp tool (StampTool.tsx): its list opens as the tool is chosen.
  const stamp = useStamp({
    on: mode === 'stamp', folder: parent(info?.path ?? '/'), edit, done: () => void setMode('select'),
    centre: () => (surface ? visibleCentre(surface.viewer) : null),
  })
  useEffect(() => { if (mode !== 'stamp') stamp.reset() }, [mode])
  // A press kept for the text layer is for this time in the Edit mode only.
  useEffect(() => { if (mode !== 'edit') firstPress.current = null }, [mode])

  // The Edit mode's pictures and new text (EditMode.tsx).
  const editMode = useEditMode({ id, etag: info?.etag, on: mode === 'edit', viewer: surface?.viewer ?? null, phone, change, blocksOf, setError })

  // On a phone the panels and the text sheet stand at the foot of the
  // screen; the pages end above them, so nothing covers the page (the
  // sheet's height is measured: it changes with what it holds and with
  // the on-screen keyboard).
  const stage = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    const st = stage.current
    if (!st || !phone) {
      if (st) st.style.marginBottom = ''
      return
    }
    const sheets = [...document.querySelectorAll<HTMLElement>('.pdf-ws .pdf-panel, .pdf-te-touchbar')]
    const measure = () => {
      const bottom = (st.parentElement ?? st).getBoundingClientRect().bottom
      let covered = 0
      for (const el of sheets) {
        // Only a sheet: on a wide touch screen the panel stands beside the pages.
        const css = getComputedStyle(el)
        if (el.isConnected && css.display !== 'none' && css.position === 'fixed') covered = Math.max(covered, bottom - el.getBoundingClientRect().top)
      }
      const px = `${Math.round(Math.max(0, covered))}px`
      if (st.style.marginBottom !== px) st.style.marginBottom = px
      // What is selected stays in view as the pages' room changes (the
      // sheet grows with a picture's actions).
      const sel = st.querySelector<HTMLElement>('.pdf-shape.picture.movable')
      if (sel) reveal(sel)
    }
    measure()
    const ro = new ResizeObserver(measure)
    sheets.forEach((el) => ro.observe(el))
    // The keyboard's bar is placed by the text editor on the same resize
    // (TextLayer keyboardNow), maybe after this listener: measured again
    // in the next frame as well.
    let frame = 0
    const resized = () => {
      measure()
      cancelAnimationFrame(frame)
      frame = requestAnimationFrame(measure)
    }
    visualViewport?.addEventListener('resize', resized)
    addEventListener('pdf-te-bar', measure)
    return () => { ro.disconnect(); cancelAnimationFrame(frame); visualViewport?.removeEventListener('resize', resized); removeEventListener('pdf-te-bar', measure) }
  }, [phone, panel, textOpen, mode, editMode.selected, editMode.newText])

  // Two fingers on a touch screen, a trackpad's pinch and Ctrl (Cmd) with
  // the wheel zoom the pages (pinch.ts), as in Read, not the whole of
  // Hearth around them (the browser's own zoom: the manual's "Ctrl and
  // the mouse wheel ... zoom too" did nothing to the pages). In every
  // mode but the two that draw boxes with a finger (redact, field), whose
  // touches stay theirs as before.
  const modeNow = useRef(mode)
  modeNow.current = mode
  // Its code comes after the pages (its own chunk).
  useEffect(() => {
    const sc = box.current
    if (!surface || !sc) return
    let stop: (() => void) | null = null
    let gone = false
    void import('./pinch').then(({ attachPinch }) => {
      if (!gone) stop = attachPinch(surface.viewer, sc, () => !boxModes.includes(modeNow.current))
    })
    return () => {
      gone = true
      stop?.()
    }
  }, [surface])

  // The shapes: the panel's own, Fill & Sign's, the Edit mode's selected
  // picture and new text, and the box being dragged. (Text is edited in
  // place: TextLayer.)
  const all: Shape[] = [...shapes, ...fillShapes, ...editMode.shapes, ...stamp.shapes]
  if (drag) all.push({ key: 'drag', page: drag.page, box: drag.box, kind: 'draft' })
  // (A new field's box is the Forms panel's own shape: it sizes a click.)
  if (drawn && mode === 'crop') all.push({ key: 'drawn', page: drawn.page, box: drawn.box, kind: 'draft' })

  // A field and a placed mark save separately. Only leave once both
  // have succeeded. A refusal keeps the pending work on this page.
  const addedText = !!editMode.newText?.text.trim()
  const pending = dirty || staged || textChanged || addedText || typing
  const saveAll = async (): Promise<boolean> => {
    if (staged) return (await finishFill.current?.()) === true
    if (!(await save())) return false
    return !addedText || editMode.commitText()
  }

  // Back, the bar's and the browser's, returns to where the PDF was opened
  // from; opened from outside Hearth, to its folder.
  const folder = info ? routeOf(parent(info.path)) : '/files'
  const backWords = useBackLabel(folder)
  const [continuing, setContinuing] = useState(false)
  const working = busy || saving || continuing
  // The browser's Back, held by the question, goes on once the guards of
  // the history and of a load are off.
  const [backing, setBacking] = useState(false)
  const held = !backing && (pending || working)
  const leave = useLeaveGuard(held, folder, 'Discard your unsaved changes to this PDF?', { busy: working, back: () => setBacking(true) })
  useEffect(() => held ? holdPage(() => true, true) : undefined, [held])
  useEffect(() => { if (backing) goBack(folder, true) }, [backing])
  const back = () => {
    if (working) return
    if (pending) void leave.cancel()
    else goBack(folder)
  }

  // Sign and Read open the stored version. A cancelled save or a late
  // answer after leaving this workspace must never open another screen.
  const openNext = async (to: string) => {
    if (working) return
    if (!pending && !dirtyNow.current) return navigate(to)
    const here = box.current
    const question = panel === 'forms'
      ? 'Save changes to this PDF, including any answers entered in Preview? Anyone who receives the PDF can see those answers.'
      : 'Save your changes to this PDF before continuing?'
    if (!(await ask(question, 'Save and continue', false)) || !here?.isConnected) return
    setContinuing(true)
    try {
      if (await saveAll() && here.isConnected) {
        // Keep the guard active until its history entry is gone.
        leave.go(to)
        return
      }
    } catch (e) {
      setError(e)
    }
    setContinuing(false)
  }
  // Save as a copy saves everything Save does into a new file next to this
  // one and goes on in it; the original and its versions stay as they are.
  // What is refused once the copy is there (a question answered no) stays
  // on screen, unsaved, over the copy.
  const [saveMenu, setSaveMenu] = useState<{ x: number; y: number } | null>(null)
  const saveCopy = async () => {
    if (working || !doc) return
    const c: { made?: PDFDoc } = copying.current = {}
    setError(null)
    setContinuing(true)
    let all = false
    try {
      all = !(pending || dirtyNow.current) || await saveAll()
      // Nothing was waiting: the copy alone.
      if (all) await target()
    } catch (e) {
      all = false
      setError(e)
    }
    copying.current = null
    if (!box.current) return
    const d = c.made
    if (d) {
      setInfo((cur) => (cur && cur.id !== d.id ? { ...cur, ...d } : cur))
      setRecognising(false)
      const to = `/pdf/${d.id}`
      moved(to)
      navigate(to, true, true)
      if (all) toast(`Saved as ${d.name}`)
    }
    setContinuing(false)
  }
  // Print opens the dialog (print/Print.tsx). What pdf.js holds and is not
  // saved (a highlight, a typed value) is printed as it is on screen,
  // unsaved, so a form one can only read is filled in and printed. What
  // only the server can put into the file is saved first, on a yes.
  const [printing, setPrinting] = useState(false)
  const noPrint = reasonFor(info?.restricted, 'print')
  const print = async () => {
    if (noPrint) { toast(noPrint); return }
    if (!doc || working || printing) return
    if (staged || textChanged || addedText) {
      if (!(await ask('Save your changes to this PDF before printing?', 'Save and print', false)) || !(await saveAll())) return
    }
    if (editorOf[modeNow.current] !== undefined) {
      // A drawing under way is finished first.
      await leaveEditing()
      await setMode('select')
    }
    setPrinting(true)
  }
  const printBytes = async () => {
    if (!dirtyNow.current) return doc!.getData()
    const stored = unsaved.current.stored
    try {
      return await doc!.saveDocument()
    } finally {
      // pdf.js counts what it wrote as saved; it is not.
      unsaved.current.stored = stored
      recount()
    }
  }
  // The file as it is stored is what downloads and what is sent: what is
  // not in it yet is saved first, on a yes, as for Print.
  const savedFor = async (doing: string, yes: string) =>
    !(pending || dirtyNow.current) || ((await ask(`Save your changes to this PDF before ${doing}?`, yes, false)) && await saveAll())
  const downloadFile = async () => {
    if (!info || working) return
    if (canEdit && !(await savedFor('downloading', 'Save and download'))) return
    download(urls.content(info.path, true))
  }
  // Preserve the usual browser action for opening a link in another tab.
  const follow = (e: ReactMouseEvent<HTMLAnchorElement>) => {
    if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.defaultPrevented) return
    e.preventDefault()
    void openNext(e.currentTarget.pathname + e.currentTarget.search)
  }
  // go brings page n to the top of the view (also the page in view: its
  // top, as a number typed into the box asks).
  const go = (n: number) => { if (surface && n >= 1 && n <= pages) surface.viewer.scrollPageIntoView({ pageNumber: n }) }
  const zoomBy = (f: number) => { if (surface) surface.viewer.currentScale = Math.min(MAX_SCALE, Math.max(MIN_SCALE, surface.viewer.currentScale * f)) }
  const canEdit = !!info?.canEdit && info.editable
  // no is why the PDF's own security settings refuse a kind of change
  // ('' when they allow it): its tools stay in their places, switched off.
  const no = (kind: Kind | undefined) => reasonFor(info?.restricted, kind)
  // Leaving the Edit panel for another ends the Edit mode (the others set
  // their own mode or none).
  const toggle = async (p: Panel) => {
    const refused = panel === p ? '' : reasonFor(info?.restricted, panelKind[p])
    if (refused) { toast(refused); return }
    // Fields are looked for by themselves once only, as the form was made.
    prepareAsked.current = false
    if (filling && !(await setMode('select'))) return
    if (panel === 'edit' && p !== 'edit' && mode === 'edit' && !(await setMode('select'))) return
    setPanel(panel === p ? null : p)
    // The Edit mode starts with its button, not once its panel's code has
    // come: a click into text right after it is the mode's (it used to be
    // lost, and only a second click edited).
    if (p === 'edit' && panel !== 'edit' && mode !== 'edit') void setMode('edit')
  }
  // A panel's own changes (pages, forms, the tools) are
  // not replayed by Redo: one made after an undo ends what can be redone
  // and undone, as a typed edit does in any editor (a redo replayed onto
  // other pages would change the wrong picture or text).
  const panelApply = async (fn: (etag: string, agreed: Agreed) => Promise<PDFDoc>) => {
    const before = latest.current
    const ok = await apply(fn)
    // (The same version back: nothing changed, as in change.)
    if (ok && latest.current !== before) { setUndos(() => []); setRedos(() => []) }
    return ok
  }
  const panelProps = info && doc && surface
    ? { info, doc, surface, page, mode, setMode, apply: panelApply, edit, openNext, saved, reload: () => void load(), setShapes, drawn, editMode, phone, find: prepareAsked.current,
      ocr: { recognising, note: ocrNote, run: (force: boolean) => recognise(force) },
      onClose: () => { prepareAsked.current = false; setPanel(null); setShapes([]); void setMode('select') } }
    : null

  const editTools: { id: Panel; icon: IconName; label: string; edit?: boolean }[] = [
    ...(outline.length ? [{ id: 'contents' as Panel, icon: 'toc' as IconName, label: 'Contents' }] : []),
    { id: 'pages', icon: 'pages', label: 'Pages' },
    { id: 'search', icon: 'search', label: 'Search' },
    { id: 'edit', icon: 'editText', label: 'Edit text and pictures', edit: true },
    { id: 'forms', icon: 'formField', label: 'Prepare form', edit: true },
    // (A redacted PDF is a new file.)
    ...(!info || info.canCreate ? [{ id: 'redact' as Panel, icon: 'redact' as IconName, label: 'Redact' }] : []),
    { id: 'document', icon: 'info', label: 'Document' },
    { id: 'tools', icon: 'more', label: 'More tools' },
  ]

  // A drawing tool chosen again (Stamp) starts over; any other is the mode.
  const pickTool = (m: Mode) => { if (m === 'stamp' && mode === 'stamp') stamp.reset(); else void setMode(m) }
  const canUndo = !busy && (marks.undo || dirty || (undos.length > 0 && undos[undos.length - 1].after === info?.etag))
  const canRedo = !busy && (marks.redo || redos.length > 0)
  // Undo and Redo show once there is something done to take back.
  const undoShown = canEdit && (undos.length > 0 || redos.length > 0 || marks.undo || marks.redo || dirty)
  // Save is on when there is something to save: what pdf.js's editors and
  // the form hold, or a text block open with changes (Save saves it).
  // (Save is its icon alone under 390 px, and under 450 px when Contents
  // is in the phone's row too: its word would push the row off the screen.)
  const saveButton = info && canEdit && (narrow && (tiny || (!roomy && outline.length > 0))
    ? <button type="button" className="pdf-tool pdf-save-icon" aria-label="Save" title="Save" aria-busy={saving || busy} disabled={!pending || working} onClick={saveAll}><Icon name="save" size={20} /></button>
    : <Button kind="primary" icon="save" className="pdf-save" busy={saving || (narrow && busy)} disabled={!pending || working} aria-label="Save" onClick={saveAll}>Save</Button>
  )
  // Save as a copy, where a file can be made and changed next to this one: beside Save
  // (under More on a phone), or in its place on a form one may only read,
  // whose answers can be typed but not saved into it.
  const readForm = !canEdit && !!info?.fields && !noFill
  const canCopy = !!info?.canCopy && info.editable && !info.locked && (canEdit || readForm)
  const copyOff = !doc || working || (readForm && !pending)
  const copyButton = canCopy && (readForm
    ? <Button kind="primary" icon="save" className="pdf-save" disabled={copyOff} onClick={() => void saveCopy()}>Save as a copy</Button>
    : <IconButton icon="chevronDown" label="Save options" aria-haspopup="menu" aria-expanded={!!saveMenu} disabled={copyOff}
        onClick={(e) => { const r = e.currentTarget.getBoundingClientRect(); setSaveMenu({ x: r.left, y: r.bottom + 4 }) }} />
  )
  const badges = (
    <>
      {info && (!info.canEdit || !info.editable) && <span className="pdf-badge" title={info.readOnlyReason}>Read only</span>}
      {busy && !narrow && <span className="pdf-badge">Working…</span>}
    </>
  )
  const pageAndZoom = (
    <>
      <div className="pdf-pageno">
        <PageBox page={page} go={go} />
        <span>of {pages}</span>
      </div>
      <IconButton icon="zoomOut" label="Zoom out" onClick={() => zoomBy(1 / 1.2)} />
      <span className="pdf-zoom">{Math.round(zoom * 100)}%</span>
      <IconButton icon="zoomIn" label="Zoom in" onClick={() => zoomBy(1.2)} />
    </>
  )
  // The phone's row (PhoneTools): Select, Edit text, Annotate, Sign and
  // Pages; the rest under More.
  const panelItem = (id: Panel): PhoneItem => {
    const t = editTools.find((x) => x.id === id)!
    return { label: t.label, icon: t.icon, pressed: panel === id, off: off(no(panelKind[id])), run: () => void toggle(id) }
  }
  const phoneBefore: PhoneItem[] = [
    { label: tools[0].label, icon: tools[0].icon, pressed: mode === 'select', run: () => pickTool('select') },
    ...(canEdit ? [panelItem('edit')] : []),
  ]
  const phoneAnnotate: PhoneItem[] = canEdit ? tools.slice(1).map((t) => ({ label: t.label, icon: t.icon, pressed: mode === t.id, off: off(no(modeKind[t.id])), run: () => pickTool(t.id) })) : []
  // Contents stands in the row when the PDF has one (Maintainer, 2026-12-09:
  // the outline was not to be found); under 375 px, with the editing
  // tools there too (seven tools and Save need 364 px), Sign makes room
  // for it and goes under More.
  const requesting = requestHref(id)
  const sign: PhoneItem = { label: 'Sign', icon: 'signature', run: () => void openNext(`/pdf/signing/sign?file=${id}`) }
  // Signing writes the file or a copy next to it: one of the two.
  const maySign = !info || info.canEdit || info.canCreate
  const signInMore = maySign && cramped && canEdit && outline.length > 0
  const phoneAfter: PhoneItem[] = [
    ...(signInMore || !maySign ? [] : [sign]),
    ...(outline.length ? [panelItem('contents')] : []),
    panelItem('pages'),
  ]
  const phoneMore: PhoneItem[] = [
    ...(undoShown ? [
      { label: 'Undo', icon: 'undo' as IconName, disabled: !canUndo, run: () => void undo() },
      { label: 'Redo', icon: 'redo' as IconName, disabled: !canRedo, run: () => void redo() },
    ] : []),
    ...(canCopy ? [{ label: 'Save as a copy', icon: 'copy' as IconName, disabled: copyOff, run: () => void saveCopy() }] : []),
    ...(signInMore ? [sign] : []),
    ...(info?.canShare ? [{ label: 'Request signatures', icon: 'signature' as IconName, run: () => void openNext(requesting) }] : []),
    ...editTools.filter((t) => t.id !== 'edit' && t.id !== 'pages' && t.id !== 'contents' && (!t.edit || canEdit)).map((t) => panelItem(t.id)),
    ...(offered('reader') ? [{ label: 'Read', icon: 'read' as IconName, run: () => void openNext(`/reader/${id}`) }] : []),
    ...(info && !inApp ? [{ label: 'Print', icon: 'print' as IconName, off: off(noPrint), run: () => void print() }] : []),
    ...(info ? [{ label: 'Download', icon: 'download' as IconName, run: () => void downloadFile() }] : []),
    ...(info && (info.signed ?? 0) > 0 ? [{ label: 'Verify signatures', icon: 'certificate' as IconName, run: () => void openNext(`/pdf/signing/verify?file=${id}`) }] : []),
  ]

  // Never opened: a link to a file that is not theirs, or not there.
  if (error && !info) return <main className="app-frame no-nav"><div className="app-content"><NoAccess what="file" error={plain(error, false, false)}><Button icon="back" onClick={back}>Back</Button></NoAccess></div></main>

  return (
    <main className={`app-frame no-nav pdf-ws mode-${mode}${phone ? ' own-pinch' : ''}${panel ? ' with-panel' : ''}${textOpen ? ' te-open' : ''}${editMode.hovering ? ' on-picture' : ''}`}>
      <div className="app-content pdf-content" inert={continuing} onFocusCapture={(e) => {
        const el = e.target
        if (el.isContentEditable && el.closest('.freeTextEditor')) textBox.current = { el, initial: contents(el) }
      }} onInputCapture={() => {
        const b = textBox.current
        if (b) setTyping(contents(b.el) !== b.initial)
      }} onBlurCapture={(e) => {
        if (textBox.current?.el === e.target) {
          textBox.current = null
          setTyping(false)
        }
      }} onKeyDown={(e) => {
        // PDF.js binds delete, movement and undo on window. Leave them
        // to the field while typing, even when a drawing is selected.
        const el = e.target
        if (!(el instanceof HTMLElement) || !(el.isContentEditable || el.matches('input, textarea, select'))) return
        if (e.key === 'Backspace' || e.key === 'Delete' || e.key.startsWith('Arrow') ||
            e.key === 'Enter' || e.key === ' ' || ((e.ctrlKey || e.metaKey) && /^[azy]$/i.test(e.key))) e.stopPropagation()
      }}>
        {drawing && <span ref={trash} hidden><Icon name="trash" /></span>}
        {/* The name and the way back. In the native app its own bar has both
            (lib/inApp), so on a phone there is no row of them at all. */}
        {!(narrow && inApp) && (
          <div className="pdf-bar">
            {!inApp && <IconButton icon="back" label={backWords} onClick={back} />}
            {!inApp && <span className="pdf-name" title={info?.name}>{info?.name ?? ''}</span>}
            {!narrow && badges}
            <span className="pdf-spacer" />
            {!narrow && info && offered('reader') && <Link onClick={follow} className="btn btn-ghost pdf-link" aria-label="Read" title="Read" href={`/reader/${id}`}><Icon name="read" size={20} /><span>Read</span></Link>}
            {!narrow && info && maySign && <Link onClick={follow} className="btn btn-ghost pdf-link" aria-label="Sign" title="Sign" href={`/pdf/signing/sign?file=${id}`}><Icon name="signature" size={20} /><span>Sign</span></Link>}
            {!narrow && info?.canShare && <Link onClick={follow} className="btn btn-ghost pdf-link pdf-request" aria-label="Request signatures" title="Request signatures" href={requesting}><Icon name="signature" size={20} /><span>Request signatures</span></Link>}
            {!narrow && saveButton}
            {!narrow && copyButton}
            {!narrow && info && !inApp && <IconButton icon="print" label="Print" disabled={!doc} onClick={() => void print()} {...off(noPrint)} />}
            {!narrow && info && <IconButton icon="download" label="Download" onClick={() => void downloadFile()} />}
            {info?.path && <SendFile id={id} chat={info.canShare} mail disabled={working} saved={() => savedFor('sending', 'Save and send')} />}
          </div>
        )}
        {narrow ? (
          <PhoneTools before={phoneBefore} annotate={phoneAnnotate} after={phoneAfter} more={phoneMore} moreExtra={pageAndZoom}
            end={<>{badges}{saveButton}</>} />
        ) : (
          <div className="pdf-tools" role="toolbar" aria-label="PDF tools">
            {tools.filter((t) => canEdit || t.id === 'select').map((t) => (
              <button key={t.id} type="button" className="pdf-tool" aria-pressed={mode === t.id} title={t.label} aria-label={t.label} onClick={() => pickTool(t.id)} {...off(no(modeKind[t.id]))}>
                <Icon name={t.icon} size={20} />
              </button>
            ))}
            <span className="pdf-sep" />
            {editTools.filter((t) => !t.edit || canEdit).map((t) => (
              <button key={t.id} type="button" className="pdf-tool" aria-pressed={panel === t.id} title={t.label} aria-label={t.label} onClick={() => void toggle(t.id)} {...off(no(panelKind[t.id]))}>
                <Icon name={t.icon} size={20} />
              </button>
            ))}
            <span className="pdf-sep" />
            {pageAndZoom}
            {undoShown && (
              <>
                <span className="pdf-sep" />
                <IconButton icon="undo" label="Undo" disabled={!canUndo} onClick={() => void undo()} />
                <IconButton icon="redo" label="Redo" disabled={!canRedo} onClick={() => void redo()} />
              </>
            )}
            {info && (info.signed ?? 0) > 0 && (
              <Link onClick={follow} className="btn btn-ghost pdf-verify" aria-label="Verify signatures" title="Verify signatures" href={`/pdf/signing/verify?file=${id}`}>
                <Icon name="certificate" size={20} /><span>{info.signed} signature{info.signed === 1 ? '' : 's'}</span>
              </Link>
            )}
          </div>
        )}
        {stamp.ui}
        {saveMenu && <RowMenu at={saveMenu} close={() => setSaveMenu(null)} actions={[{ label: 'Save as a copy', icon: 'copy', run: () => void saveCopy() }]} />}
        {/* (Not while preparing a form: its fields are being made.) */}
        {surface && panel !== 'forms' && (filling || (needs && (needs.counts.fill > 0 || needs.counts.sign > 0))) && (
          <Suspense fallback={null}>
            <FillSign key={filling ? mode : 'notice'} needs={needs ?? noFields} active={filling} manual={mode === 'marks'}
              finisher={finishFill} start={() => void setMode('fill')} leave={(saved) => void setMode('select', saved)}
              surface={surface} canEdit={canEdit} restricted={info?.restricted} dirty={dirty} save={() => save({ quiet: true })} setShapes={setFillShapes}
              edit={(ops) => edit(ops)} onDone={() => { if (!copying.current) toast('Saved') }} />
          </Suspense>
        )}
        <ErrorText error={plain(error, pending, canCopy)} />
        {/* The in-place editor's notes and questions (TextLayer), beside
            the pages rather than over their text. */}
        <div className="pdf-te-strip">
          {ruleNote && <p className="pdf-rule-note" role="alert"><Icon name="alert" size={16} /><span>{ruleNote.name}: {ruleNote.message}</span></p>}
        </div>
        <div className="pdf-stage" ref={stage}>
          <div ref={box} className="pdf-scroll" tabIndex={0} aria-label="Pages" onPointerDown={onPointerDown} onPointerMove={onPointerMove} onPointerUp={onPointerUp} onPointerCancel={() => setDrag(null)} onClick={(e) => void onClick(e)}>
            <div className="pdfViewer" />
            <Overlay viewer={surface?.viewer ?? null} shapes={all} tick={tick} />
            {mode === 'edit' && engine && surface && info && doc && box.current && (
              <Suspense fallback={null}>
                <TextLayer viewer={surface.viewer} scroll={box.current} engine={engine} id={id} etag={info.etag}
                  url={urls.content(info.path) + '&v=' + encodeURIComponent(info.etag)} phone={phone} save={saveBlock} tick={tick} finisher={finishText}
                  blocksOf={blocksOf} firstPress={firstPress} onMiss={(at, press) => void editMode.miss(at, press)}
                  onEditing={(open, changed) => {
                    setTextChanged(changed)
                    if (open === textOpenNow.current) return
                    textOpenNow.current = open
                    setTextOpen(open)
                    editMode.editing(open)
                  }} />
              </Suspense>
            )}
          </div>
          {backTo > 0 && surface && (
            <button type="button" className="pdf-back" aria-label={`Back to page ${backTo}`} onClick={() => surface.jumps.back()}>
              <Icon name="back" size={16} /><span>Back</span>
            </button>
          )}
          {/* On a phone the page number is under More; the page in view
              and the count stay on the pages' corner. */}
          {narrow && pages > 0 && <div className="pdf-pageno pdf-pagechip">{page} of {pages}</div>}
          {!doc && !error && !info?.locked && <div className="pdf-loading"><Loading /></div>}
          {info?.locked && (
            <Suspense fallback={<Loading />}>
              <Locked id={id} apply={apply} onOpen={() => void load()} />
            </Suspense>
          )}
        </div>
      </div>
      {panel && panelProps && (
        <aside className="pdf-panel" inert={continuing} aria-label={editTools.find((t) => t.id === panel)?.label}>
          <Suspense fallback={<Loading />}>
            {panel === 'contents' && <ContentsPanel {...panelProps} outline={outline} />}
            {panel === 'pages' && <PagesPanel {...panelProps} />}
            {panel === 'search' && <SearchPanel surface={panelProps.surface} onClose={panelProps.onClose} />}
            {panel === 'edit' && <EditPanel {...panelProps} />}
            {panel === 'forms' && <FormsPanel {...panelProps} />}
            {panel === 'redact' && <RedactPanel {...panelProps} />}
            {panel === 'document' && <DocumentPanel {...panelProps} />}
            {panel === 'tools' && <ToolsPanel {...panelProps} />}
          </Suspense>
        </aside>
      )}
      {comment && <TextDialog title="Comment" action="Comment"
        onClose={() => setComment(null)} onDone={async (text) => {
          if (await edit([{ op: 'note', page: comment.page, point: comment.point, text }])) setComment(null)
        }} />}
      {/* (Only over the version on screen: a save made first draws a new one.) */}
      {doc && !inApp && (
        <Suspense fallback={null}>
          <Print doc={doc} page={() => surface?.viewer.currentPageNumber ?? 1} bytes={printBytes}
            open={printing && docETag.current === info?.etag} onAsk={() => void print()} onClose={() => setPrinting(false)} />
        </Suspense>
      )}
      {question && (
        <Dialog open title={question.title} onClose={() => question.answer(false)}>
          <p>{question.message}</p>
          <div className="actions">
            <Button kind="ghost" onClick={() => question.answer(false)}>{question.no}</Button>
            <Button kind="primary" onClick={() => question.answer(true)}>{question.yes}</Button>
          </div>
        </Dialog>
      )}
    </main>
  )
}

// carry puts what a document on screen holds and has not saved (marks,
// typed values) into a version of the file the server made meanwhile
// (Recognise text, minutes after it was asked for), as a save of that
// version: opening it used to drop them. Only when that version is the
// screen's with something added, whose fields and pages are then the same
// ones; else it is refused, and the screen keeps what it holds.
async function carry(id: number, from: Doc, d: PDFDoc): Promise<PDFDoc> {
  const task = openPdf(urls.content(d.path) + '&v=' + encodeURIComponent(d.etag))
  try {
    const to = await task.promise
    const base = await to.getData()
    if (!appended(await from.getData(), base)) throw new ApiError(0, 'file_changed', 'This PDF has a new version. Your unsaved changes are only on this screen.')
    const held = (from.annotationStorage.serializable as unknown as { map?: Map<string, object> }).map
    for (const [k, v] of held ?? []) to.annotationStorage.setValue(k, v)
    const letters = typedLetters(to)
    const data = await to.saveDocument()
    const tail = appended(base, data)
    const saved = await (tail ? pdfApi.save(id, d.etag, tail, base.length, letters) : pdfApi.save(id, d.etag, data, 0, letters))
    sayMissing(saved)
    return saved
  } finally {
    void task.destroy()
  }
}

// PageBox is the page number in the toolbar (under More on a phone), as
// the manual has it: "type a page number into the box and press Enter".
// A click selects the number, so what is typed replaces it rather than
// being added to it (a click and 7 went to page 17, or nowhere); Enter or
// leaving the box goes there, Escape puts back the page in view; the box
// can be emptied while typing. Otherwise it follows the page in view.
function PageBox({ page, go }: { page: number; go: (n: number) => void }) {
  const [draft, setDraft] = useState<string | null>(null)
  // A click's own mouseup would put the caret in and undo the selection.
  const selected = useRef(false)
  const commit = () => {
    if (draft !== null && draft !== '') go(Number(draft))
    setDraft(null)
  }
  return (
    <input aria-label="Page" inputMode="numeric" enterKeyHint="go" value={draft ?? String(page)}
      onFocus={(e) => { e.currentTarget.select(); selected.current = true }}
      onMouseUp={(e) => { if (selected.current) e.preventDefault(); selected.current = false }}
      onChange={(e) => setDraft(e.target.value.replace(/\D/g, ''))}
      onKeyDown={(e) => {
        if (e.key === 'Enter') { e.preventDefault(); commit() }
        else if (e.key === 'Escape' && draft !== null) { e.stopPropagation(); setDraft(null) }
      }}
      onBlur={commit} />
  )
}

// SaveOptions are a Save's (Workspace's save): quiet, no "Saved"; ask
// false, a save on the way to something else: empty required fields are
// not asked about, and an open text block is left to its own step.
type SaveOptions = { quiet?: boolean; ask?: boolean }

// Question is what the server asked before a change, and the answer's
// callback.
type Question = { title: string; message: string; yes: string; no: string; agree: Agreed; answer: (yes: boolean) => void }

// plain says why the PDF on screen could not be saved when it is no longer
// this person's to change, or is another's version by now.
function plain(e: unknown, pending: boolean, copy: boolean): unknown {
  if ((e as { name?: string } | null)?.name === 'InvalidPDFException') return new ApiError(422, 'pdf_failed', 'This file is damaged, or not a PDF')
  if (!(e instanceof ApiError)) return e
  const why = e.status === 403 ? e.message.replace(/\.?$/, '.') : { not_found: 'You no longer have access to this PDF.',
    precondition: 'This PDF was changed since you opened it.', file_changed: 'This PDF was changed since you opened it.' }[e.code]
  if (!why) return e
  const kept = copy && (e.status === 409 || e.status === 412) ? ' Save as a copy keeps them.' : ''
  return new ApiError(e.status, e.code, why + (pending ? ` Your changes are not saved.${kept}` : ''))
}

// questions are the server's answers that are questions, by code: the
// words of the two choices and what a yes agrees to.
const questions: Record<string, Omit<Question, 'message' | 'answer'>> = {
  breaks_signatures: { title: 'Signed PDF', yes: 'Change anyway', no: 'Cancel', agree: { breakSignatures: true } },
  missing_glyphs: { title: 'Letters not in this font', yes: 'Use a similar font for them', no: 'Change the text', agree: { substitute: true } },
  block_moved: { title: 'Text changed', yes: 'Open again', no: 'Cancel', agree: {} },
}

const breaks = (e: unknown): e is ApiError => e instanceof ApiError && e.code === 'breaks_signatures'

// SearchPanel finds words with pdf.js's own search, highlighting matches.
function SearchPanel({ surface, onClose }: { surface: Surface; onClose: () => void }) {
  const [q, setQ] = useState('')
  const [count, setCount] = useState<{ current: number; total: number } | null>(null)
  useEffect(() => {
    const on = (e: { matchesCount: { current: number; total: number } }) => setCount(e.matchesCount)
    surface.bus.on('updatefindmatchescount', on)
    surface.bus.on('updatefindcontrolstate', on)
    return () => { surface.bus.off('updatefindmatchescount', on); surface.bus.off('updatefindcontrolstate', on) }
  }, [surface])
  const find = (again: boolean, previous = false) => surface.bus.dispatch('find', { source: null, type: again ? 'again' : '', query: q, caseSensitive: false, entireWord: false, highlightAll: true, findPrevious: previous, matchDiacritics: false })
  return (
    <div className="pdf-panel-body">
      <PanelHead title="Search" onClose={onClose} />
      <form onSubmit={(e) => { e.preventDefault(); find(false) }} className="pdf-row">
        <input className="pdf-input" aria-label="Find in the document" placeholder="Find" value={q} onChange={(e) => setQ(e.target.value)} autoFocus />
        <Button type="submit" kind="primary" disabled={!q}>Find</Button>
      </form>
      {count && <p className="muted">{count.total === 0 ? 'No matches' : `${count.current} of ${count.total}`}</p>}
      <div className="pdf-row">
        <Button icon="chevronUp" disabled={!count?.total} onClick={() => find(true, true)}>Previous</Button>
        <Button icon="chevronDown" disabled={!count?.total} onClick={() => find(true)}>Next</Button>
      </div>
    </div>
  )
}

// note: "Best on a computer" on phones, for a panel that edits (not
// Contents, which only goes to places).
export function PanelHead({ title, onClose, actions, note = true }: { title: string; onClose: () => void; actions?: ReactNode; note?: boolean }) {
  return (
    <header className="pdf-panel-head">
      <h2>{title}</h2>
      {note && <PhoneNote />}
      {actions && <span className="pdf-panel-acts">{actions}</span>}
      <IconButton icon="x" label="Close panel" onClick={onClose} />
    </header>
  )
}

// TextDialog asks for a line of text (a comment, added text).
export function TextDialog({ title, action, initial = '', onClose, onDone }: { title: string; action: string; initial?: string; onClose: () => void; onDone: (text: string) => Promise<void> }) {
  const [text, setText] = useState(initial)
  const [busy, setBusy] = useState(false)
  return (
    <Dialog open title={title} onClose={onClose}>
      <form className="stack" onSubmit={async (e) => { e.preventDefault(); setBusy(true); await onDone(text); setBusy(false) }}>
        <Field label="Text" value={text} onChange={(e) => setText(e.target.value)} autoFocus />
        <div className="actions">
          <Button kind="ghost" onClick={onClose}>Cancel</Button>
          <Button kind="primary" type="submit" busy={busy} disabled={!text.trim()}>{action}</Button>
        </div>
      </form>
    </Dialog>
  )
}

// ---- What a PDF's own security settings refuse ----
//
// The server reads the file's permission flags and answers, per kind of
// change (fill, sign, annotate, place, edit, form, content, pages, copy,
// print), the sentence for each one the file does not allow
// (PDFInfo.restricted; internal/pdfops permissions.go, which also holds
// the list of what each kind covers). A tool for a refused kind is
// switched off before the person does any work with it:
//
// - a button in a toolbar keeps its place, dimmed, and a press says the
//   reason (off): on a phone there is no hover to read a title by;
// - a group of controls in a panel gives way to the reason (Refused).
//
// (Here, with PanelHead, and not in a module of its own: a chunk more
// for the workspace is one more name in the first page's list of them,
// and the first page is at its ceiling.)

// Restricted is PDFInfo.restricted: the reason by kind of change.
export type Restricted = Record<string, string> | null | undefined

// A kind of change, as the server names them.
export type Kind = 'fill' | 'sign' | 'annotate' | 'place' | 'edit' | 'form' | 'content' | 'pages' | 'copy' | 'print'

// reasonFor is why the file refuses a kind of change, '' when it allows
// it (and for no kind: a tool that changes nothing).
export const reasonFor = (r: Restricted, kind: Kind | undefined): string => (kind && r?.[kind]) || ''

// off are the props that switch a button off for a reason: dimmed
// (aria-disabled, pdf.css), still focusable, and a press says why
// instead of acting. Spread after the button's own props; nothing when
// there is no reason.
export function off(reason: string) {
  if (!reason) return {}
  return {
    'aria-disabled': true as const,
    title: reason,
    onClick: (e: ReactMouseEvent) => { e.preventDefault(); e.stopPropagation(); toast(reason) },
  }
}

// Refused stands where a panel's controls would be when the file does not
// allow what they do.
export function Refused({ reason }: { reason: string }) {
  if (!reason) return null
  return <p className="pdf-refused" role="note"><Icon name="lock" size={16} /><span>{reason}</span></p>
}
