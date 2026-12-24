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
// Fingers and palms (strokes.ts mayDraw), as in Saber. In Draw one finger
// draws as a pen does; two fingers scroll and zoom the page (the drawing
// leaves two-finger gestures to the browser: touch-action pinch-zoom), and
// a finger stroke a second finger joins is dropped. While a pen is down,
// no touch draws, and a touch as large as a palm never does. Pen only (in
// the More menu, remembered on the device) leaves drawing to the pen and
// one finger scrolls: natively where Safari tells a stylus from a finger
// (Touch.touchType; the pen's touches are held from scrolling), elsewhere
// through scrollBy with a glide.
//
// Saving. Every change is an Op (strokes.ts); the strokes added and taken
// away since the last save are kept, and half a second after the pen
// lifts they are merged into the file as it is now (ink.ts merge), so
// others' strokes are kept. Another person's save is drawn when its event
// comes. Each change is also kept on the device at once (pending.ts) until
// its save lands, and put back when the drawing next opens: a page closed
// inside that half second, before the save's read answered, lost it.
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore, type KeyboardEvent as RKeyboardEvent, type PointerEvent as RPointerEvent } from 'react'
import { currentBoot } from '../../../lib/boot'
import { Icon } from '../../../ui/icons'
import { RowMenu } from '../../../ui/rowmenu'
import { IconButton, toast } from '../../../ui/ui'
import type { Ink, Point, Stroke } from '../ink'
import type { InkKit } from '../inkpaths'
import { keep, pendingKey, replay, take } from './pending'
import { History, addPoint, applyOp, boundsOf, combine, eraseWhole, erasePart, lassoPick, mayDraw, moveOp, noOp, pressureOf, type Box, type Op } from './strokes'
import './ink-edit.css'

// Start is what the editor begins with when it replaces the plain view:
// a pen stroke already under way (screen points, taken over: taken), or
// Draw pressed.
export type Start = {
  pen?: { id: number; pts: [number, number, number][]; up: boolean; taken: boolean }
  draw?: boolean
}

// A save or a co-editor can cause the page to replace a drawing's
// view. Keep the editing session in the page's slot for that file.
// The live stroke still goes straight to its path. Only changes to the
// drawing or its tools notify the mounted views.
class InkSession {
  resume?: Gesture
  drawing = false
  // pop: the colour and width panel (or the eraser's options) is open.
  pop = false
  sel: string[] = []
  history = new History()
  added = new Set<string>()
  erased = new Set<string>()
  sized = false
  restored = false
  timer: ReturnType<typeof setTimeout> | null = null
  chain = Promise.resolve()
  etag?: string
  reading = 0
  stale = false

  constructor(public ink: Ink) {}
  private views = new Set<() => void>()
  private changes = 0
  listen = (show: () => void) => {
    this.views.add(show)
    return () => { this.views.delete(show) }
  }
  version = () => this.changes
  bump = () => {
    this.changes++
    for (const show of this.views) show()
  }
  put = (ink: Ink) => { this.ink = ink; this.bump() }
}

// A press can arrive while the editor's code or the file is loading.
export type Drawing = { start?: Start; edit?: InkSession }

// kit: the drawing code of Notes' screen (inkpaths.tsx inkKit), handed
// over rather than imported, so this chunk imports nothing from the
// screen's chunk.
export type EditorProps = { kit: InkKit; path: string; initial: Ink; slot: Drawing; onRemove: () => void }

type Tool = 'pen' | 'highlighter' | 'eraser' | 'lasso'
type Prefs = { tool: Tool; pen: [number, number]; hl: [number, number]; whole: boolean; penOnly: boolean }

// The tools and their look, remembered on this device.
const prefsKey = 'hearth.notes.ink'
function readPrefs(kit: InkKit): Prefs {
  const d: Prefs = { tool: 'pen', pen: [0, 1], hl: [0, 1], whole: true, penOnly: false }
  try {
    const p = JSON.parse(localStorage.getItem(prefsKey) ?? '{}') as Partial<Prefs>
    const ok = (v: unknown, n: number) => Array.isArray(v) && v.length === 2 && v[0] >= 0 && v[0] < n && v[1] >= 0 && v[1] < 3
    return {
      tool: ['pen', 'highlighter', 'eraser', 'lasso'].includes(p.tool as string) ? p.tool as Tool : d.tool,
      pen: ok(p.pen, kit.inkColors.length) ? p.pen! : d.pen,
      hl: ok(p.hl, kit.highlightColors.length) ? p.hl! : d.hl,
      whole: typeof p.whole === 'boolean' ? p.whole : d.whole,
      penOnly: typeof p.penOnly === 'boolean' ? p.penOnly : d.penOnly,
    }
  } catch {
    return d
  }
}
function writePrefs(p: Prefs) {
  try { localStorage.setItem(prefsKey, JSON.stringify(p)) } catch { /* private mode: not remembered */ }
}

// The fingers on any drawing now, by pointer id: a second finger makes a
// two-finger gesture (scroll and zoom), never a stroke. One for the page,
// as a hand rests across blocks.
const touches = new Set<number>()
const lifted = (e: PointerEvent) => { if (e.pointerType === 'touch') touches.delete(e.pointerId) }
if (typeof window !== 'undefined') {
  addEventListener('pointerup', lifted, true)
  addEventListener('pointercancel', lifted, true)
}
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

export default function InkEditor({ kit, path, initial, slot, onRemove }: EditorProps) {
  const {
    InkPaths, followInk, outline, simulated, strokeID, toInk, readInk, writeInk,
    inkColors, inkColorNames, highlightColors, highlightColorNames, penWidths, highlightWidths, widthNames,
  } = kit
  const edit = slot.edit ??= new InkSession(initial)
  useSyncExternalStore(edit.listen, edit.version)
  const { ink, drawing, pop, sel, history, put, bump, added, erased } = edit
  const setDrawing = (on: boolean) => { edit.drawing = on; bump() }
  const [prefs, setPrefsState] = useState(() => readPrefs(kit))
  const prefsRef = useRef(prefs)
  const setPrefs = (p: Partial<Prefs>) => {
    const next = { ...prefsRef.current, ...p }
    prefsRef.current = next
    setPrefsState(next)
    writePrefs(next)
  }
  // The lasso's selection, by stroke id.
  const setSel = (ids: string[]) => { edit.sel = ids; bump() }
  // The colour and width panel (pop) under its button, and the More menu.
  // Open with the drawing, not with this view of it: the page's sync may
  // put a new view in its place, and the panel closed by itself.
  const setPop = (on: boolean) => { if (edit.pop !== on) { edit.pop = on; bump() } }
  const [popLeft, setPopLeft] = useState(0)
  const [menu, setMenu] = useState<{ x: number; y: number } | null>(null)
  const styleBtn = useRef<HTMLButtonElement>(null)
  const popEl = useRef<HTMLDivElement>(null)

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
  // Replacement views share one queue. An older response must merge
  // with the latest strokes and leave any pending change in place.
  const kept = useMemo(() => pendingKey(currentBoot()?.user?.id ?? 0, path), [path])
  // keepNow writes what is waiting to the device, synchronously, so a page
  // closed before the save lands still has it (pending.ts).
  const keepNow = useCallback(() => {
    keep(localStorage, kept, edit.ink, added, erased, edit.sized)
  }, [edit, added, erased, kept])

  // flush writes what changed since the last save, merged into the file.
  const flush = useCallback(() => {
    if (edit.timer) clearTimeout(edit.timer)
    edit.timer = null
    edit.chain = edit.chain.then(async () => {
      if (!added.size && !erased.size && !edit.sized) return
      const a = new Set(added), e = new Set(erased)
      const sent = edit.ink
      const { ink: merged, etag } = await writeInk(path, sent, a, e)
      edit.etag = etag
      if (sent.w === edit.ink.w && sent.h === edit.ink.h) edit.sized = false
      for (const id of a) added.delete(id)
      for (const id of e) erased.delete(id)
      keepNow()
      // Reapply anything drawn during the write. Keep the existing paths
      // when the same strokes are still on screen in the same order.
      const cur = edit.ink
      const next = kit.merge(merged, cur, added, erased)
      if (next.w !== cur.w || next.h !== cur.h || next.strokes.length !== cur.strokes.length ||
          next.strokes.some((s, i) => s.id !== cur.strokes[i].id)) put(next)
    }).catch(() => toast('The ink could not be saved'))
  }, [edit, added, erased, path, put, keepNow, kit])
  const save = useCallback(() => {
    keepNow()
    if (edit.timer) clearTimeout(edit.timer)
    edit.timer = setTimeout(flush, 500)
  }, [edit, flush, keepNow])
  // Changes an earlier page kept but could not save: back on the drawing
  // and saved now, merged into the file as any other change.
  useEffect(() => {
    if (edit.restored) return
    edit.restored = true
    const p = take(localStorage, kept)
    if (!p) return
    const r = replay(edit.ink, p)
    for (const id of r.added) added.add(id)
    for (const id of r.erased) erased.add(id)
    if (r.sized) edit.sized = true
    put(r.ink)
    flush()
  }, [edit, added, erased, kept, put, flush])
  // Leaving the page or the block: what is waiting is written at once.
  useEffect(() => {
    const away = () => { if (edit.timer) flush() }
    addEventListener('pagehide', away)
    return () => {
      removeEventListener('pagehide', away)
      away()
    }
  }, [edit, flush])
  // A file event can arrive before the save response. Wait for the
  // queue and skip only the version we know we wrote. An unknown
  // version (including a reconnection) always calls for a fresh read.
  const refresh = useCallback((etag?: string) => {
    void edit.chain.then(async () => {
      if (etag && etag === edit.etag) return
      if (added.size || erased.size || edit.sized) return save()
      if (gesture.current) { edit.stale = true; return }
      const before = edit.ink, read = ++edit.reading
      const file = await readInk(path, before)
      if (read !== edit.reading || before !== edit.ink || added.size || erased.size) return
      if (gesture.current) edit.stale = true
      else put({ ...file, w: Math.max(file.w, before.w), h: Math.max(file.h, before.h) })
    })
  }, [edit, added, erased, path, put, save, readInk])
  useEffect(() => followInk(path, refresh), [path, followInk, refresh])

  // record keeps an Op: undo, the next save, and the strokes on screen.
  const show = useCallback((op: Op) => {
    const cur = edit.ink
    put({ ...cur, strokes: applyOp(cur.strokes, op) })
  }, [edit, put])
  const track = (op: Op) => {
    for (const s of op.remove) { added.delete(s.id); erased.add(s.id) }
    for (const s of op.add) { erased.delete(s.id); added.add(s.id) }
    save()
  }
  const record = (op: Op, shown = false) => {
    if (!op.add.length && !op.remove.length) return
    if (!shown) show(op)
    track(op)
    history.push(op)
    bump()
  }
  const undo = () => {
    const op = history.undo()
    if (!op) return
    show(op)
    track(op)
    setSel([])
    bump()
  }
  const redo = () => {
    const op = history.redo()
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
    const cur = edit.ink
    const column = root.current?.parentElement?.clientWidth ?? 0
    if (column <= cur.w) return
    put({ ...cur, w: Math.round(column) })
    edit.sized = true
    save()
  }
  const taller = () => {
    put({ ...edit.ink, h: edit.ink.h + 200 })
    edit.sized = true
    save()
  }
  // Out of Draw the drawing takes no focus (a click there is the page
  // editor's, which selects the block), so the keys go back to the text.
  const toggleDrawing = () => {
    if (!edit.drawing) roomier()
    else {
      setSel([])
      if (root.current?.contains(document.activeElement)) (document.activeElement as HTMLElement).blur()
    }
    setDrawing(!edit.drawing)
  }

  // ----- pointer -----
  // at maps a screen point into the drawing's units; the drawing's box is
  // read once a frame, not at every event.
  const at = (x: number, y: number): [number, number] => {
    rect.current ??= svg.current!.getBoundingClientRect()
    return toInk(x, y, rect.current, edit.ink.w)
  }
  const scale = () => {
    rect.current ??= svg.current!.getBoundingClientRect()
    return edit.ink.w / (rect.current.width || 1)
  }
  const selected = (): Stroke[] => {
    const ids = new Set(edit.sel)
    return edit.ink.strokes.filter((s) => ids.has(s.id))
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
      const strokes = edit.ink.strokes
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
  // A new block view takes over a gesture in the same frame. Release
  // window listeners with the old view and never retain its scroll node.
  useLayoutEffect(() => {
    const g = edit.resume
    if (g) {
      edit.resume = undefined
      begin(g)
      if (g.kind === 'draw') looks(g.stroke)
      later()
    }
    return () => {
      const active = gesture.current
      if (!active) return
      end()
      if (active.kind === 'pan') return
      edit.resume = active
      requestAnimationFrame(() => { if (edit.resume === active) edit.resume = undefined })
    }
  }, []) // eslint-disable-line react-hooks/exhaustive-deps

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
      setSel(lassoPick(edit.ink.strokes, g.loop))
    } else if (g.kind === 'move') {
      selG.current?.removeAttribute('transform')
      const op = moveOp(selected(), g.dx, g.dy, strokeID)
      record(op)
      if (op.add.length) setSel(op.add.map((s) => s.id))
    } else if (g.kind === 'pan') {
      glide(g.el, g.v)
    }
    // A lasso, a scroll or a cancelled stroke can end without a save
    // to bring in a change that arrived during the gesture.
    if (edit.stale) { edit.stale = false; refresh() }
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
    setPop(false)
    if (type === 'touch') touches.add(e.pointerId)
    if (g) {
      // A pen landing on a finger's stroke: that stroke was the hand's.
      // A second finger joining one: the two are a scroll or a zoom.
      // Either way the finger's stroke goes.
      if (g.kind === 'draw' && g.type === 'touch' && (type === 'pen' || type === 'touch')) finish(g, true, true)
      if (type !== 'pen') return
    }
    if (type === 'pen' && !edit.drawing) {
      roomier()
      setDrawing(true)
    }
    const contact = Math.max(e.width || 0, e.height || 0)
    if (!mayDraw(type, { drawing: edit.drawing, penOnly: prefsRef.current.penOnly, penDown: false, touches: type === 'touch' ? touches.size : 0, contact })) {
      // Pen only: one finger scrolls the page (natively where the browser
      // tells stylus from finger).
      if (type === 'touch' && edit.drawing && prefsRef.current.penOnly && !stylusKnown && touches.size === 1) {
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
    const start = slot.start
    slot.start = undefined
    const pen = start?.pen
    if (start?.draw) {
      roomier()
      setDrawing(true)
    }
    if (!pen || pen.taken) return
    pen.taken = true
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

  // The panel sits under its button, inside the toolbar's width; a press
  // outside it or Escape closes it.
  useLayoutEffect(() => {
    if (!pop) return
    const b = styleBtn.current, p = popEl.current
    const bar = p?.parentElement
    if (!b || !p || !bar) return
    setPopLeft(Math.max(0, Math.min(b.offsetLeft, bar.clientWidth - p.offsetWidth)))
  }, [pop, prefs.tool])
  useEffect(() => {
    if (!pop) return
    const away = (e: PointerEvent) => {
      const t = e.target as Node
      if (!popEl.current?.contains(t) && !root.current?.querySelector('.ink-tools')?.contains(t)) setPop(false)
    }
    addEventListener('pointerdown', away, true)
    return () => removeEventListener('pointerdown', away, true)
  }, [pop])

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
    } else if ((e.key === 'Delete' || e.key === 'Backspace') && edit.sel.length) {
      e.preventDefault()
      deleteSelection()
    } else if (e.key === 'Escape') {
      if (pop) setPop(false)
      else if (edit.sel.length) setSel([])
      else if (edit.drawing) setDrawing(false)
    }
  }

  const tool = prefs.tool
  const pick = (t: Tool) => {
    // A second press on the chosen pen opens its colours and widths.
    if (t === prefsRef.current.tool && t !== 'lasso') setPop(!pop)
    else setPop(false)
    setPrefs({ tool: t })
    if (t !== 'lasso') setSel([])
  }
  const selSet = useMemo(() => new Set(sel), [sel])
  const selStrokes = useMemo(() => ink.strokes.filter((s) => selSet.has(s.id)), [ink, selSet])
  const box = boundsOf(selStrokes)
  const k = svg.current ? edit.ink.w / (svg.current.getBoundingClientRect().width || 1) : 1
  const { w, h } = ink
  const colours = tool === 'highlighter' ? highlightColors : inkColors
  const names = tool === 'highlighter' ? highlightColorNames : inkColorNames
  const widths = tool === 'highlighter' ? highlightWidths : penWidths
  const style = tool === 'highlighter' ? prefs.hl : prefs.pen
  const setStyle = (v: [number, number]) => setPrefs(tool === 'highlighter' ? { hl: v } : { pen: v })

  const styleLabel = tool === 'eraser' ? 'Eraser options' : 'Colour and width'
  const more = (b: HTMLElement) => {
    const r = b.getBoundingClientRect()
    setMenu({ x: r.right - 220, y: r.bottom + 4 })
  }
  return (
    <div ref={root} className={`ink-ed${drawing ? ' drawing' : ''}${prefs.penOnly ? ' pen-only' : ''}${stylusKnown ? ' stylus-known' : ''}`} tabIndex={drawing ? -1 : undefined} onKeyDown={keys}>
      <div className="ink-tools" role="toolbar" aria-label="Ink">
        <button type="button" className={drawing ? 'ink-tool ink-done' : 'ink-btn'} aria-pressed={drawing} aria-label="Draw" title={drawing ? 'Done drawing' : 'Draw'} onClick={toggleDrawing}>
          <Icon name={drawing ? 'check' : 'ink'} size={20} />{!drawing && <span>Draw</span>}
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
            {tool === 'lasso' ? (
              <button type="button" className="ink-tool" aria-label="Delete selection" title="Delete selection" disabled={!selStrokes.length} onClick={deleteSelection}>
                <Icon name="trash" size={20} />
              </button>
            ) : (
              <button ref={styleBtn} type="button" className={`ink-tool ink-style${pop ? ' on' : ''}`} aria-label={styleLabel} title={styleLabel} aria-expanded={pop} onClick={() => setPop(!pop)}>
                {tool === 'eraser'
                  ? <Icon name={prefs.whole ? 'eraser' : 'eraserPart'} size={20} />
                  : <span className="ink-dot" style={{ background: colours[style[0]], width: dotSize(widths[style[1]], tool), height: dotSize(widths[style[1]], tool) }} />}
              </button>
            )}
            <IconButton icon="undo" label="Undo" disabled={!history.canUndo} onClick={undo} />
            <IconButton icon="redo" label="Redo" className="icon-btn ink-redo" disabled={!history.canRedo} onClick={redo} />
          </>
        )}
        <span className="grow" />
        <IconButton icon="more" label="More ink actions" aria-haspopup="menu" onClick={(e) => more(e.currentTarget)} />
        {pop && drawing && tool !== 'lasso' && (
          <div ref={popEl} className="popover ink-pop" data-surface="popover" role="group" aria-label={styleLabel} style={{ left: popLeft }}>
            {tool === 'eraser' ? (
              <div className="ink-pop-row">
                <button type="button" className={`ink-btn${prefs.whole ? ' on' : ''}`} aria-pressed={prefs.whole} onClick={() => setPrefs({ whole: true })}>Whole strokes</button>
                <button type="button" className={`ink-btn${prefs.whole ? '' : ' on'}`} aria-pressed={!prefs.whole} onClick={() => setPrefs({ whole: false })}>Part</button>
              </div>
            ) : (
              <>
                <div className="ink-pop-row" role="group" aria-label="Colour">
                  {colours.map((c, i) => (
                    <button key={c} type="button" className={`ink-color${style[0] === i ? ' on' : ''}`} aria-label={names[i]} aria-pressed={style[0] === i} title={names[i]}
                      onClick={() => setStyle([i, style[1]])}><span style={{ background: c }} /></button>
                  ))}
                </div>
                <div className="ink-pop-row" role="group" aria-label="Width">
                  {widths.map((s, i) => (
                    <button key={s} type="button" className={`ink-width${style[1] === i ? ' on' : ''}`} aria-label={widthNames[i]} aria-pressed={style[1] === i} title={widthNames[i]}
                      onClick={() => setStyle([style[0], i])}><span style={{ width: dotSize(s, tool), height: dotSize(s, tool) }} /></button>
                  ))}
                </div>
              </>
            )}
          </div>
        )}
      </div>
      {menu && (
        <RowMenu at={menu} close={() => setMenu(null)} actions={[
          { label: 'Redo', icon: 'redo', run: redo, hidden: !drawing || !history.canRedo },
          { label: 'Pen only', icon: 'pencil', checked: prefs.penOnly, run: () => setPrefs({ penOnly: !prefsRef.current.penOnly }) },
          'sep',
          { label: 'Make the drawing taller', icon: 'chevronDown', run: taller },
          { label: 'Remove the drawing', icon: 'trash', danger: true, run: onRemove },
        ]} />
      )}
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

// dotSize is how large a width's dot is drawn in the toolbar: the pen's
// widths a little larger than drawn, the highlighter's smaller, so every
// dot fits its button.
const dotSize = (w: number, tool: Tool) => Math.min(20, Math.max(4, w * (tool === 'highlighter' ? 0.7 : 2.4)))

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
