// What is drawn on every page (or the chosen ones): a watermark of text
// or a picture, a header and footer, page numbers. Each is one change
// the server appends to the file (internal/pdfops more.go), undone with
// the workspace's Undo; Remove takes the file's marks of that kind away.
import { useState } from 'react'
import { Button } from '../../../ui/ui'
import { PickFiles } from '../../files/pick'
import { folderOf, type PDFOp, type Stamp } from '../api'
import { JobStatus, PagesField, pagesOf, type Job, type PagesChoice } from './kit'

// MarkProps is what a mark's form needs from the panel.
export type MarkProps = { job: Job; count: number; path: string; edit: (ops: PDFOp[]) => Promise<boolean> }

const isPicture = (it: { name: string; isDir?: boolean }) => !it.isDir && /\.(png|jpe?g|tiff?|gif|bmp|heic|heif|webp|avif)$/i.test(it.name)

export function WatermarkForm({ job, count, path, edit }: MarkProps) {
  const [kind, setKind] = useState<'text' | 'picture'>('text')
  const [text, setText] = useState('')
  const [picture, setPicture] = useState<{ id: number; name: string } | null>(null)
  const [picking, setPicking] = useState(false)
  const [opacity, setOpacity] = useState(30)
  const [degrees, setDegrees] = useState('45')
  const [scale, setScale] = useState(50)
  const [color, setColor] = useState('#808080')
  const [behind, setBehind] = useState(false)
  const [pages, setPages] = useState<PagesChoice>({ which: 'all', text: '' })
  const chosen = pagesOf(pages, count)
  const turn = Number(degrees)
  const ready = (kind === 'text' ? text.trim() !== '' : picture !== null) && chosen !== null && Number.isFinite(turn) && Math.abs(turn) <= 360
  const add = () => job.run('watermark', async () => {
    const mark: Stamp = { opacity: opacity / 100, degrees: turn, behind }
    if (kind === 'text') Object.assign(mark, { text, color })
    else mark.scale = scale / 100
    const op: PDFOp = { op: 'watermark', mark, pages: chosen ?? undefined, file: kind === 'picture' ? picture?.id : undefined }
    return (await edit([op])) ? 'Watermark added' : ''
  })
  return (
    <form className="stack" onSubmit={(e) => { e.preventDefault(); if (ready) void add() }}>
      <fieldset className="choice block" aria-label="Watermark">
        <label><input type="radio" checked={kind === 'text'} onChange={() => setKind('text')} /> Text</label>
        <label><input type="radio" checked={kind === 'picture'} onChange={() => setKind('picture')} /> Picture</label>
      </fieldset>
      {kind === 'text'
        ? (
          <>
            <label className="pdf-label">Watermark text<input className="pdf-input" value={text} maxLength={2000} onChange={(e) => setText(e.target.value)} placeholder="DRAFT" /></label>
            <label className="pdf-label">Colour<input type="color" className="pdf-colour" value={color} onChange={(e) => setColor(e.target.value)} /></label>
          </>
        )
        : (
          <>
            <div className="pdf-row wrap">
              <Button icon="image" onClick={() => setPicking(true)}>{picture ? 'Another picture…' : 'Choose a picture…'}</Button>
              {picture && <span className="pdf-chosen">{picture.name}</span>}
            </div>
            <label className="pdf-label">Size · {scale}% of the page<input type="range" min={5} max={100} value={scale} onChange={(e) => setScale(Number(e.target.value))} /></label>
          </>
        )}
      <label className="pdf-label">Opacity · {opacity}%<input type="range" min={5} max={100} value={opacity} onChange={(e) => setOpacity(Number(e.target.value))} /></label>
      <label className="pdf-label">Angle (degrees)<input className="pdf-input narrow" inputMode="decimal" value={degrees} onChange={(e) => setDegrees(e.target.value)} /></label>
      <label className="check-row"><input type="checkbox" checked={behind} onChange={(e) => setBehind(e.target.checked)} /> Behind the page's content</label>
      <PagesField value={pages} onChange={setPages} count={count} />
      <div className="actions start">
        <Button kind="primary" type="submit" icon="watermark" disabled={!ready} busy={job.running === 'watermark'}>Add watermark</Button>
        <RemoveMarks job={job} edit={edit} kind="watermark" />
      </div>
      <JobStatus job={job} what="watermark" />
      {picking && <PickFiles title="Watermark picture" action="Choose" accept={isPicture} start={folderOf(path)} onClose={() => setPicking(false)}
        onPick={([it]) => { setPicking(false); setPicture({ id: it.id, name: it.name }) }} />}
    </form>
  )
}

// The page-number and date fields a header or footer box may hold, as
// the engine reads them.
const fields: [string, string][] = [['<<1>>', 'Page number'], ['<<n>>', 'Page count'], ['<<dd/mm/yyyy>>', 'Date']]

export function HeaderFooterForm({ job, count, edit }: MarkProps) {
  const [boxes, setBoxes] = useState<string[]>(['', '', '', '', '', ''])
  const [last, setLast] = useState(4)
  const [font, setFont] = useState<'helvetica' | 'times' | 'courier'>('helvetica')
  const [size, setSize] = useState('10')
  const [replace, setReplace] = useState(true)
  const [pages, setPages] = useState<PagesChoice>({ which: 'all', text: '' })
  const chosen = pagesOf(pages, count)
  const ready = boxes.some((b) => b.trim()) && chosen !== null && Number(size) > 0
  const set = (i: number, v: string) => setBoxes(boxes.map((b, k) => (k === i ? v : b)))
  const names = ['Header, left', 'Header, centre', 'Header, right', 'Footer, left', 'Footer, centre', 'Footer, right']
  const add = () => job.run('header', async () => {
    const mark: Stamp = { header: boxes.slice(0, 3), footer: boxes.slice(3), font, size: Number(size), replace }
    return (await edit([{ op: 'header_footer', mark, pages: chosen ?? undefined }])) ? 'Header and footer added' : ''
  })
  return (
    <form className="stack" onSubmit={(e) => { e.preventDefault(); if (ready) void add() }}>
      <div className="pdf-boxes">
        {names.map((n, i) => (
          <label key={n} className="pdf-label">{n}
            <input className="pdf-input" value={boxes[i]} maxLength={500} onFocus={() => setLast(i)} onChange={(e) => set(i, e.target.value)} />
          </label>
        ))}
      </div>
      <div className="pdf-row wrap" aria-label="Insert">
        {fields.map(([token, label]) => <Button key={token} kind="ghost" onClick={() => set(last, boxes[last] + token)}>+ {label}</Button>)}
      </div>
      <div className="pdf-row wrap">
        <label className="pdf-label">Font
          <select value={font} onChange={(e) => setFont(e.target.value as typeof font)}>
            <option value="helvetica">Sans serif</option><option value="times">Serif</option><option value="courier">Monospace</option>
          </select>
        </label>
        <label className="pdf-label">Size<input className="pdf-input narrow" inputMode="decimal" value={size} onChange={(e) => setSize(e.target.value)} /></label>
      </div>
      <PagesField value={pages} onChange={setPages} count={count} notFirst />
      <label className="check-row"><input type="checkbox" checked={replace} onChange={(e) => setReplace(e.target.checked)} /> Replace earlier headers and footers</label>
      <div className="actions start">
        <Button kind="primary" type="submit" icon="text" disabled={!ready} busy={job.running === 'header'}>Add</Button>
        <RemoveMarks job={job} edit={edit} kind="header_footer" />
      </div>
      <JobStatus job={job} what="header" />
    </form>
  )
}

// Where page numbers go: the header and footer box each position fills.
const places: [string, string, number][] = [
  ['bottom-center', 'Bottom, centre', 4], ['bottom-right', 'Bottom, right', 5], ['bottom-left', 'Bottom, left', 3],
  ['top-center', 'Top, centre', 1], ['top-right', 'Top, right', 2], ['top-left', 'Top, left', 0],
]
const formats: [string, string][] = [['<<1>>', '1'], ['Page <<1>>', 'Page 1'], ['<<1>> of <<n>>', '1 of 9'], ['Page <<1>> of <<n>>', 'Page 1 of 9'], ['<<1>>/<<n>>', '1/9']]

export function PageNumbersForm({ job, count, edit }: MarkProps) {
  const [place, setPlace] = useState('bottom-center')
  const [format, setFormat] = useState('<<1>>')
  const [start, setStart] = useState('1')
  const [size, setSize] = useState('10')
  const [pages, setPages] = useState<PagesChoice>({ which: 'all', text: '' })
  const chosen = pagesOf(pages, count)
  const first = Number(start)
  const ready = chosen !== null && Number.isInteger(first) && first >= 1 && Number(size) > 0
  const add = () => job.run('numbers', async () => {
    const boxes = ['', '', '', '', '', '']
    boxes[places.find((p) => p[0] === place)![2]] = format
    const mark: Stamp = { header: boxes.slice(0, 3), footer: boxes.slice(3), start: first, size: Number(size) }
    return (await edit([{ op: 'header_footer', mark, pages: chosen ?? undefined }])) ? 'Page numbers added' : ''
  })
  return (
    <form className="stack" onSubmit={(e) => { e.preventDefault(); if (ready) void add() }}>
      <div className="pdf-row wrap">
        <label className="pdf-label">Position
          <select value={place} onChange={(e) => setPlace(e.target.value)}>{places.map(([v, l]) => <option key={v} value={v}>{l}</option>)}</select>
        </label>
        <label className="pdf-label">Format
          <select value={format} onChange={(e) => setFormat(e.target.value)}>{formats.map(([v, l]) => <option key={v} value={v}>{l}</option>)}</select>
        </label>
      </div>
      <div className="pdf-row wrap">
        <label className="pdf-label">First number<input className="pdf-input narrow" inputMode="numeric" value={start} onChange={(e) => setStart(e.target.value)} /></label>
        <label className="pdf-label">Size<input className="pdf-input narrow" inputMode="decimal" value={size} onChange={(e) => setSize(e.target.value)} /></label>
      </div>
      <PagesField value={pages} onChange={setPages} count={count} notFirst />
      <div className="actions start">
        <Button kind="primary" type="submit" icon="listOrdered" disabled={!ready} busy={job.running === 'numbers'}>Add page numbers</Button>
      </div>
      <JobStatus job={job} what="numbers" />
    </form>
  )
}

// RemoveMarks takes away the file's watermarks, or its headers and
// footers (page numbers are footers or headers too).
function RemoveMarks({ job, edit, kind }: { job: Job; edit: MarkProps['edit']; kind: 'watermark' | 'header_footer' }) {
  const what = kind === 'watermark' ? 'watermark' : 'header'
  return (
    <Button kind="ghost" icon="trash" disabled={!!job.running} onClick={() => void job.run(what, async () =>
      (await edit([{ op: 'remove_marks', name: kind }])) ? 'Removed' : '')}>Remove all</Button>
  )
}
