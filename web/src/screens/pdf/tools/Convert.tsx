// What the PDF becomes as other files next to it: Word and the other
// formats, plain text, pictures of its pages (one picture, or a zip),
// and print layouts (several pages to a sheet, a booklet).
import { useState } from 'react'
import { Button, toast } from '../../../ui/ui'
import { pdfApi } from '../api'
import { JobStatus, PagesField, pagesOf, type Job, type PagesChoice } from './kit'

const formats: [string, string][] = [
  ['docx', 'Word (.docx)'], ['pptx', 'PowerPoint (.pptx)'], ['rtf', 'Rich text (.rtf)'], ['html', 'Web page (.html)'],
  ['md', 'Markdown (.md)'], ['txt', 'Plain text (.txt)'],
]

// made tells where a new file went.
const made = (name: string) => {
  toast(`Made ${name}`)
  return `Made ${name} next to this file`
}

export function ExportForm({ job, id, canCreate }: { job: Job; id: number; canCreate: boolean }) {
  const [format, setFormat] = useState('docx')
  return (
    <form className="stack" onSubmit={(e) => { e.preventDefault(); void job.run('export', async (signal) => made((await pdfApi.exportTo(id, format, signal)).name)) }}>
      <label className="pdf-label">Format
        <select value={format} onChange={(e) => setFormat(e.target.value)}>{formats.map(([v, l]) => <option key={v} value={v}>{l}</option>)}</select>
      </label>
      <div className="actions start"><Button kind="primary" type="submit" icon="exportFile" disabled={!canCreate} busy={job.running === 'export'}>Export</Button></div>
      <JobStatus job={job} what="export" />
    </form>
  )
}

export function ImagesForm({ job, id, count, canCreate }: { job: Job; id: number; count: number; canCreate: boolean }) {
  const [format, setFormat] = useState<'png' | 'jpeg' | 'webp'>('png')
  const [dpi, setDpi] = useState(150)
  const [pages, setPages] = useState<PagesChoice>({ which: 'all', text: '' })
  const chosen = pagesOf(pages, count)
  return (
    <form className="stack" onSubmit={(e) => {
      e.preventDefault()
      if (chosen !== null) void job.run('images', async (signal) => made((await pdfApi.toImages(id, { format, dpi, pages: chosen }, signal)).name))
    }}>
      <div className="pdf-row wrap">
        <label className="pdf-label">Format
          <select value={format} onChange={(e) => setFormat(e.target.value as typeof format)}>
            <option value="png">PNG</option><option value="jpeg">JPEG</option><option value="webp">WebP</option>
          </select>
        </label>
        <label className="pdf-label">Resolution
          <select value={dpi} onChange={(e) => setDpi(Number(e.target.value))}>
            <option value={72}>72 dpi (screen)</option><option value={150}>150 dpi</option><option value={300}>300 dpi (print)</option>
          </select>
        </label>
      </div>
      <PagesField value={pages} onChange={setPages} count={count} />
      <div className="actions start"><Button kind="primary" type="submit" icon="image" disabled={!canCreate || chosen === null} busy={job.running === 'images'}>Make pictures</Button></div>
      <JobStatus job={job} what="images" />
    </form>
  )
}

export function LayoutForm({ job, id, canCreate }: { job: Job; id: number; canCreate: boolean }) {
  const [kind, setKind] = useState<'nup' | 'booklet'>('nup')
  const [perSheet, setPerSheet] = useState<2 | 4 | 6 | 9 | 16>(2)
  const [paper, setPaper] = useState<'A4' | 'Letter'>('A4')
  const [border, setBorder] = useState(false)
  const [binding, setBinding] = useState<'left' | 'right'>('left')
  return (
    <form className="stack" onSubmit={(e) => {
      e.preventDefault()
      void job.run('layout', async (signal) => made((await pdfApi.layout(id, kind === 'nup' ? { kind, perSheet, paper, border } : { kind, paper, binding }, signal)).name))
    }}>
      <fieldset className="choice block" aria-label="Layout">
        <label><input type="radio" checked={kind === 'nup'} onChange={() => setKind('nup')} /> Several pages to a sheet</label>
        <label><input type="radio" checked={kind === 'booklet'} onChange={() => setKind('booklet')} /> Booklet</label>
      </fieldset>
      <div className="pdf-row wrap">
        {kind === 'nup' && (
          <label className="pdf-label">Pages per sheet
            <select value={perSheet} onChange={(e) => setPerSheet(Number(e.target.value) as typeof perSheet)}>{[2, 4, 6, 9, 16].map((n) => <option key={n} value={n}>{n}</option>)}</select>
          </label>
        )}
        {kind === 'booklet' && (
          <label className="pdf-label">Binding
            <select value={binding} onChange={(e) => setBinding(e.target.value as typeof binding)}><option value="left">Left</option><option value="right">Right</option></select>
          </label>
        )}
        <label className="pdf-label">Paper
          <select value={paper} onChange={(e) => setPaper(e.target.value as typeof paper)}><option value="A4">A4</option><option value="Letter">Letter</option></select>
        </label>
      </div>
      {kind === 'nup' && <label className="check-row"><input type="checkbox" checked={border} onChange={(e) => setBorder(e.target.checked)} /> A line around each page</label>}
      <div className="actions start"><Button kind="primary" type="submit" icon="print" disabled={!canCreate} busy={job.running === 'layout'}>Make PDF</Button></div>
      <JobStatus job={job} what="layout" />
    </form>
  )
}
