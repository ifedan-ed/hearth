// The PDF workspace (/pdf/<file id>): the document drawn by pdf.js, and
// every tool around it. Comments, highlights, drawings, text boxes,
// pictures and form values are made in the browser by pdf.js's editors and
// saved as the file's next version (Save); everything else (pages, text
// and picture edits, form fields, redaction, OCR, compression, export,
// comparison) runs on the server (internal/pdfops), which answers with
// the new version, and the document is drawn again where one was.
import { inApp } from '../../lib/inApp'
import { lazy, Suspense, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type MouseEvent as ReactMouseEvent, type ReactNode } from 'react'
import { navigate } from '../../lib/router'
import { on, onCatchUp } from '../../lib/events'
import type { ScreenProps } from '../../shell/modules'
import { Icon, type IconName } from '../../ui/icons'
import { ask, Button, Dialog, ErrorText, Field, IconButton, Loading, PhoneNote, toast } from '../../ui/ui'
import { can, download, filesApi, P, urls } from '../files/fapi'
import { parent, routeOf } from '../files/paths'
import { ApiError } from '../../api/client'
import type { Needs } from './needs'
import { pdfApi, saveMarks, type Agreed, type PDFDoc, type PDFInfo, type PDFOp, type PDFUndo } from './api'
import { Overlay, type Shape } from './Overlay'
import { MAX_SCALE, MIN_SCALE } from './scale'
import { EditorType, lockForm, makeSurface, openPdf, pageAt, visibleCentre, type Box, type Doc, type Surface } from './viewer'
import { useStamp } from './StampTool'
import type { Engine } from './textedit/engine'
import type { BlockSave } from './textedit/TextLayer'
import type { TextBlock } from './textedit/model'
import { reveal, useEditMode, type EditMode } from './EditMode'
import { PhoneTools, type PhoneItem } from './PhoneTools'
import { mark, review, ruleSet, watch, type RuleSet } from './fill'
import { onFormField } from './widgets'
import { useMedia, usePhone } from '../../lib/media'
import './pdf.css'
import { holdPage } from '../../lib/stale'
import type { PdfOutlineEntry } from '../../ui/outline/pdf'

const PagesPanel = lazy(() => import('./PagesPanel'))
const RedactPanel = lazy(() => import('./RedactPanel'))
const FormsPanel = lazy(() => import('./FormsPanel'))
const EditPanel = lazy(() => import('./EditPanel'))
const ToolsPanel = lazy(() => import('./ToolsPanel'))
const DocumentPanel = lazy(() => import('./DocumentPanel'))
const ContentsPanel = lazy(() => import('./ContentsPanel'))
const Locked = lazy(() => import('./Locked'))
// Fill & Sign: loaded only when the PDF asks for something.
const FillSign = lazy(() => import('./FillSign'))
// The in-place text editor and its engine load when text editing starts.
const TextLayer = lazy(() => import('./textedit/TextLayer').then((m) => ({ default: m.TextLayer })))
const loadEngine = () => import('./textedit/engine').then((m) => m.makeEngine())

// An undoable change: how to go back (the server's undo of that version),
// how to do it again (the same changes, with what the person agreed to
// the first time), and the version it made, which must still be the
// file's for the undo to apply. Every server edit saved as an
// incremental update is one: text edited in place, pictures moved or
// replaced, text and pictures added, pages, fields. So is a Save of
// pdf.js's marks sent as an addition to the file (writeMarks); that one
// has nothing to do again (redo is empty).
type Step = { undo: PDFUndo; redo: PDFOp[]; agreed: Agreed; after: string }

// Mode is what a click or drag on a page does. edit is the one Edit mode:
// a click on text edits it in place, on a picture selects it, on an
// empty spot adds text there (EditMode.tsx).
export type Mode =
  | 'select' | 'highlight' | 'ink' | 'freetext' // pdf.js's editors
  | 'comment' | 'stamp' | 'edit' | 'field' | 'redact' | 'crop' // the server's tools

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
  edit: (ops: PDFOp[]) => Promise<boolean>
  reload: () => void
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
]

// The kind of change each mode makes, by which the PDF's own security
// settings allow or refuse it (off and Refused, below); select makes none.
const modeKind: Partial<Record<Mode, Kind>> = {
  highlight: 'annotate', ink: 'annotate', freetext: 'annotate', comment: 'annotate', stamp: 'annotate',
  edit: 'edit', field: 'form', redact: 'content',
}
// And each panel that is for changing the file (the others also read).
const panelKind: Partial<Record<Panel, Kind>> = { edit: 'edit', forms: 'form', redact: 'content' }

export default function Workspace({ path }: ScreenProps) {
  const id = Number(path.split('/')[2])
  const [info, setInfo] = useState<PDFInfo | null>(null)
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
    if (doc) void import('../../ui/outline/pdf').then((m) => m.readOutline(doc)).then((o) => { if (live) setOutline(o) })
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
  // ?prepare=1 (Files, New, PDF form) opens Prepare form at once.
  const prepareAsked = useRef(new URLSearchParams(location.search).get('prepare') === '1')
  const [panel, setPanel] = useState<Panel | null>(prepareAsked.current ? 'forms' : null)
  const [dirty, setDirty] = useState(false)
  // (Also as it is now, for a change that runs after this render.)
  const dirtyNow = useRef(false)
  dirtyNow.current = dirty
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
  // A block is open in the text layer (on a touch screen its bar is on
  // the keyboard), and whether it has changes to save.
  const [textOpen, setTextOpen] = useState(false)
  const [textChanged, setTextChanged] = useState(false)
  const textOpenNow = useRef(false)
  // Changes to undo and redo, newest last.
  const [undos, setUndos] = useState<Step[]>([])
  const [redos, setRedos] = useState<Step[]>([])
  // Whether pdf.js's editors hold something to take back or do again (a
  // highlight, a drawing or a text box not yet saved). These are the
  // newest changes there can be (a change by the server saves them
  // first: apply), so Undo takes them back before any saved step.
  const [marksUndo, setMarksUndo] = useState(false)
  const [marksRedo, setMarksRedo] = useState(false)
  const marksNow = useRef({ undo: false, redo: false })
  marksNow.current = { undo: marksUndo, redo: marksRedo }
  const [more, setMore] = useState(false)
  const [question, setQuestion] = useState<Question | null>(null)
  const [needs, setNeeds] = useState<Needs | null>(null)
  const [fillShapes, setFillShapes] = useState<Shape[]>([])
  // The page to show first: ?page=N (a search hit's page), else the first.
  const restore = useRef(Math.max(1, Number(new URLSearchParams(location.search).get('page')) || 1))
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
    let again: { top: number; left: number } | null = null
    s.bus.on('pagechanging', (e: { pageNumber: number }) => setPage(e.pageNumber))
    s.bus.on('scalechanging', (e: { scale: number }) => { setZoom(e.scale); setTick((t) => t + 1) })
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
        again = null
        s.viewer.currentScaleValue = innerWidth < 720 ? 'page-width' : 'auto'
        s.viewer.currentPageNumber = Math.min(restore.current, s.viewer.pagesCount)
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
      const c = s.viewer.container
      c.scrollTop = a.top
      c.scrollLeft = a.left
      setTick((t) => t + 1)
    })
    s.bus.on('pagerendered', () => setTick((t) => t + 1))
    // An editor's drawing counts as a change as soon as there is
    // something to undo (pdf.js stores some only when they are finished).
    s.bus.on('editingstateschanged', (e: { details: { hasSomethingToUndo?: boolean; hasSomethingToRedo?: boolean; isEmpty?: boolean } }) => {
      if (e.details.hasSomethingToUndo || e.details.isEmpty === false) setDirty(true)
      // What its editors can take back and do again: the toolbar's Undo
      // and Redo act on these first (marksUndo, below).
      if (e.details.hasSomethingToUndo !== undefined) setMarksUndo(e.details.hasSomethingToUndo)
      if (e.details.hasSomethingToRedo !== undefined) setMarksRedo(e.details.hasSomethingToRedo)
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
      s.destroy()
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
  useEffect(() => { void load() }, [load])
  useEffect(() => {
    if (info) document.title = `${info.name} - Hearth Suite`
  }, [info?.name])
  // Where the file is and which version, asked for beside its
  // description: that one waits for the server to copy the PDF to its
  // engine and read it through (its fields, its signatures, what its
  // security allows), which on a long file took as long again as drawing
  // the first page. pdf.js starts on the file as soon as this is known;
  // the tools come with the description.
  // mayChange: the person may change the file (its tools stand in the
  // toolbar from the start, not a moment after the pages; what the PDF
  // itself refuses is known with the description and switches them off).
  const [file, setFile] = useState<{ path: string; etag: string; mayChange: boolean } | null>(null)
  useEffect(() => {
    let gone = false
    filesApi.byId(id).then((it) => { if (!gone) setFile({ path: it.path, etag: it.etag, mayChange: can(it, P.update) }) }, () => {})
    return () => { gone = true }
  }, [id])
  const described = useRef(false)
  described.current = !!info

  // What pdf.js holds that is not in the file yet (held), and the form
  // values of it carried to the next version drawn (carry).
  const docNow = useRef<Doc | null>(null)
  const carried = useRef<[string, object][]>([])
  // The version the document on screen was opened from. Between a change
  // and its version being drawn the screen still has the one before:
  // what pdf.js holds there is already in the file, or belongs to a
  // version that is no longer the file's, and is never saved from it (it
  // would be written over the change).
  const docEtag = useRef('')
  // The document, opened again whenever its version changes.
  const etag = info?.etag ?? file?.etag
  const filePath = info?.path ?? file?.path
  useEffect(() => {
    if (!etag || !filePath || !surface || info?.locked) return
    let gone = false
    const task = openPdf(urls.content(filePath) + '&v=' + encodeURIComponent(etag))
    task.promise.then(async (d) => {
      if (gone) return
      // pdf.js calls these when its editors or the form change the file.
      const store = d.annotationStorage as unknown as { onSetModified: () => void; onResetModified: () => void; setValue: (key: string, value: object) => void }
      // Form values typed but not saved, kept across an Undo or Redo
      // (apply's carry): the new version shows them, still to be saved.
      // Only those of fields this version has: a field the undo took
      // away leaves its number free for whatever is made next.
      // (They wait for the file's latest version: one drawn on the way
      // to it, when two changes came close together, leaves them.)
      let typed: [string, object][] = []
      if (etag === latest.current) {
        typed = carried.current
        carried.current = []
      }
      if (typed.length) {
        const fields = await d.getFieldObjects().catch(() => null) as Record<string, { id: string }[]> | null
        if (gone) return
        const ids = new Set(Object.values(fields ?? {}).flat().map((f) => f.id))
        typed = typed.filter(([key]) => ids.has(key))
      }
      for (const [key, value] of typed) store.setValue(key, value)
      store.onSetModified = () => setDirty(true)
      store.onResetModified = () => setDirty(false)
      surface.viewer.setDocument(d)
      ;(surface.viewer.linkService as { setDocument: (d: Doc) => void }).setDocument(d)
      docNow.current = d
      docEtag.current = etag
      setDoc(d)
      setPages(d.numPages)
      setDirty(typed.length > 0)
      setMarksUndo(false)
      setMarksRedo(false)
    }, (e: { name?: string }) => {
      // A PDF with a password, met before its description: that says so
      // (Locked asks for the password).
      if (gone || (!described.current && e?.name === 'PasswordException')) return
      setError(e)
    })
    return () => {
      gone = true
      void task.destroy()
    }
  }, [etag, filePath, info?.locked, surface])

  // A tool chosen in the moment before the description came, which the
  // PDF's own security settings turn out to refuse, is put down again.
  useEffect(() => {
    if (!info?.restricted) return
    if (reasonFor(info.restricted, modeKind[mode])) void setMode('select')
    if (panel && reasonFor(info.restricted, panelKind[panel])) setPanel(null)
  }, [info?.restricted])

  // A form the PDF's own security settings do not allow filling is shown,
  // not typed into: its inputs are switched off as pdf.js draws them.
  const noFill = !!reasonFor(info?.restricted, 'fill')
  useEffect(() => (surface && noFill ? lockForm(surface) : undefined), [surface, noFill])

  // The form's rules (fill.ts): read once the document is on screen and
  // again for each version, only for a PDF with fields; the filler then
  // keeps to them, and a field's fault is said in the strip.
  const [rules, setRules] = useState<RuleSet>(new Map())
  const rulesNow = useRef(rules)
  rulesNow.current = rules
  const [ruleNote, setRuleNote] = useState<{ name: string; message: string } | null>(null)
  useEffect(() => {
    setRuleNote(null)
    if (!doc || !info?.fields) { setRules(new Map()); return }
    let gone = false
    pdfApi.fields(id).then((r) => { if (!gone) setRules(ruleSet(r.fields as unknown as Parameters<typeof ruleSet>[0])) }, () => {})
    return () => { gone = true }
  }, [doc, info?.fields])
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
    const off = on('notification', (n: { kind?: string; link?: string; subject?: string }) => {
      if (n.link !== `/pdf/${id}`) return
      setRecognising(false)
      setOcrNote(n.subject ?? '')
      // The new version is drawn as a change's is (apply: in the queue
      // of changes, at the zoom and scroll it was left at). The current
      // apply: this handler outlives the render that made it.
      void applyNow.current(() => pdfApi.open(id))
    })
    const offCatch = onCatchUp(() => { if (recognisingNow.current) void load() })
    return () => { off(); offCatch() }
  }, [id, load])
  const recognisingNow = useRef(false)
  recognisingNow.current = recognising
  const applyNow = useRef<(fn: (etag: string, agreed: Agreed) => Promise<PDFDoc>) => Promise<boolean>>(async () => false)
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
  const setMode = async (m: Mode): Promise<boolean> => {
    // A mode the PDF's own security settings refuse is never entered,
    // whichever way it was asked for (a button, a panel, a key).
    const refused = reasonFor(info?.restricted, modeKind[m])
    if (refused) { toast(refused); return false }
    if (mode === 'edit' && m !== 'edit') {
      if (finishText.current && !(await finishText.current())) return false
      await editMode.commitText()
      setPanel((p) => (p === 'edit' ? null : p))
    }
    setModeState(m)
    if (m === 'edit' && !engine) void loadEngine().then(setEngine)
    setDrawn(null)
    if (!surface) return true
    const editor = editorOf[m] ?? EditorType.NONE
    if ((surface.viewer.annotationEditorMode as unknown as number) !== editor) surface.viewer.annotationEditorMode = { mode: editor }
    return true
  }

  // apply runs a server change, then draws the new version where the
  // person was. Changes run one after another, each with the version the
  // one before it made (latest, not the version this render saw): a
  // second click while the page redrew used to send the old version and
  // be refused with "The file changed meanwhile".
  const latest = useRef<string | undefined>(undefined)
  if (info && latest.current === undefined) latest.current = info.etag
  useEffect(() => { if (info?.etag) latest.current = info.etag }, [info?.etag])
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
  // The new version is drawn from the file, so what pdf.js still holds
  // (held) would be gone with the old one: a highlight made and not yet
  // saved was lost to the next comment, turned page or edited paragraph.
  // Its marks are written into the file first (writeMarks), as Save
  // would. Form values typed are not saved for anyone (Prepare form's
  // Preview tries a form without writing into it): they are taken along
  // to the new version, still to be saved, when that version's fields
  // are the same objects: a change added to the file (it comes with its
  // way back), or one that goes back to bytes the file began with (same:
  // an Undo, whose answer carries no way back).
  const apply = (fn: (etag: string, agreed: Agreed) => Promise<PDFDoc>, refuse?: (e: ApiError) => boolean, agreed: Agreed = {}, same = false): Promise<boolean> => {
    // run is one try; a yes to the server's question tries again in the
    // same turn of the queue (a new turn would wait for this one).
    const run = async (agreed: Agreed): Promise<boolean> => {
      if (!info || !latest.current) return false
      // The version the marks were saved as on the way, not drawn: the
      // change's own version is drawn in its place, or this one (drawMarks)
      // when the change is not made after all.
      let marks: PDFDoc | null = null
      // (While the screen still has the version before the last change,
      // the values on their way to that change's version stay as they
      // are: waiting.)
      const waiting = docEtag.current !== latest.current
      let typed: [string, object][] = waiting ? carried.current : []
      if (dirtyNow.current && !waiting) {
        const h = held()
        typed = h.values
        if (h.marks && !(marks = await writeMarks(true, false, false, typed))) return false
      }
      const drawMarks = () => {
        if (!marks) return
        const m = marks
        carried.current = typed
        keepView()
        setInfo((cur) => (cur ? { ...cur, ...m } : cur))
      }
      setBusy(true)
      try {
        const sent = latest.current
        const d = await fn(sent, agreed)
        latest.current = d.etag
        const n = ++changes.current
        // (A change that changed nothing answers with the version sent.)
        carried.current = d.undo || same || d.etag === sent ? typed : []
        keepView()
        setInfo((cur) => (cur ? { ...cur, ...d } : cur))
        // The full description, unless another change came first.
        void pdfApi.open(id).then((fresh) => { if (n === changes.current) setInfo(fresh) }, () => {})
        return true
      } catch (e) {
        if (e instanceof ApiError && refuse?.(e)) { drawMarks(); return false }
        const more = e instanceof ApiError ? questions[e.code] : undefined
        if (!more) {
          setError(e)
          drawMarks()
          return false
        }
        setBusy(false)
        const yes = await new Promise<boolean>((resolve) => setQuestion({
          ...more, message: (e as ApiError).message, answer: (y) => { setQuestion(null); resolve(y) },
        }))
        const made = yes ? await run({ ...agreed, ...more.agree }) : false
        if (!made) drawMarks()
        return made
      } finally {
        setBusy(false)
      }
    }
    const next = queue.current.then(() => run(agreed), () => run(agreed))
    queue.current = next
    return next
  }
  applyNow.current = apply
  // change runs server edits as one undo step: the server answers an
  // edit saved as an incremental update with the way back (undo); one it
  // had to write in full ends what can be undone (an undo writes back
  // the bytes before an edit, which would drop it). redo: the step is
  // being done again, so what can be redone stays. refuse is apply's.
  const change = async (ops: PDFOp[], o: { redo?: boolean; agreed?: Agreed; refuse?: (e: ApiError) => boolean } = {}): Promise<boolean> => {
    let made: { d: PDFDoc; agreed: Agreed; sent: string } | null = null
    const ok = await apply(async (etag, agreed) => {
      const d = await pdfApi.edit(id, etag, ops, agreed)
      made = { d, agreed, sent: etag }
      return d
    }, o.refuse, o.agreed)
    const m = made as { d: PDFDoc; agreed: Agreed; sent: string } | null
    // (A change that changed nothing made no version: no step, and the
    // steps there are stay.)
    if (ok && m && m.d.etag !== m.sent) {
      const { d, agreed } = m
      setUndos((u) => (d.undo ? [...u, { undo: d.undo, redo: ops, agreed, after: d.etag }] : []))
      if (!o.redo) setRedos([])
    }
    return ok
  }
  const edit = (ops: PDFOp[]) => change(ops)

  // saveBlock saves a block from the in-place editor as one undo step.
  // A rewrite the server refused because it would move other text
  // (layout_changed: nothing was saved) comes back as its message, which
  // the editor shows at the block.
  const saveBlock = async (op: BlockSave): Promise<boolean | string> => {
    let refused = ''
    const ok = await change([op as PDFOp], { refuse: (e) => (e.code === 'layout_changed' ? ((refused = e.message || 'Not saved'), true) : false) })
    return refused || ok
  }
  // undo takes back the last change. The newest there can be is one not
  // saved yet: new text not yet added, then what pdf.js's editors hold (a
  // highlight, a drawing, a text box: its own undo). Otherwise the last
  // saved step: back to the version before it, byte for byte.
  const undo = async () => {
    if (editMode.newText) { editMode.setNewText(null); return }
    if (marksNow.current.undo) { surface?.bus.dispatch('editingaction', { source: null, name: 'undo' }); return }
    const s = undos[undos.length - 1]
    if (!s || latest.current !== s.after) return
    // Marks pdf.js holds and cannot take back itself are never dropped by
    // going back under them: they are saved, and that is the last change.
    if (dirtyNow.current && held().marks) { await writeMarks(true, false); return }
    editMode.clear()
    let back = ''
    if (await apply(async (etag) => { const d = await pdfApi.undo(id, etag, s.undo); back = d.etag; return d }, undefined, {}, true)) {
      // The file is now byte for byte the version the step before made,
      // under a new version tag: that step's undo applies to it (a second
      // Undo was refused before, as the tags differed).
      setUndos((u) => {
        const rest = u.slice(0, -1)
        if (rest.length && back) rest[rest.length - 1] = { ...rest[rest.length - 1], after: back }
        return rest
      })
      // (Saved marks cannot be made again: no Redo for them.)
      setRedos((r) => (s.redo.length ? [...r, s] : r))
    }
  }
  // redo does again what Undo took back last: a mark of pdf.js's
  // editors first (it was the last undone), else the last saved step.
  const redo = async () => {
    if (marksNow.current.redo) { surface?.bus.dispatch('editingaction', { source: null, name: 'redo' }); return }
    const s = redos[redos.length - 1]
    if (!s || editMode.newText) return
    editMode.clear()
    setRedos((r) => r.slice(0, -1))
    let refused = ''
    const done = await change(s.redo, { redo: true, agreed: s.agreed, refuse: (e) => (e.code === 'layout_changed' ? ((refused = e.message || 'Not saved'), true) : false) })
    // Not redone: the step stays to try again, and a refusal is said (no
    // block is open to say it at).
    if (!done) {
      setRedos((r) => [...r, s])
      if (refused) setError(new Error(refused))
    }
  }
  // The platform's undo keys, when no field has the focus (a field's own
  // undo comes first).
  useEffect(() => {
    const key = (e: KeyboardEvent) => {
      const mod = /Mac|iPhone|iPad/.test(navigator.platform) ? e.metaKey : e.ctrlKey
      const t = e.target as HTMLElement | null
      if (!mod || t?.closest('input, textarea, [contenteditable="true"]')) return
      const k = e.key.toLowerCase()
      const back = k === 'z' && !e.shiftKey, again = (k === 'z' && e.shiftKey) || k === 'y'
      // While one of pdf.js's editors is the tool, its own keys take back
      // and redo its marks (it listens on the window too): a second undo
      // from here took the saved step before the mark as well, and the
      // file drawn anew dropped every other mark not yet saved.
      const theirs = editorOf[modeNow.current] !== undefined
      if (theirs && ((back && marksNow.current.undo) || (again && marksNow.current.redo))) return
      if (back) { e.preventDefault(); void undo() }
      if (again) { e.preventDefault(); void redo() }
    }
    addEventListener('keydown', key)
    return () => removeEventListener('keydown', key)
  })

  // held is what pdf.js holds that the file has not got: marks (its
  // editors' highlights, drawings and text boxes) and form values typed
  // into the fields, by the fields' ids.
  const held = () => {
    const out = { marks: false, values: [] as [string, object][] }
    const d = docNow.current
    if (!d || docEtag.current !== latest.current) return out
    for (const [key, v] of d.annotationStorage as unknown as Iterable<[string, { serialize?: () => unknown }]>) {
      if (typeof v.serialize === 'function') out.marks ||= !!v.serialize()
      else out.values.push([key, { ...v }])
    }
    return out
  }
  // writeMarks is Save's own step: what pdf.js's editors and the form
  // hold, written into the file as its next version. False: not saved (a
  // value its field's rules refuse, a no to the question, an error).
  // asks: empty required fields are asked about first (Save does; a
  // change that only saves the marks on its way does not).
  // quiet: no toast (Fill & Sign says Saved once, after its own change).
  // draw: the saved version is drawn (not when a change follows at once
  // and draws its own: apply). It answers the version saved, or null.
  // without: the typed form values, left out of this save (a change's
  // own save of the marks: apply takes the values along instead).
  const writeMarks = async (quiet: boolean, asks: boolean, draw = true, without: [string, object][] = []): Promise<PDFDoc | null> => {
    const doc = docNow.current
    if (!doc || !latest.current || docEtag.current !== latest.current) return null
    const store = doc.annotationStorage as unknown as { remove: (key: string) => void; setValue: (key: string, value: object) => void }
    for (const [key] of without) store.remove(key)
    // The form's rules first: a wrong value is not saved (the first is
    // shown and taken to), empty required fields are asked about.
    const rules = rulesNow.current
    if (rules.size && !without.length) {
      const root = box.current
      const r = await review(doc, rules, root)
      if (r.wrong.length) {
        const first = r.wrong[0]
        if (root) for (const f of r.wrong) mark(root, f.name, f.message)
        setRuleNote({ name: first.name, message: first.message })
        surface?.viewer.scrollPageIntoView({ pageNumber: first.page })
        requestAnimationFrame(() => root?.querySelector<HTMLElement>(`.annotationLayer [name="${CSS.escape(first.name)}"]`)?.focus())
        toast(r.wrong.length === 1 ? 'Not saved: 1 field to correct' : `Not saved: ${r.wrong.length} fields to correct`)
        return null
      }
      if (asks && r.missing.length) {
        const n = r.missing.length
        const names = r.missing.slice(0, 3).map((f) => f.name).join(', ') + (n > 3 ? ', …' : '')
        if (!(await ask(`${n === 1 ? '1 required field is' : `${n} required fields are`} empty: ${names}. Save anyway?`, 'Save', false))) return null
      }
    }
    setSaving(true)
    try {
      const data = await doc.saveDocument()
      // (The file's length as pdf.js opened it: it appends to that.)
      const base = (await doc.getDownloadInfo()).length
      const d = await saveMarks(id, latest.current, data, base)
      latest.current = d.etag
      dirtyNow.current = false
      // Saved as an addition to the file, it is a step Undo takes back
      // like any other (not one Redo can make again: its marks were
      // pdf.js's, gone with the version they were drawn on). Sent whole,
      // nothing before it can be undone.
      const back = d.undo
      setUndos((u) => (back ? [...u, { undo: back, redo: [], agreed: {}, after: d.etag }] : []))
      setRedos([])
      if (draw) {
        keepView()
        setInfo((cur) => (cur ? { ...cur, ...d } : cur))
      }
      if (!quiet) toast('Saved')
      return d
    } catch (e) {
      // Not saved: the values left out are pdf.js's again.
      for (const [key, value] of without) store.setValue(key, value)
      setError(e)
      return null
    } finally {
      setSaving(false)
    }
  }
  // Save: a block open with changes first (its own server step, which
  // saves the marks on its way), then what pdf.js holds.
  const save = async (quiet = false): Promise<void> => {
    if (!doc || !info) return
    if (textChanged && finishText.current && !(await finishText.current())) return
    if (!dirtyNow.current) return
    await writeMarks(quiet, true)
  }
  // Leaving with unsaved changes asks first.
  useEffect(() => (dirty ? holdPage(() => true, true) : undefined), [dirty])

  // Clicks and drags on pages, for the server's tools.
  const onPointerDown = (e: React.PointerEvent) => {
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

  // Two fingers on a touch screen, and on a computer Ctrl (Cmd on a Mac)
  // with the wheel or a trackpad's pinch, zoom the pages (pinch.ts), not
  // the whole of Hearth around them, which is what the browser does with
  // them when nobody takes them (the manual had the keys; only touch
  // screens had the code). In every mode but the two that draw boxes
  // with a finger (redact, field), whose touches stay theirs as before.
  const modeNow = useRef(mode)
  modeNow.current = mode
  // (Its code is fetched as the pages come, not with this screen's.)
  useEffect(() => {
    const sc = box.current
    if (!surface || !sc) return
    let stop: (() => void) | null = null
    let gone = false
    void import('./pinch').then(({ attachPinch }) => {
      if (!gone) stop = attachPinch(surface.viewer, sc, () => !phone || (modeNow.current !== 'redact' && modeNow.current !== 'field'))
    })
    return () => {
      gone = true
      stop?.()
    }
  }, [surface, phone])

  // The shapes: the panel's own, Fill & Sign's, the Edit mode's selected
  // picture and new text, and the box being dragged. (Text is edited in
  // place: TextLayer.)
  const all: Shape[] = [...shapes, ...fillShapes, ...editMode.shapes, ...stamp.shapes]
  if (drag) all.push({ key: 'drag', page: drag.page, box: drag.box, kind: 'draft' })
  // (A new field's box is the Forms panel's own shape: it sizes a click.)
  if (drawn && mode === 'crop') all.push({ key: 'drawn', page: drawn.page, box: drawn.box, kind: 'draft' })

  // back: a return (lib/router), so the folder comes back where it was left.
  const back = () => navigate(info ? routeOf(parent(info.path)) : '/files', false, true)
  const go = (n: number) => { if (surface && n >= 1 && n <= pages) surface.viewer.currentPageNumber = n }
  const zoomBy = (f: number) => { if (surface) surface.viewer.currentScale = Math.min(MAX_SCALE, Math.max(MIN_SCALE, surface.viewer.currentScale * f)) }
  const canEdit = info ? info.canEdit && info.editable : !!file?.mayChange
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
    const ok = await apply(fn)
    if (ok) { setUndos([]); setRedos([]) }
    return ok
  }
  const panelProps = info && doc && surface
    ? { info, doc, surface, page, mode, setMode, apply: panelApply, edit, reload: () => void load(), setShapes, drawn, editMode, phone, find: prepareAsked.current,
      ocr: { recognising, note: ocrNote, run: (force: boolean) => recognise(force) },
      onClose: () => { prepareAsked.current = false; setPanel(null); setShapes([]); void setMode('select') } }
    : null

  const editTools: { id: Panel; icon: IconName; label: string; edit?: boolean }[] = [
    ...(outline.length ? [{ id: 'contents' as Panel, icon: 'toc' as IconName, label: 'Contents' }] : []),
    { id: 'pages', icon: 'pages', label: 'Pages' },
    { id: 'search', icon: 'search', label: 'Search' },
    { id: 'edit', icon: 'editText', label: 'Edit text and pictures', edit: true },
    { id: 'forms', icon: 'formField', label: 'Prepare form', edit: true },
    { id: 'redact', icon: 'redact', label: 'Redact' },
    { id: 'document', icon: 'info', label: 'Document' },
    { id: 'tools', icon: 'more', label: 'More tools' },
  ]

  // A drawing tool chosen again (Stamp) starts over; any other is the mode.
  const pickTool = (m: Mode) => { if (m === 'stamp' && mode === 'stamp') stamp.reset(); else void setMode(m) }
  // Undo and Redo: a mark pdf.js's editors hold, or a saved step.
  const canUndo = marksUndo || (undos.length > 0 && undos[undos.length - 1].after === info?.etag && !busy)
  const canRedo = marksRedo || (redos.length > 0 && !busy)
  const hasSteps = undos.length > 0 || redos.length > 0 || marksUndo || marksRedo
  // Save is on when there is something to save: what pdf.js's editors and
  // the form hold, or a text block open with changes (Save saves it).
  // (Save is its icon alone under 390 px, and under 450 px when Contents
  // is in the phone's row too: its word would push the row off the screen.)
  const saveButton = canEdit && (narrow && (tiny || (!roomy && outline.length > 0))
    ? <button type="button" className="pdf-tool pdf-save-icon" aria-label="Save" title="Save" aria-busy={saving || busy} disabled={(!dirty && !textChanged) || saving || busy} onClick={() => void save()}><Icon name="save" size={20} /></button>
    : <Button kind="primary" icon="save" className="pdf-save" busy={saving || (narrow && busy)} disabled={!dirty && !textChanged} aria-label="Save" onClick={() => void save()}>Save</Button>
  )
  const badges = (
    <>
      {/* Why, on a press: a touch screen has no hover to read a title by. */}
      {info && (!info.canEdit || !info.editable) && (
        <button type="button" className="pdf-badge-why" title={readOnlyWhy(info)} onClick={() => toast(readOnlyWhy(info))}><span className="pdf-badge">Read only</span></button>
      )}
      {busy && !narrow && <span className="pdf-badge">Working…</span>}
    </>
  )
  const pageAndZoom = (
    <>
      <div className="pdf-pageno">
        <PageBox page={page} pages={pages} go={go} />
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
  const sign: PhoneItem = { label: 'Sign', icon: 'signature', run: () => navigate(`/pdf/signing/sign?file=${id}`) }
  const signInMore = cramped && canEdit && outline.length > 0
  const phoneAfter: PhoneItem[] = [
    ...(signInMore ? [] : [sign]),
    ...(outline.length ? [panelItem('contents')] : []),
    panelItem('pages'),
  ]
  const phoneMore: PhoneItem[] = [
    ...(canEdit && hasSteps ? [
      { label: 'Undo', icon: 'undo' as IconName, disabled: !canUndo, run: () => void undo() },
      { label: 'Redo', icon: 'redo' as IconName, disabled: !canRedo, run: () => void redo() },
    ] : []),
    ...(signInMore ? [sign] : []),
    ...editTools.filter((t) => t.id !== 'edit' && t.id !== 'pages' && t.id !== 'contents' && (!t.edit || canEdit)).map((t) => panelItem(t.id)),
    { label: 'Read', icon: 'read', run: () => navigate(`/reader/${id}`) },
    ...(filePath ? [{ label: 'Download', icon: 'download' as IconName, run: () => download(urls.content(filePath, true)) }] : []),
    ...(info && (info.signed ?? 0) > 0 ? [
      { label: 'Verify signatures', icon: 'certificate' as IconName, run: () => navigate(`/pdf/signing/verify?file=${id}`) },
      { label: 'Request signatures', icon: 'signature' as IconName, run: () => navigate(`/pdf/signing/new?file=${id}`) },
    ] : []),
  ]

  return (
    <main className={`app-frame no-nav pdf-ws mode-${mode}${phone ? ' own-pinch' : ''}${panel ? ' with-panel' : ''}${textOpen ? ' te-open' : ''}${editMode.hovering ? ' on-picture' : ''}`}>
      <div className="app-content pdf-content">
        {/* The name and the way back. In the native app its own bar has both
            (lib/inApp), so on a phone there is no row of them at all. */}
        {!(narrow && inApp) && (
          <div className="pdf-bar">
            {!inApp && <IconButton icon="back" label="Back to files" onClick={back} />}
            {!inApp && <span className="pdf-name" title={info?.name}>{info?.name ?? ''}</span>}
            {!narrow && badges}
            <span className="pdf-spacer" />
            {!narrow && filePath && <a className="btn btn-ghost pdf-link" aria-label="Read" title="Read" href={`/reader/${id}`} onClick={(e) => { e.preventDefault(); navigate(`/reader/${id}`) }}><Icon name="read" size={20} /><span>Read</span></a>}
            {!narrow && filePath && <a className="btn btn-ghost pdf-link" aria-label="Sign" title="Sign" href={`/pdf/signing/sign?file=${id}`} onClick={(e) => { e.preventDefault(); navigate(`/pdf/signing/sign?file=${id}`) }}><Icon name="signature" size={20} /><span>Sign</span></a>}
            {!narrow && saveButton}
            {!narrow && filePath && <IconButton icon="download" label="Download" onClick={() => download(urls.content(filePath, true))} />}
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
            {canEdit && hasSteps && (
              <>
                <span className="pdf-sep" />
                <IconButton icon="undo" label="Undo" disabled={!canUndo} onClick={() => void undo()} />
                <IconButton icon="redo" label="Redo" disabled={!canRedo} onClick={() => void redo()} />
              </>
            )}
            {info && (info.signed ?? 0) > 0 && (
              <button type="button" className="btn btn-ghost pdf-verify" aria-label="Signatures" onClick={() => setMore(!more)} aria-expanded={more}>
                <Icon name="certificate" size={20} /><span>{info.signed} signature{info.signed === 1 ? '' : 's'}</span>
              </button>
            )}
            {more && info && (
              <div className="pdf-menu" role="menu">
                <button role="menuitem" onClick={() => navigate(`/pdf/signing/verify?file=${id}`)}>Verify signatures</button>
                <button role="menuitem" onClick={() => navigate(`/pdf/signing/new?file=${id}`)}>Request signatures</button>
              </div>
            )}
          </div>
        )}
        {stamp.ui}
        {/* (Not while preparing a form: its fields are being made.) */}
        {needs && surface && panel !== 'forms' && (needs.counts.fill > 0 || needs.counts.sign > 0) && (
          <Suspense fallback={null}>
            <FillSign needs={needs} surface={surface} canEdit={canEdit} restricted={info?.restricted} dirty={dirty} save={() => save(true)} setShapes={setFillShapes}
              edit={(ops) => edit(ops)} onDone={() => toast('Saved')} />
          </Suspense>
        )}
        <ErrorText error={error} />
        {/* The in-place editor's notes and questions (TextLayer), beside
            the pages rather than over their text. */}
        <div className="pdf-te-strip">
          {ruleNote && <p className="pdf-rule-note" role="alert"><Icon name="alert" size={16} /><span>{ruleNote.name}: {ruleNote.message}</span></p>}
        </div>
        <div className="pdf-stage" ref={stage}>
          <div ref={box} className="pdf-scroll" tabIndex={0} aria-label="Pages" onPointerDown={onPointerDown} onPointerMove={onPointerMove} onPointerUp={onPointerUp} onClick={(e) => void onClick(e)}>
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
        <aside className="pdf-panel" aria-label={editTools.find((t) => t.id === panel)?.label}>
          <Suspense fallback={<Loading />}>
            {panel === 'contents' && <ContentsPanel {...panelProps} outline={outline} />}
            {panel === 'pages' && <PagesPanel {...panelProps} />}
            {panel === 'search' && <SearchPanel id={id} surface={panelProps.surface} onClose={panelProps.onClose} />}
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

// PageBox is the page number, to read and to type. While it has the
// focus it holds what is typed (the page in view came back into it at
// every key before: a click into "5" and "30" typed asked for page 530,
// and Backspace could not empty it); it is picked whole on focus, so
// typing replaces it, and each number typed that is a page goes there.
// Enter or leaving it shows the page in view again.
function PageBox({ page, pages, go }: { page: number; pages: number; go: (n: number) => void }) {
  const [typed, setTyped] = useState<string | null>(null)
  return (
    <input aria-label="Page" inputMode="numeric" value={typed ?? page}
      onFocus={(e) => e.currentTarget.select()}
      // (A press's own caret comes after the focus and would unpick it.)
      onClick={(e) => { if (typed === null) e.currentTarget.select() }}
      onChange={(e) => {
        const v = e.target.value.replace(/\D/g, '')
        setTyped(v)
        const n = Number(v)
        if (n >= 1 && n <= pages) go(n)
      }}
      onBlur={() => setTyped(null)}
      onKeyDown={(e) => { if (e.key === 'Enter') e.currentTarget.blur() }} />
  )
}

// readOnlyWhy is why a PDF can only be read: the engine's reason (a
// dynamic form, a file it cannot write), else the person's rights, in
// the words the server refuses a change with.
const readOnlyWhy = (info: PDFInfo) => info.readOnlyReason || 'You can only read this file'

// Question is what the server asked before a change, and the answer's
// callback.
type Question = { title: string; message: string; yes: string; no: string; agree: Agreed; answer: (yes: boolean) => void }

// questions are the server's answers that are questions, by code: the
// words of the two choices and what a yes agrees to.
const questions: Record<string, Omit<Question, 'message' | 'answer'>> = {
  breaks_signatures: { title: 'Signed PDF', yes: 'Change anyway', no: 'Cancel', agree: { breakSignatures: true } },
  missing_glyphs: { title: 'Letters not in this font', yes: 'Use a similar font for them', no: 'Change the text', agree: { substitute: true } },
  block_moved: { title: 'Text changed', yes: 'Open again', no: 'Cancel', agree: {} },
}

// SearchPanel finds words with pdf.js's own search, highlighting matches.
//
// pdf.js reads every page's text to search it, one after the other: in a
// book of 4,500 pages a word on the last page was marked only when all
// had been read. The content index has read the file long before (the
// reader's Find answers from it in a few milliseconds), so it is asked
// which pages have the words, and pdf.js reads those first (hearthFirst:
// web/scripts/pdfjs-page-patches.mjs) and the view goes to the first of
// them. What is found, marked and counted is still pdf.js's own search
// over the whole file; a file the index has not read is searched as
// before.
function SearchPanel({ id, surface, onClose }: { id: number; surface: Surface; onClose: () => void }) {
  const [q, setQ] = useState('')
  const [count, setCount] = useState<{ current: number; total: number } | null>(null)
  const total = useRef(0)
  // Still reading the pages (pdf.js's state 3, pending): "No matches" is
  // said only once every page has been read without one (it stood there
  // from the first moment, for as long as a long file took to read).
  const [reading, setReading] = useState(false)
  useEffect(() => {
    const on = (e: { state?: number; matchesCount: { current: number; total: number } }) => {
      total.current = e.matchesCount.total
      setCount(e.matchesCount)
      if (e.state !== undefined) setReading(e.state === 3)
    }
    surface.bus.on('updatefindmatchescount', on)
    surface.bus.on('updatefindcontrolstate', on)
    return () => { surface.bus.off('updatefindmatchescount', on); surface.bus.off('updatefindcontrolstate', on) }
  }, [surface])
  const find = (again: boolean, previous = false) => surface.bus.dispatch('find', { source: null, type: again ? 'again' : '', query: q, caseSensitive: false, entireWord: false, highlightAll: true, findPrevious: previous, matchDiacritics: false })
  // first: the pages the index names, in the order pdf.js looks (from
  // the page in view on, then round to the ones before it).
  const asked = useRef(0)
  const first = (words: string) => {
    const n = ++asked.current
    const from = surface.viewer.currentPageNumber
    total.current = 0
    pdfApi.where(id, words).then((s) => {
      if (n !== asked.current || s.state !== 'ready') return
      const after = (p: number) => (p >= from ? p - from : p - from + surface.viewer.pagesCount)
      const pages = [...new Set(s.found.map((f) => f.page ?? 0).filter((p) => p >= 1))].sort((a, b) => after(a) - after(b))
      if (!pages.length) return
      ;(surface.find as unknown as { hearthFirst?: number[] }).hearthFirst = pages.map((p) => p - 1)
      // Nothing found yet by pdf.js itself: on to the first of them.
      if (!total.current && pages[0] !== from) surface.viewer.currentPageNumber = pages[0]
    }, () => {})
  }
  return (
    <div className="pdf-panel-body">
      <PanelHead title="Search" onClose={onClose} />
      <form onSubmit={(e) => { e.preventDefault(); first(q.trim()); find(false) }} className="pdf-row">
        <input className="pdf-input" aria-label="Find in the document" placeholder="Find" value={q} onChange={(e) => setQ(e.target.value)} autoFocus />
        <Button type="submit" kind="primary" disabled={!q}>Find</Button>
      </form>
      {count && <p className="muted" role="status">{count.total === 0 ? (reading ? 'Searching' : 'No matches') : `${count.current} of ${count.total}`}</p>}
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
