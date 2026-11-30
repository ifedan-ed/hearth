// Turn pages by any angle, and fit pages to A4 or Letter: the picked
// pages or all of them. Both are engine changes that move the page's
// content as a whole (internal/pdfops more.go, page_turn and page_fit,
// the engine's commit "Hearth patch 0022"), so links, comments, fields and bookmarks go with
// it and the toolbar's Undo takes it back. A turn keeps the page's size
// (a turn of the sheet by a quarter is Left or Right); "Keep whole page"
// shrinks the content so no corner is cut off. A fit takes each page's
// own orientation, showing the whole page or filling the sheet.
import { useState } from 'react'
import { Button } from '../../../ui/ui'
import type { PDFOp } from '../api'
import type { PanelProps } from '../Workspace'

type Props = PanelProps & { picked: number[]; onDone: () => void }

// scopeOf is the pages a form changes, and how its button names them.
function scopeOf(picked: number[]) {
  return {
    pages: picked.length ? picked : undefined,
    label: picked.length ? `${picked.length} picked page${picked.length === 1 ? '' : 's'}` : 'all pages',
  }
}

// useSend runs one change and closes the form when it was saved.
function useSend(edit: Props['edit'], onDone: () => void) {
  const [busy, setBusy] = useState(false)
  const send = async (ops: PDFOp[]) => {
    setBusy(true)
    try { if (await edit(ops)) onDone() } finally { setBusy(false) }
  }
  return { busy, send }
}

export function TurnForm({ edit, picked, onDone }: Props) {
  const [angle, setAngle] = useState('2')
  const [whole, setWhole] = useState(true)
  const { busy, send } = useSend(edit, onDone)
  const { pages, label } = scopeOf(picked)
  const deg = Number(angle.replace(',', '.'))
  const ok = Number.isFinite(deg) && deg !== 0 && Math.abs(deg) <= 360 && deg % 360 !== 0
  return (
    <form className="stack pdf-crop" aria-label="Turn" onSubmit={(e) => { e.preventDefault(); if (ok) void send([{ op: 'turn', pages, angle: deg, shrink: whole }]) }}>
      <label className="pdf-label">Degrees clockwise
        <input className="pdf-input narrow" inputMode="decimal" value={angle} onChange={(e) => setAngle(e.target.value)} />
      </label>
      <label className="check-row"><input type="checkbox" checked={whole} onChange={(e) => setWhole(e.target.checked)} /> Keep whole page</label>
      <div className="actions start">
        <Button kind="primary" type="submit" icon="rotate" busy={busy} disabled={!ok}>Turn {label}</Button>
      </div>
    </form>
  )
}

export function FitForm({ edit, picked, onDone }: Props) {
  const [paper, setPaper] = useState<'a4' | 'letter'>('a4')
  const [fill, setFill] = useState(false)
  const { busy, send } = useSend(edit, onDone)
  const { pages, label } = scopeOf(picked)
  return (
    <form className="stack pdf-crop" aria-label="Fit to paper" onSubmit={(e) => { e.preventDefault(); void send([{ op: 'fit', pages, paper, fill }]) }}>
      <fieldset className="choice block" aria-label="Paper">
        <label><input type="radio" checked={paper === 'a4'} onChange={() => setPaper('a4')} /> A4</label>
        <label><input type="radio" checked={paper === 'letter'} onChange={() => setPaper('letter')} /> Letter</label>
      </fieldset>
      <fieldset className="choice block" aria-label="Margins">
        <label><input type="radio" checked={!fill} onChange={() => setFill(false)} /> Whole page</label>
        <label><input type="radio" checked={fill} onChange={() => setFill(true)} /> Fill the sheet</label>
      </fieldset>
      <div className="actions start">
        <Button kind="primary" type="submit" icon="resize" busy={busy}>Fit {label}</Button>
      </div>
    </form>
  )
}

