// Crop pages: keep a box drawn on a page, or cut margins off each page
// (in millimetres, from the page's full size as shown), on the picked pages or all
// of them; Uncrop shows the whole pages again. The pages' content is not
// touched: the crop box says how much of each page is shown and printed
// (internal/pdfops more.go, page_set_box), so the toolbar's Undo or
// Uncrop brings everything back.
import { useEffect, useState } from 'react'
import { Button } from '../../../ui/ui'
import type { PDFOp } from '../api'
import type { Box, Doc } from '../viewer'
import type { PanelProps } from '../Workspace'

const mm = 72 / 25.4

export default function Crop({ doc, setMode, drawn, setShapes, edit, picked, onDone }: PanelProps & { picked: number[]; onDone: () => void }) {
  const [how, setHow] = useState<'draw' | 'margins'>('draw')
  const [margins, setMargins] = useState({ top: '10', bottom: '10', left: '10', right: '10' })
  const [box, setBox] = useState<{ page: number; box: Box } | null>(null)
  const [busy, setBusy] = useState(false)
  const pages = picked.length ? picked : Array.from({ length: doc.numPages }, (_, i) => i + 1)
  const scope = picked.length ? `${picked.length} picked page${picked.length === 1 ? '' : 's'}` : 'all pages'

  useEffect(() => {
    if (how !== 'draw') return
    void setMode('crop')
    return () => { void setMode('select') }
  }, [how])
  useEffect(() => { if (drawn && how === 'draw') setBox(drawn) }, [drawn])
  useEffect(() => {
    setShapes(box && how === 'draw' ? [{ key: 'crop', page: box.page, box: box.box, kind: 'mark' }] : [])
    return () => setShapes([])
  }, [box, how])

  const m = Object.values(margins).map(Number)
  const marginsOk = m.every((v) => Number.isFinite(v) && v >= 0) && m.some((v) => v > 0)
  const send = async (ops: PDFOp[]) => {
    setBusy(true)
    try { if (await edit(ops)) { setBox(null); onDone() } } finally { setBusy(false) }
  }
  const crop = async () => {
    if (how === 'draw' && box) return send([{ op: 'crop', pages, rect: box.box }])
    if (how === 'margins') return send(await marginOps(doc, pages, margins))
  }

  return (
    <form className="stack pdf-crop" aria-label="Crop" onSubmit={(e) => { e.preventDefault(); void crop() }}>
      <fieldset className="choice block" aria-label="Crop by">
        <label><input type="radio" checked={how === 'draw'} onChange={() => setHow('draw')} /> A box drawn on the page</label>
        <label><input type="radio" checked={how === 'margins'} onChange={() => setHow('margins')} /> Margins (mm)</label>
      </fieldset>
      {how === 'draw' && box && <p className="muted">Box on page {box.page}</p>}
      {how === 'margins' && (
        <div className="pdf-boxes">
          {(['top', 'bottom', 'left', 'right'] as const).map((k) => (
            <label key={k} className="pdf-label">{k[0].toUpperCase() + k.slice(1)}
              <input className="pdf-input narrow" inputMode="decimal" value={margins[k]} onChange={(e) => setMargins({ ...margins, [k]: e.target.value })} />
            </label>
          ))}
        </div>
      )}
      <div className="actions start">
        <Button kind="primary" type="submit" icon="crop" busy={busy} disabled={how === 'draw' ? !box : !marginsOk}>Crop {scope}</Button>
        <Button kind="ghost" disabled={busy} onClick={() => void send([{ op: 'crop', pages }])}>Uncrop</Button>
      </div>
    </form>
  )
}

// marginOps are the crops that cut margins (millimetres, as the page is
// shown) off pages, one change per page turn: the engine takes margins
// from each page's full size in its own unrotated sides, so a page turned
// a quarter has its shown top cut from its own left.
async function marginOps(doc: Doc, pages: number[], margins: Record<'top' | 'bottom' | 'left' | 'right', string>): Promise<PDFOp[]> {
  const [t, r, b, l] = [margins.top, margins.right, margins.bottom, margins.left].map((v) => Number(v) * mm)
  // [left, bottom, right, top] of the unrotated page, by its turn.
  const sides: Record<number, number[]> = { 0: [l, b, r, t], 90: [t, l, b, r], 180: [r, t, l, b], 270: [b, r, t, l] }
  const groups = new Map<number, number[]>()
  for (const p of pages) {
    const turn = (((await doc.getPage(p)).rotate % 360) + 360) % 360
    groups.set(turn, [...(groups.get(turn) ?? []), p])
  }
  return [...groups].map(([turn, ps]) => ({ op: 'crop' as const, pages: ps, margins: sides[turn] }))
}
