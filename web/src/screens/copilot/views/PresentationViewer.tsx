// The slide viewer of a presentation the Copilot makes: one slide at full
// width with its speaker notes, previous and next (buttons, the arrow
// keys, a swipe on a phone). A slide not yet written is skipped over.
// Loaded when a slide is first opened from the card (Presentation.tsx).
import { useEffect, useRef } from 'react'
import { Dialog } from '../../../ui/ui'
import { slideSrc, type PresentationView, type SlideState } from './Presentation'

type Props = {
  view: PresentationView
  cells: { title: string; state: SlideState }[]
  at: number
  onAt: (i: number) => void
  onClose: () => void
}

/** PresentationViewer is the viewer dialog. */
export default function PresentationViewer({ view, cells, at, onAt, onClose }: Props) {
  const step = (dir: number) => {
    for (let i = at + dir; i >= 0 && i < cells.length; i += dir) {
      if (cells[i].state.ready) return onAt(i)
    }
  }
  const prev = cells.slice(0, at).some((c) => c.state.ready)
  const next = cells.slice(at + 1).some((c) => c.state.ready)
  // The arrow keys, while the viewer is open.
  useEffect(() => {
    const key = (e: KeyboardEvent) => {
      if (e.key === 'ArrowRight' || e.key === 'PageDown') step(1)
      if (e.key === 'ArrowLeft' || e.key === 'PageUp') step(-1)
    }
    addEventListener('keydown', key)
    return () => removeEventListener('keydown', key)
  })
  // A swipe across the slide: more sideways than up or down, 40 px or more.
  const start = useRef<{ x: number; y: number } | null>(null)
  const cell = cells[at]
  return (
    <Dialog open title={`${at + 1} / ${cells.length} · ${view.title}`} onClose={onClose} wide>
      <div className="cp-deck-viewer">
        <div className="cp-deck-stage"
          onPointerDown={(e) => { start.current = { x: e.clientX, y: e.clientY } }}
          onPointerUp={(e) => {
            const s = start.current
            start.current = null
            if (!s) return
            const dx = e.clientX - s.x
            if (Math.abs(dx) >= 40 && Math.abs(dx) > Math.abs(e.clientY - s.y)) step(dx < 0 ? 1 : -1)
          }}>
          <img src={slideSrc(view.key, at + 1, cell.state)} width={1920} height={1080} alt={cell.title} draggable={false} />
        </div>
        <div className="cp-deck-nav">
          <button type="button" className="btn btn-secondary" onClick={() => step(-1)} disabled={!prev}>Previous</button>
          <button type="button" className="btn btn-secondary" onClick={() => step(1)} disabled={!next}>Next</button>
        </div>
        {cell.state.notes && <p className="cp-deck-notes">{cell.state.notes}</p>}
      </div>
    </Dialog>
  )
}
