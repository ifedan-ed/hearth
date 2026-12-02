// The ink editor: the pen, the highlighter, the eraser (whole strokes or
// the part under it), the lasso (select, move, delete) and undo and redo,
// over one ink block. Loaded by views.tsx when the page is idle, only on
// pages that can be edited; its own chunk and stylesheet.
//
// Speed. Only the stroke being drawn is redrawn while the pen moves: its
// outline is written straight into one <path> once a frame
// (requestAnimationFrame), with no React render, so a drawing with
// thousands of strokes draws at the screen's rate. Strokes already drawn
// are memoised paths over cached outlines (inkpaths.tsx): adding one adds
// one element. Pointer events are read with their coalesced events (all
// the points the pen gave between two frames, so fast writing keeps its
// shape) and predicted events (drawn ahead for the frame, never kept).
//
// Palm rejection (strokes.ts mayDraw). Once a pen has been used, a finger
// never draws: it scrolls the page. Where the browser says which touches
// are a stylus (Safari's Touch.touchType), fingers scroll natively over a
// drawing in Draw and the pen's own touches are held from scrolling;
// elsewhere the drawing takes every touch and a finger scrolls the page
// through scrollBy, with a glide.
//
// Saving. Every change is an Op (strokes.ts); the strokes added and taken
// away since the last save are kept, and half a second after the pen
// lifts they are merged into the file as it is now (ink.ts merge), so
// others' strokes are kept. Another person's save is drawn when its event
// comes.
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent as RKeyboardEvent, type PointerEvent as RPointerEvent } from 'react'
import { on } from '../../../lib/events'
import { Icon } from '../../../ui/icons'
import { IconButton, toast } from '../../../ui/ui'
import type { Ink, Point, Stroke } from '../ink'
import type { InkKit } from '../inkpaths'
import { History, addPoint, applyOp, boundsOf, combine, eraseWhole, erasePart, lassoPick, mayDraw, moveOp, noOp, pressureOf, type Box, type Op } from './strokes'
import './ink-edit.css'

// Start is what the editor begins with when it replaces the plain view:
// a pen stroke already under way (screen points, taken over: taken), or
// Draw pressed.
export type Start = {
  pen?: { id: number; pts: [number, number, number][]; up: boolean; taken: boolean }
  draw?: boolean
}

// kit: the drawing code of Notes' screen (inkpaths.tsx inkKit), handed
// over rather than imported, so this chunk imports nothing from the
// screen's chunk.
export type EditorProps = { kit: InkKit; path: string; initial: Ink; start?: Start; onStarted: () => void; onShown: (ink: Ink) => void; onRemove: () => void }

type Tool = 'pen' | 'highlighter' | 'eraser' | 'lasso'
type Prefs = { tool: Tool; pen: [number, number]; hl: [number, number]; whole: boolean }

// The tools and their look, remembered on this device.
const prefsKey = 'hearth.notes.ink'
function readPrefs(kit: InkKit): Prefs {
  const d: Prefs = { tool: 'pen', pen: [0, 1], hl: [0, 1], whole: true }
  try {
    const p = JSON.parse(localStorage.getItem(prefsKey) ?? '{}') as Partial<Prefs>
    const ok = (v: unknown, n: number) => Array.isArray(v) && v.length === 2 && v[0] >= 0 && v[0] < n && v[1] >= 0 && v[1] < 3
    return {
      tool: ['pen', 'highlighter', 'eraser', 'lasso'].includes(p.tool as string) ? p.tool as Tool : d.tool,
      pen: ok(p.pen, kit.inkColors.length) ? p.pen! : d.pen,
      hl: ok(p.hl, kit.highlightColors.length) ? p.hl! : d.hl,
      whole: typeof p.whole === 'boolean' ? p.whole : d.whole,
    }
  } catch {
    return d
  }
}
function writePrefs(p: Prefs) {
  try { localStorage.setItem(prefsKey, JSON.stringify(p)) } catch { /* private mode: not remembered */ }
}

// Whether a pen has been used on this page: from then on fingers scroll.
// One for every drawing on the page, as a hand rests across blocks.
let penSeen = false
// Safari says which touches are a stylus; with that, fingers may scroll
// natively over a drawing while the pen's touches are held.
const stylusKnown = typeof Touch !== 'undefined' && 'touchType' in Touch.prototype

// The eraser's reach, in screen pixels (a finger's or pen's tip).
const eraserRadius = 10

// A gesture under way, by the pointer that makes it.
type Gesture =
  | { kind: 'draw'; id: number; type: string; stroke: Stroke }
  | { kind: 'erase'; id: number; whole: boolean; path: [number, number][]; last: [number, number]; op: Op }
  | { kind: 'lasso'; id: number; loop: [number, number][] }
  | { kind: 'move'; id: number; from: [number, number]; dx: number; dy: number }
  | { kind: 'pan'; id: number; el: Element; y: number; t: number; v: number }

export default function InkEditor({ kit, path, initial, start, onStarted, onShown, onRemove }: EditorProps) {
  const {
    InkPaths, outline, simulated, strokeID, toInk, readInk, writeInk,
    inkColors, inkColorNames, highlightColors, highlightColorNames, penWidths, highlightWidths, widthNames,
  } = kit
  const [ink, setInkState] = useState(initial)
  const inkRef = useRef(initial)
  const shownRef = useRef(onShown)
  shownRef.current = onShown
  const put = useCallback((next: Ink) => {
    inkRef.current = next
    setInkState(next)
    shownRef.current(next)
  }, [])
  const [drawing, setDrawingState] = useState(false)
  const drawingRef = useRef(false)
  const setDrawing = (on: boolean) => { drawingRef.current = on; setDrawingState(on) }
  const [prefs, setPrefsState] = useState(() => readPrefs(kit))
  const prefsRef = useRef(prefs)
  const setPrefs = (p: Partial<Prefs>) => {
    const next = { ...prefsRef.current, ...p }
    prefsRef.current = next
    setPrefsState(next)
    writePrefs(next)
  }
  // The lasso's selection, by stroke id.
  const [sel, setSel] = useState<string[]>([])
  const selRef = useRef<string[]>([])
  selRef.current = sel
  const history = useRef(new History())
  const [, setSteps] = useState(0)
  const bump = () => setSteps((n) => n + 1)

  const root = useRef<HTMLDivElement>(null)
  const svg = useRef<SVGSVGElement>(null)
  const live = useRef<SVGPathElement>(null)
  const loop = useRef<SVGPathElement>(null)
  const cursor = useRef<SVGCircleElement>(null)
  const selG = useRef<SVGGElement>(null)
  const gesture = useRef<Gesture | null>(null)
  const predicted = useRef<Point[]>([])
  const frame = useRef(0)
  const rect = useRef<DOMRect | null>(null)

  // ----- saving -----
  const added = useRef(new Set<string>())
  const erased = useRef(new Set<string>())
  const sized = useRef(false)
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const chain = useRef<Promise<void>>(Promise.resolve())
  const ownSave = useRef(0)

  // flush writes what changed since the last save, merged into the file.
  const flush = useCallback(() => {
    if (timer.current) clearTimeout(timer.current)
    timer.current = null
    chain.current = chain.current.then(async () => {
      if (!added.current.size && !erased.current.size && !sized.current) return
      const a = new Set(added.current), e = new Set(erased.current)
      sized.current = false
      ownSave.current = Date.now()
      const merged = await writeInk(path, inkRef.current, a, e)
      for (const id of a) added.current.delete(id)
      for (const id of e) erased.current.delete(id)
      // Others' strokes that came with the merge, drawn now; strokes this
      // tab changed meanwhile stay as this tab has them.
      const cur = inkRef.current
      const have = new Set(cur.strokes.map((s) => s.id))
      const inFile = new Set(merged.strokes.map((s) => s.id))
      const theirs = merged.strokes.filter((s) => !have.has(s.id) && !erased.current.has(s.id))
      const gone = cur.strokes.filter((s) => !inFile.has(s.id) && !added.current.has(s.id))
      if (theirs.length || gone.length || merged.w > cur.w || merged.h > cur.h) {
        const goneIds = new Set(gone.map((s) => s.id))
        put({ ...cur, w: Math.max(cur.w, merged.w), h: Math.max(cur.h, merged.h), strokes: [...cur.strokes.filter((s) => !goneIds.has(s.id)), ...theirs] })
      }
    }).catch(() => toast('The ink could not be saved'))
  }, [path, put])
  const save = useCallback(() => {
    if (timer.current) clearTimeout(timer.current)
    timer.current = setTimeout(flush, 500)
  }, [flush])
  // Leaving the page or the block: what is waiting is written at once.
  useEffect(() => {
    const away = () => { if (timer.current) flush() }
    addEventListener('pagehide', away)
    return () => {
      removeEventListener('pagehide', away)
      away()
    }
  }, [flush])
  // Another person's save of this drawing: read it and draw it, unless
  // this tab has changes of its own waiting (their save merges them).
  useEffect(() => on('files', (d: { name?: string }) => {
    if (d.name !== path.split('/').pop() || Date.now() - ownSave.current < 2500) return
    if (added.current.size || erased.current.size || gesture.current) return save()
    void readInk(path).then((file) => {
      if (added.current.size || erased.current.size || gesture.current) return
      put({ ...file, w: Math.max(file.w, inkRef.current.w), h: Math.max(file.h, inkRef.current.h) })
    })
  }), [path, put, save])

  // record keeps an Op: undo, the next save, and the strokes on screen.
  const show = useCallback((op: Op) => {
    const cur = inkRef.current
    put({ ...cur, strokes: applyOp(cur.strokes, op) })
  }, [put])
  const track = (op: Op) => {
    for (const s of op.remove) { added.current.delete(s.id); erased.current.add(s.id) }
    for (const s of op.add) { erased.current.delete(s.id); added.current.add(s.id) }
    save()
  }
  const record = (op: Op, shown = false) => {
    if (!op.add.length && !op.remove.length) return
    if (!shown) show(op)
    track(op)
    history.current.push(op)
    bump()
  }
  const undo = () => {
    const op = history.current.undo()
    if (!op) return
    show(op)
    track(op)
    setSel([])
    bump()
  }
  const redo = () => {
    const op = history.current.redo()
    if (!op) return
    show(op)
    track(op)
    setSel([])
    bump()
  }

  // ----- drawing size -----
  // roomier lets a drawing narrower than its column (one made on a phone,
  // or imported) grow to the column's width when drawing starts, so the
  // pen can reach the whole width. Its strokes keep their place and size:
  // the units stay CSS pixels and only empty room is added.
  const roomier = () => {
    const cur = inkRef.current
    const column = root.current?.parentElement?.clientWidth ?? 0
    if (column <= cur.w) return
    put({ ...cur, w: Math.round(column) })
    sized.current = true
    save()
  }
  const taller = () => {
    put({ ...inkRef.current, h: inkRef.current.h + 200 })
    sized.current = true
    save()
  }
  // Out of Draw the drawing takes no focus (a click there is the page
  // editor's, which selects the block), so the keys go back to the text.
  const toggleDrawing = () => {
    if (!drawingRef.current) roomier()
    else {
      setSel([])
      if (root.current?.contains(document.activeElement)) (document.activeElement as HTMLElement).blur()
    }
    setDrawing(!drawingRef.current)
  }

  // ----- pointer -----
  // at maps a screen point into the drawing's units; the drawing's box is
  // read once a frame, not at every event.
  const at = (x: number, y: number): [number, number] => {
    rect.current ??= svg.current!.getBoundingClientRect()
    return toInk(x, y, rect.current, inkRef.current.w)
  }
  const scale = () => {
    rect.current ??= svg.current!.getBoundingClientRect()
    return inkRef.current.w / (rect.current.width || 1)
  }
  const selected = (): Stroke[] => {
    const ids = new Set(selRef.current)
    return inkRef.current.strokes.filter((s) => ids.has(s.id))
  }

  // paint runs once a frame while a gesture is under way: the live
  // stroke, the lasso's loop, the moved selection, the eraser's step.
  const paint = () => {
    frame.current = 0
    rect.current = null
    const g = gesture.current
    if (!g) return
    if (g.kind === 'draw') {
      const p = predicted.current.length ? g.stroke.p.concat(predicted.current) : g.stroke.p
      live.current?.setAttribute('d', outline({ ...g.stroke, p }, simulated(g.stroke), true))
    } else if (g.kind === 'lasso') {
      loop.current?.setAttribute('d', 'M' + g.loop.map(([x, y]) => `${x},${y}`).join('L'))
    } else if (g.kind === 'move') {
      selG.current?.setAttribute('transform', `translate(${g.dx} ${g.dy})`)
    } else if (g.kind === 'erase' && g.path.length) {
      const r = eraserRadius * scale()
      const pts: [number, number][] = [g.last, ...g.path]
      g.last = g.path[g.path.length - 1]
      g.path = []
      cursor.current?.setAttribute('cx', String(g.last[0]))
      cursor.current?.setAttribute('cy', String(g.last[1]))
      cursor.current?.setAttribute('r', String(r))
      const strokes = inkRef.current.strokes
      const step = g.whole ? eraseWhole(strokes, pts, r) : erasePart(strokes, pts, r, strokeID)
      if (step.add.length || step.remove.length) {
        show(step)
        g.op = combine(g.op, step)
      }
    }
  }
  // looks gives the live path the new stroke's colour and see-through.
  const looks = (s: Stroke) => {
    live.current?.setAttribute('fill', s.c)
    live.current?.setAttribute('fill-opacity', s.hl ? '0.35' : '1')
  }
  const later = () => { if (!frame.current) frame.current = requestAnimationFrame(paint) }

  const onMove = (e: PointerEvent) => {
    const g = gesture.current
    if (!g || e.pointerId !== g.id) return
    if (e.cancelable) e.preventDefault()
    const events = e.getCoalescedEvents?.().length ? e.getCoalescedEvents() : [e]
    if (g.kind === 'draw') {
      for (const c of events) {
        const [x, y] = at(c.clientX, c.clientY)
        addPoint(g.stroke.p, [x, y, pressureOf(g.type, c.pressure)])
      }
      predicted.current = (e.getPredictedEvents?.() ?? []).map((c) => [...at(c.clientX, c.clientY), pressureOf(g.type, c.pressure)] as Point)
    } else if (g.kind === 'erase') {
      for (const c of events) g.path.push(at(c.clientX, c.clientY))
    } else if (g.kind === 'lasso') {
      for (const c of events) g.loop.push(at(c.clientX, c.clientY))
    } else if (g.kind === 'move') {
      const [x, y] = at(e.clientX, e.clientY)
      g.dx = Math.round((x - g.from[0]) * 10) / 10
      g.dy = Math.round((y - g.from[1]) * 10) / 10
    } else {
      const dy = e.clientY - g.y, dt = Math.max(1, e.timeStamp - g.t)
      g.el.scrollBy(0, -dy)
      g.v = -dy / dt
      g.y = e.clientY
      g.t = e.timeStamp
      return
    }
    later()
  }
  const onUp = (e: PointerEvent) => {
    const g = gesture.current
    if (!g || e.pointerId !== g.id) return
    finish(g, e.type === 'pointercancel')
  }
  // The window's listeners are the ones of the render that started the
  // gesture; kept in a ref so the same functions are removed.
  const handlers = useRef({ onMove, onUp })
  handlers.current = { onMove, onUp }
  const moveRef = useRef((e: PointerEvent) => handlers.current.onMove(e))
  const upRef = useRef((e: PointerEvent) => handlers.current.onUp(e))
  const begin = (g: Gesture) => {
    gesture.current = g
    addEventListener('pointermove', moveRef.current, { passive: false })
    addEventListener('pointerup', upRef.current)
    addEventListener('pointercancel', upRef.current)
  }
  const end = () => {
    gesture.current = null
    predicted.current = []
    removeEventListener('pointermove', moveRef.current)
    removeEventListener('pointerup', upRef.current)
    removeEventListener('pointercancel', upRef.current)
    if (frame.current) cancelAnimationFrame(frame.current)
    frame.current = 0
  }
  useEffect(() => () => { if (gesture.current) end() }, []) // eslint-disable-line react-hooks/exhaustive-deps

  // finish ends a gesture: the stroke, the erase, the lasso's pick or the
  // move becomes one Op. A cancelled stroke (the browser took the
  // pointer, or a pen came down on a palm's stroke) keeps what was drawn
  // only when it was a pen's.
  function finish(g: Gesture, cancelled: boolean, drop = false) {
    if (frame.current) paint()
    end()
    if (g.kind === 'draw') {
      live.current?.setAttribute('d', '')
      if (!drop && !(cancelled && g.type !== 'pen')) record({ add: [g.stroke], remove: [] })
    } else if (g.kind === 'erase') {
      cursor.current?.setAttribute('r', '0')
      record(g.op, true)
    } else if (g.kind === 'lasso') {
      loop.current?.setAttribute('d', '')
      setSel(lassoPick(inkRef.current.strokes, g.loop))
    } else if (g.kind === 'move') {
      selG.current?.removeAttribute('transform')
      const op = moveOp(selected(), g.dx, g.dy, strokeID)
      record(op)
      if (op.add.length) setSel(op.add.map((s) => s.id))
    } else if (g.kind === 'pan') {
      glide(g.el, g.v)
    }
  }

  // glide carries a finger's scroll on after it lifts, slowing down, as a
  // native scroll does.
  const glide = (el: Element, v: number) => {
    let last = performance.now()
    const step = (now: number) => {
      const dt = now - last
      last = now
      v *= Math.pow(0.95, dt / 16)
      if (Math.abs(v) < 0.02 || gesture.current) return
      el.scrollBy(0, v * dt)
      requestAnimationFrame(step)
    }
    requestAnimationFrame(step)
  }

  const down = (e: RPointerEvent<SVGSVGElement>) => {
    const type = e.pointerType
    const g = gesture.current
    if (type === 'pen') penSeen = true
    if (g) {
      // A pen coming down while a palm or finger was drawing: that stroke
      // was the hand's, so it goes; the pen draws.
      if (type === 'pen' && g.kind === 'draw' && g.type !== 'pen') finish(g, true, true)
      else return
    }
    if (type === 'pen' && !drawingRef.current) {
      roomier()
      setDrawing(true)
    }
    if (!mayDraw(type, { drawing: drawingRef.current, penSeen, penDown: false })) {
      // A finger on a drawing in Draw, after a pen: it scrolls the page
      // (natively where the browser knows stylus from finger).
      if (type === 'touch' && drawingRef.current && !stylusKnown) {
        e.preventDefault()
        begin({ kind: 'pan', id: e.pointerId, el: scroller(svg.current!), y: e.clientY, t: e.timeStamp, v: 0 })
      }
      return
    }
    e.preventDefault()
    e.stopPropagation()
    root.current?.focus({ preventScroll: true })
    const [x, y] = at(e.clientX, e.clientY)
    const tool = prefsRef.current.tool
    // The pen's own eraser end (or its eraser button) erases.
    if (tool === 'eraser' || (type === 'pen' && (e.buttons & 32) === 32)) {
      begin({ kind: 'erase', id: e.pointerId, whole: prefsRef.current.whole, path: [[x, y]], last: [x, y], op: noOp() })
      later()
      return
    }
    if (tool === 'lasso') {
      const b = boundsOf(selected())
      if (b && within(b, x, y, 8 * scale())) {
        begin({ kind: 'move', id: e.pointerId, from: [x, y], dx: 0, dy: 0 })
        return
      }
      setSel([])
      begin({ kind: 'lasso', id: e.pointerId, loop: [[x, y]] })
      return
    }
    const stroke = newStroke(kit, prefsRef.current, [x, y, pressureOf(type, e.pressure)])
    begin({ kind: 'draw', id: e.pointerId, type, stroke })
    looks(stroke)
    later()
  }

  // A pen stroke begun before the editor was loaded: carried on here.
  useLayoutEffect(() => {
    onStarted()
    const pen = start?.pen
    if (start?.draw) {
      roomier()
      setDrawing(true)
    }
    if (!pen || pen.taken) return
    pen.taken = true
    penSeen = true
    roomier()
    setDrawing(true)
    const stroke = newStroke(kit, prefsRef.current.tool === 'highlighter' ? prefsRef.current : { ...prefsRef.current, tool: 'pen' }, null)
    for (const [cx, cy, p] of pen.pts) {
      const [x, y] = at(cx, cy)
      addPoint(stroke.p, [x, y, pressureOf('pen', p)])
    }
    const g: Gesture = { kind: 'draw', id: pen.id, type: 'pen', stroke }
    if (pen.up) return record({ add: [stroke], remove: [] })
    begin(g)
    looks(stroke)
    later()
  }, []) // eslint-disable-line react-hooks/exhaustive-deps

  // Safari: a stylus's touches never scroll or select (the pen draws);
  // fingers keep their scroll. A long press shows no callout or magnifier.
  useEffect(() => {
    const el = svg.current
    if (!el) return
    const touch = (e: TouchEvent) => {
      if ([...e.changedTouches].some((t) => (t as Touch & { touchType?: string }).touchType === 'stylus')) e.preventDefault()
    }
    const menu = (e: Event) => e.preventDefault()
    el.addEventListener('touchstart', touch, { passive: false })
    el.addEventListener('contextmenu', menu)
    return () => {
      el.removeEventListener('touchstart', touch)
      el.removeEventListener('contextmenu', menu)
    }
  }, [])

  const deleteSelection = () => {
    record({ add: [], remove: selected() })
    setSel([])
  }
  const keys = (e: RKeyboardEvent) => {
    const mod = e.ctrlKey || e.metaKey
    if (mod && e.key.toLowerCase() === 'z') {
      e.preventDefault()
      if (e.shiftKey) redo()
      else undo()
    } else if (mod && e.key.toLowerCase() === 'y') {
      e.preventDefault()
      redo()
    } else if ((e.key === 'Delete' || e.key === 'Backspace') && selRef.current.length) {
      e.preventDefault()
      deleteSelection()
    } else if (e.key === 'Escape') {
      if (selRef.current.length) setSel([])
      else if (drawingRef.current) setDrawing(false)
    }
  }

  const tool = prefs.tool
  const pick = (t: Tool) => {
    setPrefs({ tool: t })
    if (t !== 'lasso') setSel([])
  }
  const selSet = useMemo(() => new Set(sel), [sel])
  const selStrokes = useMemo(() => ink.strokes.filter((s) => selSet.has(s.id)), [ink, selSet])
  const box = boundsOf(selStrokes)
  const k = svg.current ? inkRef.current.w / (svg.current.getBoundingClientRect().width || 1) : 1
  const { w, h } = ink
  const colours = tool === 'highlighter' ? highlightColors : inkColors
  const names = tool === 'highlighter' ? highlightColorNames : inkColorNames
  const widths = tool === 'highlighter' ? highlightWidths : penWidths
  const style = tool === 'highlighter' ? prefs.hl : prefs.pen
  const setStyle = (v: [number, number]) => setPrefs(tool === 'highlighter' ? { hl: v } : { pen: v })

  return (
    <div ref={root} className={`ink-ed${drawing ? ' drawing' : ''}${stylusKnown && penSeen ? ' pen-pans' : ''}`} tabIndex={drawing ? -1 : undefined} onKeyDown={keys}>
      <div className="ink-tools" role="toolbar" aria-label="Ink">
        <button type="button" className={`ink-btn${drawing ? ' on' : ''}`} aria-pressed={drawing} onClick={toggleDrawing}>
          <Icon name="ink" size={18} /> {drawing ? 'Drawing' : 'Draw'}
        </button>
        {drawing && (
          <>
            <span className="ink-group" role="group" aria-label="Tool">
              {([['pen', 'Pen', 'pencil'], ['highlighter', 'Highlighter', 'highlighter'], ['eraser', 'Eraser', 'eraser'], ['lasso', 'Lasso', 'lasso']] as const).map(([t, label, icon]) => (
                <button key={t} type="button" className={`ink-tool${tool === t ? ' on' : ''}`} aria-pressed={tool === t} aria-label={label} title={label} onClick={() => pick(t)}>
                  <Icon name={icon} size={20} />
                </button>
              ))}
            </span>
            {(tool === 'pen' || tool === 'highlighter') && (
              <>
                <span className="ink-group" role="group" aria-label="Colour">
                  {colours.map((c, i) => (
                    <button key={c} type="button" className={`ink-color${style[0] === i ? ' on' : ''}`} aria-label={names[i]} aria-pressed={style[0] === i} title={names[i]}
                      onClick={() => setStyle([i, style[1]])}><span style={{ background: c }} /></button>
                  ))}
                </span>
                <span className="ink-group" role="group" aria-label="Width">
                  {widths.map((s, i) => (
                    <button key={s} type="button" className={`ink-width${style[1] === i ? ' on' : ''}`} aria-label={widthNames[i]} aria-pressed={style[1] === i} title={widthNames[i]}
                      onClick={() => setStyle([style[0], i])}><span style={{ width: Math.min(20, Math.max(3, s * (tool === 'highlighter' ? 0.7 : 1.6))), height: Math.min(20, Math.max(3, s * (tool === 'highlighter' ? 0.7 : 1.6))) }} /></button>
                  ))}
                </span>
              </>
            )}
            {tool === 'eraser' && (
              <span className="ink-group" role="group" aria-label="Eraser">
                <button type="button" className={`ink-btn${prefs.whole ? ' on' : ''}`} aria-pressed={prefs.whole} onClick={() => setPrefs({ whole: true })}>Whole strokes</button>
                <button type="button" className={`ink-btn${prefs.whole ? '' : ' on'}`} aria-pressed={!prefs.whole} onClick={() => setPrefs({ whole: false })}>Part</button>
              </span>
            )}
            {tool === 'lasso' && selStrokes.length > 0 && (
              <button type="button" className="ink-btn" onClick={deleteSelection}><Icon name="trash" size={18} /> Delete</button>
            )}
            <span className="ink-group">
              <IconButton icon="undo" label="Undo" disabled={!history.current.canUndo} onClick={undo} />
              <IconButton icon="redo" label="Redo" disabled={!history.current.canRedo} onClick={redo} />
            </span>
          </>
        )}
        <span className="grow" />
        <IconButton icon="chevronDown" label="Make the drawing taller" onClick={taller} />
        <IconButton icon="trash" label="Remove the drawing" onClick={onRemove} />
      </div>
      {/* Drawn at its natural size, smaller only when the column is
          narrower (ink.ts, "Coordinates"). */}
      <svg ref={svg} className={`ink-canvas tool-${tool}`} viewBox={`0 0 ${w} ${h}`} preserveAspectRatio="xMinYMin meet" role="img" aria-label="Ink drawing"
        style={{ maxWidth: w }} data-strokes={ink.strokes.length} onPointerDown={down}>
        <rect width={w} height={h} fill="transparent" />
        <InkPaths strokes={ink.strokes} hide={selSet} />
        {selStrokes.length > 0 && (
          <g ref={selG} className="ink-sel">
            <InkPaths strokes={selStrokes} />
            {box && <rect className="ink-sel-box" x={box.x0 - 6 * k} y={box.y0 - 6 * k} width={box.x1 - box.x0 + 12 * k} height={box.y1 - box.y0 + 12 * k} rx={4 * k} />}
          </g>
        )}
        <path ref={live} className="ink-live" d="" />
        <path ref={loop} className="ink-loop" d="" />
        <circle ref={cursor} className="ink-eraser" r="0" />
      </svg>
    </div>
  )
}

// newStroke starts a stroke in the chosen pen's or highlighter's look.
function newStroke(kit: InkKit, p: Prefs, first: Point | null): Stroke {
  const hl = p.tool === 'highlighter'
  const [ci, wi] = hl ? p.hl : p.pen
  return { id: kit.strokeID(), c: (hl ? kit.highlightColors : kit.inkColors)[ci], s: (hl ? kit.highlightWidths : kit.penWidths)[wi], p: first ? [first] : [], ...(hl ? { hl: true } : {}) }
}

// within says whether a point is on a selection's box (with a margin for
// the finger).
const within = (b: Box, x: number, y: number, m: number) => x >= b.x0 - m && x <= b.x1 + m && y >= b.y0 - m && y <= b.y1 + m

// scroller is what a finger scrolls: the nearest box that scrolls up and
// down, or the page.
function scroller(el: Element): Element {
  for (let p = el.parentElement; p; p = p.parentElement) {
    const o = getComputedStyle(p).overflowY
    if ((o === 'auto' || o === 'scroll') && p.scrollHeight > p.clientHeight) return p
  }
  return document.scrollingElement ?? document.documentElement
}
