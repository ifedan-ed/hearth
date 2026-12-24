// Print for a PDF on screen: the dialog that asks which pages, and the
// browser's own dialog after it (printer, copies, colour, two sides and
// pages to a sheet are chosen there, never here). A chunk of its own,
// loaded once a PDF is on screen, so that Ctrl or Cmd with P opens this
// dialog rather than printing the web page around the PDF.
import { useCallback, useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { pdfjs } from '../../../lib/pdfjs'
import { Button, Dialog, ErrorText, Field, IconButton } from '../../../ui/ui'
import { chosen, type Choice } from './pages'
import { prepare, printsFrames, type Ready } from './send'
import './print.css'

export type PrintProps = {
  doc: pdfjs.PDFDocumentProxy
  // page is the page in view, asked as the dialog opens.
  page: () => number
  // bytes are the PDF's as it is now: the file's, unless the screen holds
  // changes not saved yet (the workspace).
  bytes?: () => Promise<Uint8Array>
  // frames: false on a page whose policy allows no frame (an end-to-end
  // link's).
  frames?: boolean
  open: boolean
  // onAsk: Ctrl or Cmd with P.
  onAsk: () => void
  onClose: () => void
}

export function Print({ open, onAsk, ...rest }: PrintProps) {
  const ask = useRef(onAsk)
  ask.current = onAsk
  useEffect(() => {
    const key = (e: KeyboardEvent) => {
      if (!(e.ctrlKey || e.metaKey) || e.altKey || e.shiftKey || e.key.toLowerCase() !== 'p') return
      e.preventDefault()
      e.stopPropagation()
      if (!e.repeat) ask.current()
    }
    addEventListener('keydown', key, true)
    return () => removeEventListener('keydown', key, true)
  }, [])
  // What was handed over is kept for the browser's dialog (send.ts).
  const held = useRef<Ready | null>(null)
  const hold = useCallback((r: Ready) => { held.current?.drop(); held.current = r }, [])
  useEffect(() => () => held.current?.drop(), [])
  // (On the body: over Files' dark viewer it would take its colours.)
  return createPortal(
    <Dialog open={open} title="Print" onClose={rest.onClose}>
      <PrintForm {...rest} hold={hold} />
    </Dialog>, document.body)
}

function PrintForm({ doc, page, bytes, frames = true, onClose, hold }: Omit<PrintProps, 'open' | 'onAsk'> & { hold: (r: Ready) => void }) {
  const [choice, setChoice] = useState<Choice>({ which: 'all', text: '', side: 'both' })
  const [marks, setMarks] = useState(true)
  const [here] = useState(page)
  // allowed: what the PDF's own security settings say (undefined: not
  // read yet). Asked here, so no way to this dialog gets round it.
  const [allowed, setAllowed] = useState<boolean>()
  const [busy, setBusy] = useState(false)
  const [drawing, setDrawing] = useState(0)
  const [error, setError] = useState<unknown>(null)
  const work = useRef<AbortController | null>(null)
  useEffect(() => () => work.current?.abort(), [])
  useEffect(() => {
    let live = true
    doc.getPermissions().then((p) => { if (live) setAllowed(!p || p.has(pdfjs.PermissionFlag.PRINT)) }, (e) => { if (live) setError(e) })
    return () => { live = false }
  }, [doc])
  const count = doc.numPages
  const pages = chosen(choice, here, count)
  const set = (c: Partial<Choice>) => setChoice({ ...choice, ...c })

  const run = async () => {
    if (!pages?.length || !allowed || busy) return
    const c = new AbortController()
    work.current = c
    setBusy(true)
    setDrawing(0)
    setError(null)
    try {
      const ready = await prepare({
        bytes: await (bytes ? bytes() : doc.getData()), pages, all: pages.length === count, marks,
        frames: frames && printsFrames(), signal: c.signal, onPage: setDrawing,
      })
      if (c.signal.aborted) { ready.drop(); return }
      hold(ready)
      onClose()
      // After this dialog has gone from the screen.
      setTimeout(ready.print)
    } catch (e) {
      if (!c.signal.aborted) setError(e)
    } finally {
      if (!c.signal.aborted) setBusy(false)
    }
  }

  if (allowed === false) {
    return (
      <div className="stack">
        <p>This PDF doesn't allow printing</p>
        <div className="actions"><Button onClick={onClose}>Close</Button></div>
      </div>
    )
  }
  const typed = choice.which === 'some'
  return (
    <form className="stack" onSubmit={(e) => { e.preventDefault(); void run() }}>
      <fieldset className="choice block" aria-label="Pages to print" disabled={busy}>
        <label><input type="radio" name="print-pages" checked={choice.which === 'all'} onChange={() => set({ which: 'all' })} /> All pages</label>
        <label><input type="radio" name="print-pages" checked={choice.which === 'current'} onChange={() => set({ which: 'current' })} /> Current page ({here})</label>
        <label><input type="radio" name="print-pages" checked={typed} onChange={() => set({ which: 'some' })} /> Pages</label>
      </fieldset>
      {typed && (
        <Field label="Page numbers" autoFocus autoComplete="off" placeholder="1-3, 5, 8-10" value={choice.text} disabled={busy}
          error={choice.text.trim() && !pages ? `Pages 1 to ${count}` : undefined} onChange={(e) => set({ text: e.target.value })} />
      )}
      {choice.which !== 'current' && count > 1 && (
        <div className="field">
          <label htmlFor="print-side">Odd or even</label>
          <select id="print-side" value={choice.side} disabled={busy} onChange={(e) => set({ side: e.target.value as Choice['side'] })}>
            <option value="both">Odd and even pages</option>
            <option value="odd">Odd pages only</option>
            <option value="even">Even pages only</option>
          </select>
        </div>
      )}
      <label className="check-row"><input type="checkbox" checked={marks} disabled={busy} onChange={(e) => setMarks(e.target.checked)} /> Comments and marks</label>
      <ErrorText error={error} />
      <p className="muted pdf-print-state" role="status">
        {!busy ? pages && (pages.length ? `${pages.length} page${pages.length === 1 ? '' : 's'}` : 'No pages')
          : drawing ? `Preparing page ${drawing} of ${pages?.length}` : 'Preparing…'}
      </p>
      <div className="actions">
        <Button kind="ghost" onClick={onClose}>Cancel</Button>
        <Button kind="primary" icon="print" type="submit" busy={busy} disabled={!allowed || !pages?.length || busy}>Print</Button>
      </div>
    </form>
  )
}

// PrintHere is Print with its own button, for the viewers that only show
// a PDF: the button goes into the bar the viewer gives (into), an icon
// beside icons, or a button with its word beside those.
export function PrintHere({ into, icon, ...rest }: Omit<PrintProps, 'open' | 'onAsk' | 'onClose'> & { into: HTMLElement; icon?: boolean }) {
  const [open, setOpen] = useState(false)
  const ask = () => setOpen(true)
  return (
    <>
      {createPortal(icon ? <IconButton icon="print" label="Print" onClick={ask} /> : <Button icon="print" onClick={ask}>Print</Button>, into)}
      <Print {...rest} open={open} onAsk={ask} onClose={() => setOpen(false)} />
    </>
  )
}
