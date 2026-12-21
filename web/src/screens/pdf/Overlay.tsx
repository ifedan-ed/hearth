// Boxes drawn over pages: redaction marks, the picture selected in the
// Edit mode (with its handles), form fields being placed, the box being
// dragged. They live in a
// layer of their own beside pdf.js's pages, inside the same scrolling
// element, placed by each page's position and current scale. (Not inside
// the pages' elements: pdf.js removes those when a new version opens, and
// React's nodes must never be taken out from under it.)
import { useRef, type KeyboardEvent as ReactKeyboardEvent, type PointerEvent as ReactPointerEvent, type ReactNode } from 'react'
import type { PDFViewer } from 'pdfjs-dist/web/pdf_viewer.mjs'
import { dragged, type Corner } from './pictures'
import { scaleOf, type Box } from './viewer'

export type Shape = {
  key: string
  page: number
  box: Box
  kind: 'mark' | 'picture' | 'hover' | 'cropping' | 'draft' | 'match' | 'field' | 'place' | 'placed' | 'newtext' | 'proposal' | 'skipped' | 'signed'
  label?: string
  // onClick gets whether Shift was held (Prepare form adds to its
  // selection so).
  onClick?: (e: { shiftKey: boolean }) => void
  // onMove makes the shape movable (drag it) and resizable (drag its
  // corner); it gets the new box in points as the pointer moves, and
  // onDone once it is let go. Fill & Sign's places, the Edit mode's
  // selected picture.
  onMove?: (b: Box) => void
  onDone?: () => void
  // corners: a handle on each of the four corners (a picture) instead of
  // the one at the bottom right; keep holds the box's shape as a corner
  // moves; within bounds the corners (a crop stays inside its picture).
  corners?: { keep: boolean; within?: Box }
  // onKey takes the keys while the shape has the focus (the selected
  // picture's arrows and Delete).
  onKey?: (e: ReactKeyboardEvent) => void
  // focus: the shape takes the focus back when it is shown again and the
  // focus had nowhere else to be (takeFocus).
  focus?: boolean
  // children are drawn inside (a placed signature or text, as a preview).
  children?: ReactNode
}

// drag follows a pointer from a shape (or one of its corners, resize)
// and reports the moved box in points: screen pixels divided by the
// page's scale k. A press that never moved reports nothing (a click on a
// picture that is already selected moves nothing).
function drag(e: ReactPointerEvent, s: Shape, k: number, corner: Corner | 'one' | null) {
  e.preventDefault()
  e.stopPropagation()
  const el = e.currentTarget as HTMLElement
  // The moves keep coming to the shape when the pointer outruns it (an
  // event made by a test has no pointer to capture).
  try { el.setPointerCapture(e.pointerId) } catch { /* no such pointer */ }
  const x0 = e.clientX, y0 = e.clientY
  const [a, b, c, d] = s.box
  let moved = false
  const move = (m: PointerEvent) => {
    const dx = (m.clientX - x0) / k, dy = (m.clientY - y0) / k
    if (!moved && Math.hypot(m.clientX - x0, m.clientY - y0) < 3) return
    moved = true
    if (corner === 'one') s.onMove!([a, b, Math.max(a + 12, c + dx), Math.max(b + 8, d + dy)])
    else s.onMove!(dragged(s.box, dx, dy, corner, !!s.corners?.keep, s.corners?.within))
  }
  const up = () => {
    el.removeEventListener('pointermove', move)
    el.removeEventListener('pointerup', up)
    el.removeEventListener('pointercancel', up)
    if (moved) s.onDone?.()
  }
  el.addEventListener('pointermove', move)
  el.addEventListener('pointerup', up)
  el.addEventListener('pointercancel', up)
}

const cornerNames: Corner[] = ['nw', 'ne', 'sw', 'se']

// takeFocus focuses a shape as it is put on the page, unless the focus is
// on something else. A shape is taken off while its page is drawn again
// from a new version (the page's element is not there for a moment) and
// put back as a new element: the focus it had went to the body with it
// (Safari's engine draws later than Chromium, so the selected picture
// added from the picker lost the keyboard there; pdf-edit.spec "one
// Edit mode"). One function for every render, so React calls it only as
// the element comes and goes.
function takeFocus(el: HTMLElement | null) {
  const now = document.activeElement
  if (el && (now === null || now === document.body)) el.focus({ preventScroll: true })
}

/** Shapes over the pages; tick changes when the layout does. */
export function Overlay({ viewer, shapes }: { viewer: PDFViewer | null; shapes: Shape[]; tick: number }) {
  // Where each shape's page was last drawn: while a new version of the
  // file draws its page again (its element is gone for a moment) the
  // shape stays there, rather than being taken off and put back as new.
  // Taken off, whatever it held was drawn anew: a field's properties
  // lost a limit being typed into them in that moment, and the focus
  // (pdf-forms.spec "field rules", Firefox and Safari's engine,
  // 2026-12-11).
  const lastAt = useRef(new Map<number, { x: number; y: number; k: number }>()).current
  if (!viewer) return null
  return (
    // data-own-layout: the phone rules (styles.css) leave these boxes the
    // size of the lines and fields they mark.
    <div className="pdf-overlay" data-own-layout>
      {shapes.map((s) => {
        const view = viewer.getPageView(s.page - 1)
        const div = view?.div as HTMLElement | undefined
        let at = lastAt.get(s.page)
        if (div?.isConnected) {
          // The page's border sits outside its drawing area.
          at = { x: div.offsetLeft + div.clientLeft, y: div.offsetTop + div.clientTop, k: scaleOf(viewer, s.page) }
          lastAt.set(s.page, at)
        }
        if (!at) return null
        const { x, y, k } = at
        const style = { left: x + s.box[0] * k, top: y + s.box[1] * k, width: (s.box[2] - s.box[0]) * k, height: (s.box[3] - s.box[1]) * k }
        // A form's fields can arrive before the page fits the phone.
        // Judge the name against the box actually drawn at this zoom.
        const name = s.kind === 'field' && s.label && style.width > 48 && style.height >= 16
          ? <span className="pdf-field-name">{s.label}</span> : null
        if (s.onMove) {
          return (
            // small: a picture or a Fill & Sign mark under 64 pixels a
            // side, whose resize targets stand outside it, so its body can
            // still be taken to move it.
            <div key={s.key} className={`pdf-shape ${s.kind} movable${(s.corners || s.kind === 'placed') && (style.width < 64 || style.height < 64) ? ' small' : ''}`} style={style} title={s.label} role="group" aria-label={s.label}
              tabIndex={s.onKey ? 0 : undefined} onKeyDown={s.onKey} ref={s.focus ? takeFocus : undefined}
              onPointerDown={(e) => drag(e, s, k, null)} onClick={(e) => { e.stopPropagation(); s.onClick?.(e) }}>
              {name}{s.children}
              {s.corners
                ? cornerNames.map((c) => <span key={c} className={`pdf-handle ${c}`} aria-hidden="true" onPointerDown={(e) => drag(e, s, k, c)} />)
                : <span className="pdf-resize" aria-hidden="true" onPointerDown={(e) => drag(e, s, k, 'one')} />}
            </div>
          )
        }
        if (s.children) {
          return <div key={s.key} className={`pdf-shape ${s.kind}`} style={style} title={s.label} onClick={(e) => { e.stopPropagation(); s.onClick?.(e) }}>{s.children}</div>
        }
        return s.onClick
          ? <button key={s.key} type="button" className={`pdf-shape ${s.kind}`} style={style} title={s.label} aria-label={s.label} onClick={(e) => { e.stopPropagation(); s.onClick!(e) }}>{name}</button>
          : <div key={s.key} className={`pdf-shape ${s.kind}`} style={style} title={s.label} aria-hidden="true" />
      })}
    </div>
  )
}
