// The ink and sketch blocks inside the editor (Tiptap node views).
//
// Ink is drawn right on the page, as in OneNote: a stylus draws at any
// time; a mouse or finger draws once "Draw" is on (a finger otherwise
// scrolls). Strokes keep the pen's pressure. Each block is its own file,
// saved half a second after the pen lifts, merged with strokes others
// drew meanwhile; another person's strokes appear when their save lands
// (the files event).
//
// A sketch shows as its picture; Edit opens Excalidraw over the page,
// loaded only then (it is large), so pages with sketches open as fast as
// any other.
import { useCallback, useEffect, useMemo, useRef, useState, type PointerEvent as RPointerEvent } from 'react'
import { NodeViewWrapper, type NodeViewProps } from '@tiptap/react'
import { on } from '../../lib/events'
import { Icon } from '../../ui/icons'
import { IconButton, Loading, toast } from '../../ui/ui'
import { erasedBy, inkColors, outline, readInk, simulated, strokeID, toInk, writeInk, type Ink, type Stroke } from './ink'
import { fileURL, resolvePath } from './napi'
import type { PageCtx } from './extensions'
import SketchEditor from './SketchLoader'

type Tool = 'pen' | 'highlighter' | 'eraser'

const base = (p: string) => p.split('/').pop() ?? p

export function InkView({ node, extension, deleteNode, selected }: NodeViewProps) {
  const ctx = extension.options.ctx as PageCtx
  const src = String(node.attrs.src ?? '')
  const path = resolvePath(ctx.path, src)
  const [ink, setInk] = useState<Ink | null>(null)
  const [drawing, setDrawing] = useState(false)
  const [tool, setTool] = useState<Tool>('pen')
  const [color, setColor] = useState(inkColors[0])
  // The stroke being drawn: kept in a ref (pointer events can come faster
  // than React draws, and each must see the last), mirrored in state to
  // draw it.
  const liveRef = useRef<Stroke | null>(null)
  const [live, setLiveState] = useState<Stroke | null>(null)
  const setLive = (s: Stroke | null) => {
    liveRef.current = s
    setLiveState(s)
  }
  const inkRef = useRef<Ink | null>(null)
  inkRef.current = ink
  const erased = useRef(new Set<string>())
  const saving = useRef<ReturnType<typeof setTimeout> | null>(null)
  const dirty = useRef(false)
  const svg = useRef<SVGSVGElement>(null)

  const load = useCallback(() => {
    void readInk(path).then((i) => { if (!dirty.current) setInk(i) })
  }, [path])
  useEffect(load, [load])
  // Someone else's save of this block: draw their strokes too.
  useEffect(() => on('files', (d: { name?: string }) => { if (d.name === base(path) && !dirty.current) load() }), [path, load])

  const save = useCallback(() => {
    if (saving.current) clearTimeout(saving.current)
    saving.current = setTimeout(() => {
      const mine = inkRef.current
      if (!mine) return
      const gone = new Set(erased.current)
      void writeInk(path, mine, gone).then((merged) => {
        for (const id of gone) erased.current.delete(id)
        dirty.current = false
        setInk((cur) => cur ? { ...merged, strokes: [...merged.strokes, ...cur.strokes.filter((s) => !merged.strokes.some((m) => m.id === s.id) && !erased.current.has(s.id))] } : merged)
      }, () => toast('The ink could not be saved'))
    }, 500)
  }, [path])
  useEffect(() => () => { if (saving.current) clearTimeout(saving.current) }, [])

  const paths = useMemo(() => (ink?.strokes ?? []).map((s) => ({ id: s.id, d: outline(s, simulated(s)), c: s.c, hl: !!s.hl })), [ink])
  const point = (e: PointerEvent | RPointerEvent): [number, number, number] => {
    const [x, y] = toInk(e.clientX, e.clientY, svg.current!.getBoundingClientRect(), ink?.w ?? 800)
    return [x, y, e.pointerType === 'pen' ? Math.max(0.05, e.pressure) : 0.5]
  }
  const erase = (x: number, y: number) => {
    if (!ink) return
    const hit = erasedBy(ink, x, y, 8)
    if (!hit.length) return
    hit.forEach((id) => erased.current.add(id))
    dirty.current = true
    setInk({ ...ink, strokes: ink.strokes.filter((s) => !hit.includes(s.id)) })
    save()
  }
  // roomier lets a drawing narrower than its column (one made on a phone,
  // or imported) grow to the column's width when drawing starts, so the
  // pen can reach the whole width. Its strokes keep their place and size:
  // the units stay CSS pixels and only empty room is added. Saved with
  // the next stroke.
  const roomier = (from: Ink): Ink => {
    const column = svg.current?.parentElement?.clientWidth ?? 0
    if (column <= from.w) return from
    const wider = { ...from, w: Math.round(column) }
    setInk(wider)
    return wider
  }
  const toggleDrawing = () => {
    if (!drawing && ink) roomier(ink)
    setDrawing(!drawing)
  }
  const down = (e: RPointerEvent<SVGSVGElement>) => {
    if (!ctx.canEdit || !ink) return
    const pen = e.pointerType === 'pen'
    if (!drawing && !pen) return
    if (pen && !drawing) roomier(ink)
    e.preventDefault()
    e.stopPropagation()
    try {
      svg.current!.setPointerCapture(e.pointerId)
    } catch {
      /* a pointer the browser does not know (a synthetic one) */
    }
    const [x, y, p] = point(e)
    // The pen's own eraser end (or its eraser button) erases.
    if (tool === 'eraser' || (pen && (e.buttons & 32) === 32)) {
      erase(x, y)
      setLive({ id: '', c: '', s: 0, p: [] })
      return
    }
    setLive({ id: strokeID(), c: color, s: tool === 'highlighter' ? 18 : 4, p: [[x, y, p]], hl: tool === 'highlighter' })
  }
  const move = (e: RPointerEvent<SVGSVGElement>) => {
    const live = liveRef.current
    if (!live) return
    e.preventDefault()
    const coalesced = e.nativeEvent.getCoalescedEvents?.() ?? []
    const events = coalesced.length ? coalesced : [e.nativeEvent]
    if (live.id === '') {
      for (const ev of events) {
        const [x, y] = point(ev)
        erase(x, y)
      }
      return
    }
    setLive({ ...live, p: [...live.p, ...events.map((ev) => point(ev))] })
  }
  const up = () => {
    const live = liveRef.current
    if (!live) return
    if (live.id && live.p.length > 0) {
      dirty.current = true
      setInk((cur) => cur && { ...cur, strokes: [...cur.strokes, live] })
      save()
    }
    setLive(null)
  }
  const taller = () => {
    if (!ink) return
    dirty.current = true
    setInk({ ...ink, h: ink.h + 200 })
    save()
  }

  const w = ink?.w ?? 800
  const h = ink?.h ?? 280
  return (
    <NodeViewWrapper className={`note-ink${drawing ? ' drawing' : ''}${selected ? ' selected' : ''}`} data-ink="" contentEditable={false}>
      {ctx.canEdit && (
        <div className="ink-tools" role="toolbar" aria-label="Ink">
          <button type="button" className={`ink-btn${drawing ? ' on' : ''}`} aria-pressed={drawing} onClick={toggleDrawing}>
            <Icon name="ink" size={18} /> {drawing ? 'Drawing' : 'Draw'}
          </button>
          {drawing && (
            <>
              <button type="button" className={`ink-btn${tool === 'pen' ? ' on' : ''}`} aria-pressed={tool === 'pen'} onClick={() => setTool('pen')} title="Pen"><Icon name="pencil" size={18} /></button>
              <button type="button" className={`ink-btn${tool === 'highlighter' ? ' on' : ''}`} aria-pressed={tool === 'highlighter'} onClick={() => setTool('highlighter')} title="Highlighter"><Icon name="highlight" size={18} /></button>
              <button type="button" className={`ink-btn${tool === 'eraser' ? ' on' : ''}`} aria-pressed={tool === 'eraser'} onClick={() => setTool('eraser')} title="Eraser"><Icon name="eraser" size={18} /></button>
              {inkColors.map((c) => (
                <button key={c} type="button" className={`ink-color${color === c ? ' on' : ''}`} aria-label={`Colour ${c}`} aria-pressed={color === c}
                  onClick={() => { setColor(c); if (tool === 'eraser') setTool('pen') }}><span style={{ background: c }} /></button>
              ))}
            </>
          )}
          <span className="grow" />
          <IconButton icon="chevronDown" label="Make the drawing taller" onClick={taller} />
          <IconButton icon="trash" label="Remove the drawing" onClick={() => deleteNode()} />
        </div>
      )}
      {/* Drawn at its natural size, smaller only when the column is
          narrower (ink.ts, "Coordinates"). */}
      <svg ref={svg} className="ink-canvas" viewBox={`0 0 ${w} ${h}`} preserveAspectRatio="xMinYMin meet" role="img" aria-label="Ink drawing"
        style={{ maxWidth: w }}
        data-strokes={ink?.strokes.length ?? 0}
        onPointerDown={down} onPointerMove={move} onPointerUp={up} onPointerCancel={up}>
        <rect width={w} height={h} fill="transparent" />
        {paths.map((p) => p.d && <path key={p.id} d={p.d} fill={p.c} fillOpacity={p.hl ? 0.35 : 1} />)}
        {live && live.id && <path d={outline(live, simulated(live))} fill={live.c} fillOpacity={live.hl ? 0.35 : 1} />}
      </svg>
      {!ink && <div className="ink-loading"><Loading /></div>}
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
