// The ink and sketch blocks inside the editor (Tiptap node views).
//
// Ink is drawn right on the page, as in OneNote: a stylus draws at any
// time; a mouse or finger draws once "Draw" is on (a finger otherwise
// scrolls, and never draws once a pen has been used). This view shows a
// drawing and loads the ink editor (ink/InkEditor.tsx: the pen,
// highlighter, eraser, lasso, undo) when the page is idle, only on pages
// the person may edit, so pages with ink open as fast as any other. A pen
// that touches the drawing before the editor is there is not lost: its
// points are kept and the editor carries the stroke on.
//
// A sketch shows as its picture; Edit opens Excalidraw over the page,
// loaded only then (it is large), so pages with sketches open as fast as
// any other.
import { useCallback, useEffect, useState, type ComponentType, type PointerEvent as RPointerEvent } from 'react'
import { NodeViewWrapper, type NodeViewProps } from '@tiptap/react'
import { on } from '../../lib/events'
import { whenIdle } from '../../lib/idle'
import { Icon } from '../../ui/icons'
import { IconButton, Loading } from '../../ui/ui'
import { readInk, type Ink } from './ink'
import { InkPaths, inkKit } from './inkpaths'
import { fileURL, resolvePath } from './napi'
import type { PageCtx } from './extensions'
import type { EditorProps, Start } from './ink/InkEditor'
import SketchEditor from './SketchLoader'
import './ink.css'

const base = (p: string) => p.split('/').pop() ?? p

// The ink editor's chunk, fetched once for every drawing on the page.
let editorChunk: Promise<ComponentType<EditorProps>> | null = null
let loadedEditor: ComponentType<EditorProps> | null = null
const loadEditor = () => (editorChunk ??= import('./ink/InkEditor').then((m) => (loadedEditor = m.default)))

// The drawings as their editors last showed them, by file. The page's
// editor makes a block's view again now and then (a co-editor's change
// through the live state replaces the document's nodes); the new view
// starts from this, with the editor at once, so a stroke drawn a moment
// before (not yet in the file) is still there and nothing is read again.
const shown = new Map<string, Ink>()

// What a drawing's editor starts with (a pen stroke under way, or Draw
// pressed), by the drawing's file. Kept outside the view: the page's
// editor may make the view again (a save, a co-editor's change) between
// the press and the editor's arrival, and the press must survive that.
const starts = new Map<string, Start>()

export function InkView({ node, extension, deleteNode, selected }: NodeViewProps) {
  const ctx = extension.options.ctx as PageCtx
  const src = String(node.attrs.src ?? '')
  const path = resolvePath(ctx.path, src)
  const [ink, setInk] = useState<Ink | null>(() => shown.get(path) ?? null)
  const [Editor, setEditor] = useState<ComponentType<EditorProps> | null>(() => loadedEditor)
  const [, setStarted] = useState(0)
  const begin = (st: Start) => {
    starts.set(path, st)
    setStarted((n) => n + 1)
    editor()
  }

  const load = useCallback(() => { void readInk(path).then(setInk) }, [path])
  useEffect(() => { if (!shown.has(path)) load() }, [path, load])
  // Someone else's save of this block, before the editor took over: draw
  // their strokes too (the editor merges them itself).
  useEffect(() => on('files', (d: { name?: string }) => { if (d.name === base(path) && !Editor) load() }), [path, load, Editor])
  const editor = useCallback(() => { void loadEditor().then((E) => setEditor(() => E)) }, [])
  // Ready the editor while the page is idle, on pages that can be edited;
  // at once when a press is waiting for it.
  useEffect(() => {
    if (!ctx.canEdit) return
    if (starts.has(path)) return editor()
    return whenIdle(editor)
  }, [ctx.canEdit, editor, path])

  // A pen on the drawing before the editor (or the drawing's file) is
  // loaded: keep its points (screen positions; the editor maps them)
  // until the editor takes them.
  const down = (e: RPointerEvent<SVGSVGElement>) => {
    if (!ctx.canEdit || e.pointerType !== 'pen') return
    e.preventDefault()
    const pen: NonNullable<Start['pen']> = { id: e.pointerId, pts: [[e.clientX, e.clientY, e.pressure]], up: false, taken: false }
    const move = (ev: PointerEvent) => {
      if (ev.pointerId !== pen.id) return
      if (pen.taken) return stop()
      for (const c of ev.getCoalescedEvents?.().length ? ev.getCoalescedEvents() : [ev]) pen.pts.push([c.clientX, c.clientY, c.pressure])
    }
    const up = (ev: PointerEvent) => {
      if (ev.pointerId !== pen.id) return
      pen.up = true
      stop()
    }
    const stop = () => {
      removeEventListener('pointermove', move)
      removeEventListener('pointerup', up)
      removeEventListener('pointercancel', up)
    }
    addEventListener('pointermove', move)
    addEventListener('pointerup', up)
    addEventListener('pointercancel', up)
    begin({ pen })
  }

  if (Editor && ink) {
    return (
      <NodeViewWrapper className={`note-ink${selected ? ' selected' : ''}`} data-ink="" contentEditable={false}>
        <Editor kit={inkKit} path={path} initial={ink} start={starts.get(path)} onStarted={() => starts.delete(path)} onShown={(i) => shown.set(path, i)} onRemove={() => deleteNode()} />
      </NodeViewWrapper>
    )
  }
  const w = ink?.w ?? 800
  const h = ink?.h ?? 280
  return (
    <NodeViewWrapper className={`note-ink${selected ? ' selected' : ''}`} data-ink="" contentEditable={false}>
      <div className="ink-ed">
        {ctx.canEdit && (
          <div className="ink-tools" role="toolbar" aria-label="Ink">
            <button type="button" className="ink-btn" aria-pressed={false} onClick={() => begin({ draw: true })}>
              <Icon name="ink" size={18} /> Draw
            </button>
            <span className="grow" />
            <IconButton icon="trash" label="Remove the drawing" onClick={() => deleteNode()} />
          </div>
        )}
        {/* Drawn at its natural size, smaller only when the column is
            narrower (ink.ts, "Coordinates"). */}
        <svg className="ink-canvas" viewBox={`0 0 ${w} ${h}`} preserveAspectRatio="xMinYMin meet" role="img" aria-label="Ink drawing"
          style={{ maxWidth: w }} data-strokes={ink?.strokes.length ?? 0} onPointerDown={down}>
          <rect width={w} height={h} fill="transparent" />
          {ink && <InkPaths strokes={ink.strokes} />}
        </svg>
        {!ink && <div className="ink-loading"><Loading /></div>}
      </div>
    </NodeViewWrapper>
  )
}


export function SketchView({ node, extension, deleteNode, selected }: NodeViewProps) {
  const ctx = extension.options.ctx as PageCtx
  const src = String(node.attrs.src ?? '')
  const path = resolvePath(ctx.path, src)
  const [open, setOpen] = useState(false)
  const [version, setVersion] = useState(0)
  // Another person's (or tab's) save of the sketch: show the new picture.
  useEffect(() => on('files', (d: { name?: string }) => { if (d.name === base(path)) setVersion((v) => v + 1) }), [path])
  return (
    <NodeViewWrapper className={`note-sketch${selected ? ' selected' : ''}`} data-sketch="" contentEditable={false}>
      <img src={`${fileURL(ctx.path, src)}&v=${version}`} alt="Sketch" draggable={false} onDoubleClick={() => ctx.canEdit && setOpen(true)} />
      {ctx.canEdit && (
        <div className="sketch-tools">
          <button type="button" className="btn" onClick={() => setOpen(true)}><Icon name="sketch" size={18} /> Edit sketch</button>
          <IconButton icon="trash" label="Remove the sketch" onClick={() => deleteNode()} />
        </div>
      )}
      {open && <SketchEditor path={path} onClose={() => { setOpen(false); setVersion((v) => v + 1) }} />}
    </NodeViewWrapper>
  )
}
