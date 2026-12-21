// What the editor draws over the picture: the crop frame with its
// handles, the drawings and redaction boxes (and the drawing itself with
// the pointer), and the watermark as it will sit on the result. All in
// fractions of the straightened picture (editState.ts), on the same
// element as the canvas, so they scale with it.
import { createElement, useRef, useState, type PointerEvent as ReactPointerEvent } from 'react'
import { aspectRatio, shapeParts, type Edit, type Rect, type Shape, type Watermark as Mark } from './editState'
import type { Pen } from './panels'

const MIN = 0.03

type SetEdit = (p: Partial<Edit>, merge?: boolean) => void

// at is a pointer's position as fractions of an element.
function at(e: { clientX: number; clientY: number }, el: Element): [number, number] {
  const r = el.getBoundingClientRect()
  return [Math.min(1, Math.max(0, (e.clientX - r.left) / r.width)), Math.min(1, Math.max(0, (e.clientY - r.top) / r.height))]
}

type Handle = 'move' | 'n' | 's' | 'e' | 'w' | 'ne' | 'nw' | 'se' | 'sw'

// CropOverlay is the crop frame: drag it to move, drag a corner or an edge
// to resize; a fixed ratio keeps its shape (corners only then). Drawn
// with HTML over the canvas, so the handles keep their size at any zoom.
export function CropOverlay({ edit, frame, set }: { edit: Edit; frame: [number, number]; set: SetEdit }) {
  const layer = useRef<HTMLDivElement>(null)
  const drag = useRef<{ h: Handle; p0: [number, number]; c0: Rect } | null>(null)
  const ratio = aspectRatio(edit.aspect, frame[0], frame[1])
  const c = edit.crop
  const down = (h: Handle) => (e: ReactPointerEvent) => {
    e.stopPropagation()
    e.preventDefault()
    layer.current!.setPointerCapture(e.pointerId)
    drag.current = { h, p0: at(e, layer.current!), c0: c }
    set({}, false) // one undo step per drag
  }
  const move = (e: ReactPointerEvent) => {
    const d = drag.current
    if (!d) return
    const [x, y] = at(e, layer.current!)
    set({ crop: resize(d.c0, d.h, x - d.p0[0], y - d.p0[1], ratio, frame) }, true)
  }
  const up = () => { drag.current = null }
  const handles: Handle[] = ratio ? ['nw', 'ne', 'sw', 'se'] : ['nw', 'n', 'ne', 'e', 'se', 's', 'sw', 'w']
  const pct = (v: number) => `${v * 100}%`
  const frameStyle = { left: pct(c.x), top: pct(c.y), width: pct(c.w), height: pct(c.h) }
  return (
    <div ref={layer} className="ed-crop" onPointerMove={move} onPointerUp={up} onPointerCancel={up} aria-label="Crop">
      <div className="ed-crop-shade" aria-hidden><div style={frameStyle} /></div>
      <div className="ed-crop-frame" data-testid="crop-frame" onPointerDown={down('move')} style={frameStyle}>
        {handles.map((h) => <span key={h} className={`ed-crop-handle h-${h}`} data-handle={h} onPointerDown={down(h)} />)}
      </div>
    </div>
  )
}

// resize moves one side or corner of the crop (or all of it) by dx, dy,
// keeping it inside the picture, at least MIN, and at the ratio.
export function resize(c0: Rect, h: Handle, dx: number, dy: number, ratio: number | null, frame: [number, number]): Rect {
  if (h === 'move') {
    return { ...c0, x: Math.min(1 - c0.w, Math.max(0, c0.x + dx)), y: Math.min(1 - c0.h, Math.max(0, c0.y + dy)) }
  }
  let x0 = c0.x
  let y0 = c0.y
  let x1 = c0.x + c0.w
  let y1 = c0.y + c0.h
  if (h.includes('w')) x0 = Math.min(x1 - MIN, Math.max(0, x0 + dx))
  if (h.includes('e')) x1 = Math.max(x0 + MIN, Math.min(1, x1 + dx))
  if (h.includes('n')) y0 = Math.min(y1 - MIN, Math.max(0, y0 + dy))
  if (h.includes('s')) y1 = Math.max(y0 + MIN, Math.min(1, y1 + dy))
  if (ratio) {
    // Project the pointer onto the locked diagonal (ratio, 1) in pixels.
    // Either axis can move the corner. Keep its opposite fixed and limit
    // the result to the available space on both axes.
    const [fw, fh] = frame
    const wanted = ((x1 - x0) * fw * ratio + (y1 - y0) * fh) / (ratio * ratio + 1)
    const roomX = h.includes('w') ? x1 : 1 - x0
    const roomY = h.includes('n') ? y1 : 1 - y0
    const height = Math.min(roomX * fw / ratio, roomY * fh, Math.max(wanted, MIN * fw / ratio, MIN * fh))
    const w = Math.min(roomX, height * ratio / fw)
    const hgt = Math.min(roomY, height / fh)
    if (h.includes('w')) x0 = x1 - w
    else x1 = x0 + w
    if (h.includes('n')) y0 = y1 - hgt
    else y1 = y0 + hgt
  }
  return { x: x0, y: y0, w: x1 - x0, h: y1 - y0 }
}

// MarkupLayer shows the drawings and boxes; while the Markup tool is
// open, the pointer draws the chosen kind (a text asks for its words).
export function MarkupLayer({ edit, frame, active, pen, set }: { edit: Edit; frame: [number, number]; active: boolean; pen: Pen; set: SetEdit }) {
  const ref = useRef<SVGSVGElement>(null)
  const [draft, setDraft] = useState<Shape | Rect | null>(null)
  const [asking, setAsking] = useState<[number, number] | null>(null)
  const [words, setWords] = useState('')
  const [fw, fh] = frame
  const down = (e: ReactPointerEvent) => {
    if (!active) return
    // A text asks for its words on the click that follows, so the field
    // keeps the focus the click would otherwise take back.
    if (pen.kind === 'text') return
    const [x, y] = at(e, ref.current!)
    ;(e.currentTarget as Element).setPointerCapture(e.pointerId)
    if (pen.kind === 'pen') setDraft({ kind: 'pen', points: [[x, y]], color: pen.color, width: pen.width })
    else if (pen.kind === 'arrow') setDraft({ kind: 'arrow', x1: x, y1: y, x2: x, y2: y, color: pen.color, width: pen.width })
    else setDraft({ x, y, w: 0, h: 0, ...(pen.kind === 'box' ? { kind: 'box', color: pen.color, width: pen.width } : {}) } as Shape | Rect)
  }
  const move = (e: ReactPointerEvent) => {
    if (!draft) return
    const [x, y] = at(e, ref.current!)
    if ('kind' in draft && draft.kind === 'pen') setDraft({ ...draft, points: [...draft.points, [x, y]] })
    else if ('kind' in draft && draft.kind === 'arrow') setDraft({ ...draft, x2: x, y2: y })
    else setDraft({ ...(draft as Rect), w: x - (draft as Rect).x, h: y - (draft as Rect).y })
  }
  const up = () => {
    if (!draft) return
    setDraft(null)
    if ('kind' in draft && (draft.kind === 'pen' || draft.kind === 'arrow')) {
      if (draft.kind === 'pen' && draft.points.length < 2) return
      set({ shapes: [...edit.shapes, draft] })
      return
    }
    const r = norm(draft as Rect)
    if (r.w < 0.005 || r.h < 0.005) return
    if ('kind' in draft) set({ shapes: [...edit.shapes, { ...(draft as Shape & Rect), ...r }] })
    else set({ redactions: [...edit.redactions, r] })
  }
  const shown = draft && 'kind' in draft ? [...edit.shapes, draft as Shape] : edit.shapes
  const box = draft && !('kind' in draft) ? norm(draft as Rect) : null
  return (
    <>
      <svg ref={ref} className={`ed-markup${active ? ' active' : ''}`} viewBox={`0 0 ${fw} ${fh}`} preserveAspectRatio="none"
        onPointerDown={down} onPointerMove={move} onPointerUp={up} onPointerCancel={up} data-testid="markup"
        onClick={(e) => { if (active && pen.kind === 'text') setAsking(at(e, ref.current!)) }}>
        {shapeParts(shown, fw, fh).map((p, i) => createElement(p.tag, { key: i, ...reactAttrs(p.attrs) }, p.text))}
        {[...edit.redactions, ...(box ? [box] : [])].map((r, i) => <rect key={'r' + i} x={r.x * fw} y={r.y * fh} width={r.w * fw} height={r.h * fh} fill="#000" />)}
      </svg>
      {asking && (
        <form className="ed-ask" style={{ left: `${asking[0] * 100}%`, top: `${asking[1] * 100}%` }}
          onSubmit={(e) => {
            e.preventDefault()
            if (words.trim()) set({ shapes: [...edit.shapes, { kind: 'text', x: asking[0], y: asking[1], text: words.trim(), color: pen.color, size: pen.width * 8 }] })
            setAsking(null)
            setWords('')
          }}>
          <input aria-label="Text" value={words} onChange={(e) => setWords(e.target.value)} autoFocus onBlur={() => setAsking(null)} />
        </form>
      )}
    </>
  )
}

// reactAttrs turns SVG attribute names into React's (stroke-width to
// strokeWidth).
const reactAttrs = (a: Record<string, string | number>) => Object.fromEntries(Object.entries(a).map(([k, v]) => [k.replace(/-(\w)/g, (_, c: string) => c.toUpperCase()), v]))

const norm = (r: Rect): Rect => ({ x: Math.min(r.x, r.x + r.w), y: Math.min(r.y, r.y + r.h), w: Math.abs(r.w), h: Math.abs(r.h) })

// Watermark draws the mark as the server places it (imageops/src/ops.rs,
// watermark): its width a fraction of the picture's, a margin of 3% of
// the shorter side, in a corner, the middle or tiled.
// Position it before resizing, as the engine does. Padding belongs to the
// outer canvas, and stretching scales the mark along with the picture.
export function Watermark({ mark, w, h, scaledWidth, scaledHeight }: { mark: Mark; w: number; h: number; scaledWidth: number; scaledHeight: number }) {
  const [aspect, setAspect] = useState(1)
  if (!mark.text?.trim() && !mark.file) return null
  const mw = w * mark.size
  const text = mark.text?.trim() ?? ''
  const n = [...text].length || 1
  const mh = mark.file ? mw / aspect : mw * 130 / (n * 60)
  const margin = Math.round(Math.min(w, h) * 0.03)
  const one = (x: number, y: number, key: number) => mark.file
    ? <img key={key} src={mark.file.url} alt="" onLoad={(e) => setAspect(e.currentTarget.naturalWidth / e.currentTarget.naturalHeight)}
        style={{ position: 'absolute', left: x, top: y, width: mw, height: mh, opacity: mark.opacity }} />
    : <svg key={key} viewBox={`0 0 ${n * 60} 130`} style={{ position: 'absolute', left: x, top: y, width: mw, height: mh, opacity: mark.opacity }} aria-hidden>
        <text x="3" y="103" fontFamily="DejaVu Sans, sans-serif" fontWeight="bold" fontSize="100" textLength={n * 60 - 6} lengthAdjust="spacingAndGlyphs" fill="#000" fillOpacity="0.35">{text}</text>
        <text x="0" y="100" fontFamily="DejaVu Sans, sans-serif" fontWeight="bold" fontSize="100" textLength={n * 60 - 6} lengthAdjust="spacingAndGlyphs" fill={mark.color}>{text}</text>
      </svg>
  const spots: [number, number][] = []
  if (mark.anchor === 'tile') {
    for (let y = margin; y < h && spots.length < 400; y += mh + margin * 4) {
      for (let x = margin; x < w && spots.length < 400; x += mw + margin * 4) spots.push([x, y])
    }
  } else {
    const a = mark.anchor
    const x = a.endsWith('l') ? margin : a.endsWith('r') ? w - mw - margin : (w - mw) / 2
    const y = a.startsWith('t') ? margin : a.startsWith('b') ? h - mh - margin : (h - mh) / 2
    spots.push([x, y])
  }
  return <div className="ed-mark" aria-hidden style={{ width: w, height: h, transform: `scale(${scaledWidth / w}, ${scaledHeight / h})` }}>
    {spots.map(([x, y], i) => one(x, y, i))}
  </div>
}
