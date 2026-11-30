// The Stamp tool (docs/decisions.md, "Stamps"): a rubber stamp as Acrobat
// has them (Approved, Draft, Confidential and the rest), or a picture from
// Files. Maintainer, 2026-11-27, of pdf.js's own stamp editor: it "showed
// nothing" (it waits for a press on the page and then for a file from the
// computer, and says neither). Here the tool opens its list at once; the
// chosen stamp is put in the middle of the page in view at once, as a box
// that is moved by dragging (or by a press elsewhere on the page) and
// sized from its corners; Place saves it (a stamp is a
// comment the engine draws, signed with who placed it; a picture is page
// content, as Add a picture), Cancel lets go.
import { useState } from 'react'
import { Button } from '../../ui/ui'
import { PickFiles } from '../files/pick'
import { urls } from '../files/fapi'
import type { PDFOp } from './api'
import type { Shape } from './Overlay'
import { isPicture } from './Pick'
import type { Box } from './viewer'

// The stamps offered, by the engine's names, and how each reads.
export const stamps: { id: string; label: string; tone: 'ok' | 'stop' | 'note' }[] = [
  { id: 'approved', label: 'Approved', tone: 'ok' },
  { id: 'completed', label: 'Completed', tone: 'ok' },
  { id: 'final', label: 'Final', tone: 'ok' },
  { id: 'draft', label: 'Draft', tone: 'note' },
  { id: 'for comment', label: 'For comment', tone: 'note' },
  { id: 'confidential', label: 'Confidential', tone: 'stop' },
  { id: 'not approved', label: 'Not approved', tone: 'stop' },
  { id: 'void', label: 'Void', tone: 'stop' },
  { id: 'sign here', label: 'Sign here', tone: 'note' },
  { id: 'witness', label: 'Witness', tone: 'note' },
]

// Choice is what the Stamp tool places: a standard stamp, or a picture
// (its file, address and shape).
type Choice = { kind: 'stamp'; id: string; label: string; tone: string } | { kind: 'picture'; file: number; src: string; ratio: number }

// Placed is a choice put on a page, before it is saved.
type Placed = { page: number; box: Box }

export function useStamp({ on, folder, centre, edit, done }: {
  on: boolean
  folder: string
  // centre is the middle of the page in view (page, points), where a
  // chosen stamp is put first.
  centre: () => { page: number; x: number; y: number } | null
  edit: (ops: PDFOp[]) => Promise<boolean>
  // done ends the tool (back to Select).
  done: () => void
}) {
  const [choice, setChoice] = useState<Choice | null>(null)
  const [placed, setPlaced] = useState<Placed | null>(null)
  const [picking, setPicking] = useState(false)
  const [saving, setSaving] = useState(false)
  const reset = () => { setChoice(null); setPlaced(null); setPicking(false) }

  // put places the choice centred on a point (a stamp's own size; a
  // picture 160 points wide in its own shape, or as it was sized).
  const put = (c: Choice, page: number, x: number, y: number) => {
    const [w, h] = placed && placed.page === page ? [placed.box[2] - placed.box[0], placed.box[3] - placed.box[1]]
      : c.kind === 'stamp' ? [150, 42] : [160, 160 / c.ratio]
    setPlaced({ page, box: [x - w / 2, y - h / 2, x + w / 2, y + h / 2] })
  }
  const choose = (c: Choice) => {
    setChoice(c)
    const at = centre()
    if (at) put(c, at.page, at.x, at.y)
  }
  // A press on a page (not on the stamp) moves the stamp there.
  const press = (page: number, x: number, y: number) => {
    if (on && choice) put(choice, page, x, y)
  }

  const place = async () => {
    if (!choice || !placed) return
    setSaving(true)
    const op = choice.kind === 'stamp'
      ? { op: 'stamp', page: placed.page, rect: placed.box, stamp: choice.id }
      : { op: 'add_image', page: placed.page, rect: placed.box, file: choice.file }
    const ok = await edit([op as PDFOp])
    setSaving(false)
    if (ok) { reset(); done() }
  }

  // The stamp on the page, before it is saved: moved by dragging, sized
  // from its corners in its own shape.
  const shapes: Shape[] = on && choice && placed ? [{
    key: 'stamp', page: placed.page, box: placed.box, kind: 'picture', label: choice.kind === 'stamp' ? choice.label : 'Picture',
    corners: { keep: true }, onMove: (b) => setPlaced((p) => (p ? { ...p, box: b } : p)),
    children: choice.kind === 'stamp'
      ? <span className={`pdf-stamp-preview ${choice.tone}`}>{choice.label}</span>
      : <img src={choice.src} alt="" />,
  }] : []

  // The list (as soon as the tool is chosen), then the bar with Place and
  // Cancel once the stamp is on a page.
  const ui = !on ? null : (
    <>
      {!choice && !picking && (
        <div className="pdf-stamps" role="menu" aria-label="Stamps">
          {stamps.map((s) => (
            <button key={s.id} type="button" role="menuitem" className={`pdf-stamp-choice ${s.tone}`}
              onClick={() => choose({ kind: 'stamp', id: s.id, label: s.label, tone: s.tone })}>{s.label}</button>
          ))}
          <button type="button" role="menuitem" className="pdf-stamp-choice picture" onClick={() => setPicking(true)}>Picture…</button>
        </div>
      )}
      {choice && (
        <div className="pdf-guide pdf-stamp-bar" role="group" aria-label="Stamp">
          <span className="pdf-guide-what">{choice.kind === 'stamp' ? choice.label : 'Picture'}</span>
          <Button kind="ghost" icon="x" aria-label="Cancel" onClick={() => { reset(); done() }}>Cancel</Button>
          <Button kind="primary" busy={saving} disabled={!placed} onClick={() => void place()}>Place</Button>
        </div>
      )}
      {picking && (
        <PickFiles title="Picture to stamp" action="Choose" accept={isPicture} start={folder} onClose={() => { setPicking(false); done() }}
          onPick={([it]) => {
            setPicking(false)
            const src = urls.content(it.path)
            const img = new Image()
            img.onload = () => choose({ kind: 'picture', file: it.id, src, ratio: img.naturalWidth / Math.max(1, img.naturalHeight) || 1 })
            img.onerror = () => choose({ kind: 'picture', file: it.id, src, ratio: 1 })
            img.src = src
          }} />
      )}
    </>
  )
  return { ui, shapes, press, reset }
}
