// Make a collage of the pictures chosen in Files: an arrangement for
// their number, the sheet's shape, the gap, corners and background, and
// each picture moved and zoomed in its cell. Press a picture to choose
// it; dragging the chosen one moves it in its cell (two fingers or the
// wheel zoom it), dragging another carries it to the cell it is dropped
// on, and Swap does the same by pressing. Saved as a new picture beside
// them, drawn in a worker (collage.worker.ts); the pictures themselves
// are never changed. Laid out as the picture editor is (editor.css).
import { useEffect, useMemo, useRef, useState, type KeyboardEvent, type PointerEvent as ReactPointerEvent } from 'react'
import type { SelectionDialogProps } from '../../../../shell/modules'
import { useMedia } from '../../../../lib/media'
import { useBackCloses } from '../../../../lib/viewport'
import { ApiError } from '../../../../api/client'
import { EditorBar } from '../../../../ui/editorbar'
import { Icon } from '../../../../ui/icons'
import { ask, Button, Dialog, ErrorText, Field, IconButton, toast, useAction } from '../../../../ui/ui'
import { filesApi, urls, type Item } from '../../fapi'
import { join, parent } from '../../paths'
import { folderWords, uniqueName } from '../../names'
import { Choice, Colours, Slider } from '../controls'
import { drawCollage } from './draw'
import { cells, layoutsFor, MIDDLE, pan, placed, SHAPES, swapped, zoomed, ZOOM, type Box, type Layout, type Shape, type Size, type View } from './layout'
import '../editor.css'
import './collage.css'

const NAMES: [Shape, string][] = [['square', 'Square'], ['portrait', 'Portrait'], ['landscape', 'Landscape']]

const v = (it: Item) => '&v=' + encodeURIComponent(it.etag)

function show(dialog: HTMLDialogElement | null) {
  if (!dialog) return
  dialog.showModal()
  return () => dialog.close()
}

export function Collage({ items, onDone, onClose }: SelectionDialogProps) {
  const phone = useMedia('(max-width: 720px)')
  const [order, setOrder] = useState(items)
  const [views, setViews] = useState<Record<number, View>>({})
  const [layout, setLayout] = useState(0)
  const [shape, setShape] = useState<Shape>('square')
  const [gap, setGap] = useState(2)
  const [round, setRound] = useState(0)
  const [background, setBackground] = useState('#ffffff')
  const [chosen, setChosen] = useState<number | null>(null)
  const [swapping, setSwapping] = useState(false)
  const [naming, setNaming] = useState(false)
  const [touched, setTouched] = useState(false)
  const changed = () => setTouched(true)

  const layouts = useMemo(() => layoutsFor(items.length), [items.length])
  const sheet = SHAPES[shape]
  // The gap and the corners are hundredths of the sheet's shorter side.
  const part = Math.min(sheet.w, sheet.h) / 100
  const boxes = cells(layouts[layout], sheet, gap * part)
  const viewOf = (it: Item) => views[it.id] ?? MIDDLE

  const close = async () => {
    if (touched && !(await ask('The collage has not been saved.', 'Discard collage'))) return
    onClose()
  }
  useBackCloses(true, () => {
    if (!touched) return onClose()
    void close()
    return false
  }, true)
  const swap = (a: number, b: number) => {
    if (a === b) return
    setOrder((o) => swapped(o, a, b))
    changed()
  }

  const stop = useRef<AbortController>(undefined)
  useEffect(() => () => stop.current?.abort(), [])
  const [done, setDone] = useState(0)
  const save = useAction(async (name: string) => {
    stop.current = new AbortController()
    setDone(0)
    const blob = await drawCollage({
      ...sheet, background, round: round * part,
      // The server's copy, as large as the cell shows it: 2048 pixels on
      // the longer side are enough but for a large cell or a zoomed one.
      pictures: order.map((it, i) => {
        const large = Math.max(boxes[i].w, boxes[i].h) * viewOf(it).zoom > 1600
        return { url: urls.preview(it.path, large ? 4096 : 2048) + v(it), cell: boxes[i], view: viewOf(it) }
      }),
    }, setDone, stop.current.signal)
    const dir = parent(items[0].path)
    const taken = (await filesApi.list(dir)).children.map((i) => i.name)
    const it = await filesApi.create(join(dir, uniqueName(`${name}.jpg`, taken)), blob)
    toast(`Saved as ${it.name}`)
    onDone()
    onClose()
  })
  const it = chosen === null ? null : order[chosen]

  return (
    <dialog ref={show} className="ed" data-surface="dialog" aria-label="Make a collage"
      onCancel={(e) => { if (e.target === e.currentTarget) { e.preventDefault(); void close() } }}>
      <div className="ed-bar" data-surface="toolbar">
        <EditorBar lead={<IconButton icon="x" label="Close" onClick={() => void close()} />}
          title={<><Icon name="collage" size={24} /><span className="ed-name">Collage</span><span className="ed-status">{items.length} pictures</span></>}>
          <Button kind="primary" icon="save" onClick={() => setNaming(true)}>Save</Button>
        </EditorBar>
      </div>
      <div className="ed-main co">
        <Sheet order={order} sheet={sheet} boxes={boxes} background={background} round={round * part} viewOf={viewOf} chosen={chosen} swapping={swapping} small={phone || items.length > 6}
          onChoose={(i) => {
            if (swapping && chosen !== null && i !== null) swap(chosen, i)
            setSwapping(false)
            setChosen(i)
          }}
          onSwap={(a, b) => { swap(a, b); setChosen(b) }}
          onView={(id, view) => { setViews((x) => ({ ...x, [id]: view })); changed() }} />
        <aside className="ed-panel" aria-label="Collage" data-surface="panel">
          <div className="ed-tool">
            <div className="ed-group">
              {it && chosen !== null && (
                <div className="co-picture">
                  <Slider label="Zoom" min={100} max={ZOOM * 100} value={Math.round(viewOf(it).zoom * 100)}
                    onChange={(z) => { setViews((x) => ({ ...x, [it.id]: { ...viewOf(it), zoom: Math.max(1, z / 100) } })); changed() }} />
                  <Button type="button" icon="swap" aria-pressed={swapping} className={swapping ? 'on' : ''} onClick={() => setSwapping(!swapping)}>Swap</Button>
                </div>
              )}
              <div className="co-layouts" role="radiogroup" aria-label="Layout">
                {layouts.map((l, i) => (
                  <button key={i} type="button" role="radio" aria-checked={i === layout} aria-label={`Layout ${i + 1}`} className={i === layout ? 'on' : ''} onClick={() => { setLayout(i); changed() }}>
                    <Small layout={l} sheet={sheet} />
                  </button>
                ))}
              </div>
              <Choice label="Shape" value={shape} options={NAMES} onChange={(s) => { setShape(s); changed() }} />
              <Slider label="Gap" min={0} max={10} value={gap} onChange={(n) => { setGap(n); changed() }} />
              <Slider label="Round corners" min={0} max={20} value={round} onChange={(n) => { setRound(n); changed() }} />
              <div className="co-back"><span>Background</span>
                <Colours label="Background" value={background} onChange={(c) => { setBackground(c); changed() }} onOther={(c) => { setBackground(c); changed() }} />
              </div>
            </div>
          </div>
        </aside>
      </div>
      {naming && (
        <SaveAs folder={parent(items[0].path)} size={sheet} busy={save.busy} sending={save.busy && done >= items.length} state={save.busy ? (done < items.length ? `Drawing ${done} of ${items.length}` : 'Saving') : ''} error={save.error}
          onClose={() => { stop.current?.abort(); setNaming(false) }} onSave={(name) => void save.run(name)} />
      )}
    </dialog>
  )
}

// Small is an arrangement as its button shows it.
function Small({ layout, sheet }: { layout: Layout; sheet: Size }) {
  const k = 40 / Math.max(sheet.w, sheet.h)
  const s = { w: sheet.w * k, h: sheet.h * k }
  return (
    <svg width={s.w} height={s.h} viewBox={`0 0 ${s.w} ${s.h}`} aria-hidden>
      {cells(layout, s, 2).map((c, i) => <rect key={i} x={c.x} y={c.y} width={c.w} height={c.h} rx="1" fill="currentColor" />)}
    </svg>
  )
}

// SaveAs asks for the name. sending: the file is on its way, and there is
// nothing left to cancel.
function SaveAs({ folder, size, busy, sending, state, error, onClose, onSave }: { folder: string; size: Size; busy: boolean; sending: boolean; state: string; error: unknown; onClose: () => void; onSave: (name: string) => void }) {
  const [name, setName] = useState('Collage')
  return (
    <Dialog open title="Save collage" onClose={() => { if (!sending) onClose() }}>
      <form className="stack" onSubmit={(e) => { e.preventDefault(); if (name.trim()) onSave(name.trim()) }}>
        <Field label="Name" value={name} required maxLength={240} onChange={(e) => setName(e.target.value)} autoFocus />
        <p className="muted co-state" role="status">{state || `JPEG, ${size.w} × ${size.h} px, in ${folderWords(folder)}`}</p>
        {error instanceof ApiError || !error ? <ErrorText error={error} /> : <div className="error-text" role="alert">{(error as Error).message}</div>}
        <div className="actions">
          <Button type="button" disabled={sending} onClick={onClose}>Cancel</Button>
          <Button kind="primary" type="submit" busy={busy} disabled={!name.trim()}>Save</Button>
        </div>
      </form>
    </Dialog>
  )
}

type Held = { i: number; x: number; y: number; how: 'move' | 'carry'; moved: boolean; view: View; apart: number }

// Sheet is the collage on the stage, fitted to it, with what the pointer
// does to its pictures.
function Sheet({ order, sheet, boxes, background, round, viewOf, chosen, swapping, small, onChoose, onSwap, onView }: {
  order: Item[]; sheet: Size; boxes: Box[]; background: string; round: number; viewOf: (it: Item) => View; chosen: number | null; swapping: boolean; small: boolean
  onChoose: (i: number | null) => void; onSwap: (a: number, b: number) => void; onView: (id: number, v: View) => void
}) {
  const stage = useRef<HTMLDivElement>(null)
  const [room, setRoom] = useState<Size>({ w: 0, h: 0 })
  const [sizes, setSizes] = useState<Record<number, Size>>({})
  useEffect(() => {
    const el = stage.current!
    // On the next frame, as the editor's stage (../Editor.tsx).
    const ro = new ResizeObserver(() => requestAnimationFrame(() => setRoom({ w: el.clientWidth, h: el.clientHeight })))
    ro.observe(el)
    return () => ro.disconnect()
  }, [])
  const k = Math.max(0, Math.min((room.w - 32) / sheet.w, (room.h - 32) / sheet.h))
  const cellOf = (i: number): Size => ({ w: boxes[i].w * k, h: boxes[i].h * k })

  const fingers = useRef(new Map<number, { x: number; y: number }>())
  const held = useRef<Held | null>(null)
  const [carry, setCarry] = useState<{ from: number; dx: number; dy: number; over: number | null } | null>(null)
  const apart = () => {
    const [a, b] = [...fingers.current.values()]
    return b ? Math.hypot(a.x - b.x, a.y - b.y) : 0
  }
  const under = (x: number, y: number) => {
    const el = document.elementsFromPoint(x, y).find((e) => e instanceof HTMLElement && e.dataset.cell !== undefined && Number(e.dataset.cell) !== held.current?.i) as HTMLElement | undefined
    return el ? Number(el.dataset.cell) : null
  }
  const down = (i: number) => (e: ReactPointerEvent<HTMLElement>) => {
    if (e.button) return
    fingers.current.set(e.pointerId, { x: e.clientX, y: e.clientY })
    e.currentTarget.setPointerCapture(e.pointerId)
    // A second finger zooms the picture the first is on, from here.
    const h = held.current
    if (h) {
      held.current = { ...h, how: 'move', view: viewOf(order[h.i]), apart: apart(), moved: true }
      setCarry(null)
      if (h.i !== chosen && !swapping) onChoose(h.i)
      return
    }
    held.current = { i, x: e.clientX, y: e.clientY, how: i === chosen && !swapping ? 'move' : 'carry', moved: false, view: viewOf(order[i]), apart: 0 }
  }
  const move = (e: ReactPointerEvent) => {
    const h = held.current
    if (!h || !fingers.current.has(e.pointerId)) return
    fingers.current.set(e.pointerId, { x: e.clientX, y: e.clientY })
    const it = order[h.i]
    const pic = sizes[it.id]
    if (h.apart && fingers.current.size === 2) {
      if (pic) onView(it.id, zoomed(pic, cellOf(h.i), h.view, h.view.zoom * apart() / h.apart))
      return
    }
    const [dx, dy] = [e.clientX - h.x, e.clientY - h.y]
    // A finger is never quite still: a tap chooses and moves nothing.
    if (!h.moved && Math.hypot(dx, dy) < 6) return
    h.moved = true
    if (h.how === 'carry') setCarry({ from: h.i, dx, dy, over: under(e.clientX, e.clientY) })
    else if (pic && !h.apart) onView(it.id, pan(pic, cellOf(h.i), h.view, dx, dy))
  }
  const up = (e: ReactPointerEvent) => {
    fingers.current.delete(e.pointerId)
    const h = held.current
    if (!h || fingers.current.size) return
    held.current = null
    setCarry(null)
    if (e.type === 'pointercancel') return
    if (!h.moved) onChoose(h.i === chosen ? (swapping ? h.i : null) : h.i)
    else if (h.how === 'carry') {
      const to = under(e.clientX, e.clientY)
      if (to !== null && to !== h.i) onSwap(h.i, to)
    }
  }
  const zoomBy = (i: number, by: number) => {
    const it = order[i]
    const pic = sizes[it.id]
    if (pic) onView(it.id, zoomed(pic, cellOf(i), viewOf(it), viewOf(it).zoom * by))
  }
  // The wheel over the chosen picture zooms it. React listens to wheels
  // passively, which cannot keep the browser from zooming the page.
  const wheel = useRef<(e: WheelEvent) => void>(undefined)
  wheel.current = (e) => {
    if (chosen === null || !(e.target instanceof Element) || e.target.closest('[data-cell]')?.getAttribute('data-cell') !== String(chosen)) return
    e.preventDefault()
    zoomBy(chosen, Math.exp(-e.deltaY / 400))
  }
  useEffect(() => {
    const el = stage.current!
    const on = (e: WheelEvent) => wheel.current?.(e)
    el.addEventListener('wheel', on, { passive: false })
    return () => el.removeEventListener('wheel', on)
  }, [])
  const keys = (i: number) => (e: KeyboardEvent) => {
    const it = order[i]
    const by = { ArrowLeft: [20, 0], ArrowRight: [-20, 0], ArrowUp: [0, 20], ArrowDown: [0, -20] }[e.key]
    if (e.key === 'Enter' || e.key === ' ') onChoose(i === chosen && !swapping ? null : i)
    else if (i !== chosen) return
    else if (by && sizes[it.id]) onView(it.id, pan(sizes[it.id], cellOf(i), viewOf(it), by[0], by[1]))
    else if (e.key === '+' || e.key === '=') zoomBy(i, 1.1)
    else if (e.key === '-') zoomBy(i, 1 / 1.1)
    else return
    e.preventDefault()
  }

  return (
    <div className="ed-stage" ref={stage} onPointerDown={(e) => { if (e.target === e.currentTarget) onChoose(null) }}>
      <div className="co-sheet" data-testid="collage" style={{ width: sheet.w * k, height: sheet.h * k, background }}>
        {order.map((it, i) => {
          const c = boxes[i]
          const pic = sizes[it.id]
          const p = pic && placed(pic, cellOf(i), viewOf(it))
          const from = carry?.from === i
          return (
            <div key={it.id} data-cell={i} role="button" tabIndex={0} aria-pressed={i === chosen} aria-label={it.name}
              className={`co-cell${i === chosen ? ' on' : ''}${from ? ' carried' : ''}${carry?.over === i || (swapping && i !== chosen) ? ' target' : ''}`}
              style={{ left: c.x * k, top: c.y * k, width: c.w * k, height: c.h * k, borderRadius: round * k, transform: from ? `translate(${carry!.dx}px, ${carry!.dy}px) scale(.9)` : undefined }}
              onPointerDown={down(i)} onPointerMove={move} onPointerUp={up} onPointerCancel={up} onKeyDown={keys(i)}>
              <img src={urls.preview(it.path, small ? 512 : 1024) + v(it)} alt="" draggable={false}
                style={p ? { left: p.x, top: p.y, width: p.w, height: p.h } : { visibility: 'hidden' }}
                onLoad={(e) => { const { naturalWidth: w, naturalHeight: h } = e.currentTarget; setSizes((s) => ({ ...s, [it.id]: { w, h } })) }} />
            </div>
          )
        })}
      </div>
    </div>
  )
}
